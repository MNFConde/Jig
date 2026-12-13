"""Local Crush + OpenAI-compatible model fixture for Jig P2 recovery probe."""
import json
import os
import subprocess
import sys
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path


def implementation(project):
    attempts = [json.loads(f.read_text().splitlines()[0])
                for f in (project / ".runs").glob("*.jsonl")]
    run, = [a for a in attempts if a["Node"] == "implement"]
    return run


def main():
    if len(sys.argv) not in (3, 4) or sys.argv[3:] not in ([], ["jig"], ["crush"], ["deny"], ["cancel"], ["tui"], ["tui-cancel"]):
        raise SystemExit("usage: p2model.py CRUSH_BINARY GO_PROBE_BINARY [jig|crush|deny|cancel|tui|tui-cancel]")
    crush_bin = str(Path(sys.argv[1]).resolve())
    probe_bin = str(Path(sys.argv[2]).resolve())

    with tempfile.TemporaryDirectory(prefix="jig-p2-") as tmp:
        root = Path(tmp).resolve()
        project = root / "project"
        project.mkdir()
        (project / ".jig-probe-fixture").write_text("isolated\n", encoding="utf-8")
        (project / "go.mod").write_text("module sample\n\ngo 1.23\n", encoding="utf-8")
        (project / "add_test.go").write_text(
            'package sample\n\nimport "testing"\n\n'
            'func TestAdd(t *testing.T) {\n'
            '\tif got := Add(2, 3); got != 5 { t.Fatalf("Add(2, 3) = %d, want 5", got) }\n'
            '}\n',
            encoding="utf-8",
        )
        add_file = project / "add.go"
        assert not add_file.exists()
        sock = root / "crush.sock"

        state_lock = threading.Lock()
        write_calls = 0
        fault = sys.argv[3] if len(sys.argv) == 4 else None
        written = threading.Event()
        release = threading.Event()

        def request_node(body):
            for message in reversed(body.get("messages", [])):
                if message.get("role") != "user":
                    continue
                content = message.get("content", "")
                if isinstance(content, list):
                    content = "\n".join(
                        str(part.get("text", "")) if isinstance(part, dict) else str(part)
                        for part in content
                    )
                for line in str(content).splitlines():
                    if line.startswith("NODE="):
                        return line.partition("=")[2].strip().lower(), str(content)
            return "", ""

        class Model(BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

            def log_message(self, *_args):
                pass

            def do_POST(self):
                nonlocal write_calls
                body = json.loads(self.rfile.read(int(self.headers.get("Content-Length", "0"))))
                node, prompt = request_node(body)
                if fault in ("jig", "crush", "cancel", "tui-cancel") and node == "implement" and add_file.exists() and body.get("tools"):
                    written.set()
                    release.wait(30)
                    return
                tool_call = None
                content = f"fixture response NODE={node or 'unknown'}"
                if node == "split":
                    content = json.dumps(
                        {"steps": [
                            {"id": "build", "title": "Implement Add"},
                            {"id": "verify", "title": "Verify and summarize"},
                        ]},
                        separators=(",", ":"),
                    )
                elif node == "implement" and "STEP=1" in prompt:
                    with state_lock:
                        if write_calls == 0 and any(
                            item.get("type") == "function"
                            and item.get("function", {}).get("name") == "write"
                            for item in body.get("tools", [])
                        ):
                            write_calls += 1
                            tool_call = {
                                "id": "call_jig_p2_write",
                                "type": "function",
                                "function": {
                                    "name": "write",
                                    "arguments": json.dumps(
                                        {
                                            "file_path": str(add_file),
                                            "content": "package sample\n\nfunc Add(a, b int) int { return a + b }\n",
                                        },
                                        separators=(",", ":"),
                                    ),
                                },
                            }
                    if tool_call is not None:
                        content = None
                    else:
                        content = "fixture response NODE=implement"

                message = {"role": "assistant", "content": content}
                finish = "stop"
                if tool_call is not None:
                    message["tool_calls"] = [tool_call]
                    finish = "tool_calls"
                answer = {
                    "id": "chatcmpl-jig-p2",
                    "object": "chat.completion",
                    "created": int(time.time()),
                    "model": "jig-p2-fake",
                    "choices": [{"index": 0, "message": message, "finish_reason": finish}],
                }
                if body.get("stream"):
                    if tool_call:
                        tool_call["index"] = 0
                        message.pop("content", None)
                    def chunk(delta, reason):
                        answer["object"] = "chat.completion.chunk"
                        answer["choices"] = [dict(index=0, delta=delta, finish_reason=reason)]
                        return "data: " + json.dumps(answer) + "\n\n"
                    encoded = (chunk(message, None) + chunk({}, finish) + "data: [DONE]\n\n").encode()
                    mime = "text/event-stream"
                else:
                    encoded = json.dumps(answer).encode()
                    mime = "application/json"
                self.send_response(200)
                self.send_header("Content-Type", mime)
                self.send_header("Content-Length", str(len(encoded)))
                self.end_headers()
                self.wfile.write(encoded)

        model = ThreadingHTTPServer(("127.0.0.1", 0), Model)
        model_thread = threading.Thread(target=model.serve_forever, daemon=True)
        model_thread.start()

        crush_env = {

            "HOME": str(root / "home"),
            "XDG_RUNTIME_DIR": str(root),
            "CRUSH_CLIENT_SERVER": "1",
            "CRUSH_DISABLE_PROVIDER_AUTO_UPDATE": "1",
            "CRUSH_SOCKET": str(sock),
            "HTTP_PROXY": "http://127.0.0.1:1",
            "HTTPS_PROXY": "http://127.0.0.1:1",
            "NO_PROXY": "127.0.0.1,localhost",
        }
        Path(crush_env["HOME"]).mkdir()
        crush_env["PATH"] = os.environ.get("PATH", "")
        config = {
            "options": {
                "disable_default_providers": True,
                "disable_provider_auto_update": True,
                "disable_metrics": True,
            },
            "providers": {
                "local": {
                    "type": "openai-compat",
                    "base_url": f"http://127.0.0.1:{model.server_port}/v1",
                    "api_key": "fixture",
                    "models": [{"id": "jig-p2-fake", "name": "Jig P2 Fake", "context_window": 32768}],
                }
            },
            "models": {
                "large": {"provider": "local", "model": "jig-p2-fake"},
                "small": {"provider": "local", "model": "jig-p2-fake"},
            },
        }
        (project / "crush.json").write_text(json.dumps(config), encoding="utf-8")
        server = subprocess.Popen(
            [crush_bin, "server", "--host", f"unix://{sock}"],
            cwd=project,
            env=crush_env,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
        )
        try:
            for _ in range(200):
                if sock.exists():
                    break
                if server.poll() is not None:
                    raise RuntimeError(f"Crush server exited with {server.returncode}")
                time.sleep(0.05)
            else:
                raise TimeoutError("Crush server did not create its Unix socket")

            # Preserve the caller's Go environment; add only the isolated socket.
            go_env = os.environ.copy()
            go_env["CRUSH_SOCKET"] = str(sock)
            go_env["JIG_PROBE_FAULT"] = fault or ""
            if fault in ("tui", "tui-cancel"):
                from lifecycle import exercise
                exercise(project, crush_bin, crush_env, probe_bin, go_env, written, implementation, fault == "tui-cancel")
                if fault == "tui-cancel":
                    release.set()
                    subprocess.run([probe_bin, "pending"], cwd=project, env=go_env, check=True, timeout=15)
                    assert write_calls == 1 and "return a + b" in add_file.read_text()
                    return
                fault = None
                commands = ()
            else:
                commands = ("start", "resume")
            if fault in ("deny", "cancel"):
                with subprocess.Popen([probe_bin, "start"], cwd=project, env=go_env,
                                      stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True) as jig:
                    try:
                        if fault == "cancel":
                            if not written.wait(20):
                                raise TimeoutError("missing post-write request")
                            run = implementation(project)
                            url = f"http://localhost/v1{run['Workspace']}/agent/sessions/{run['Session']}/cancel"
                            subprocess.run(["curl", "-fsS", "-m", "5", "--unix-socket", str(sock),
                                            "--json", "{}", url], check=True)
                        output, _ = jig.communicate(timeout=25)
                        marker = "permission denied by fixture" if fault == "deny" else "matched cancelled run"
                        if not jig.returncode or marker not in output or "status pending_confirmation" not in output:
                            raise AssertionError(output)
                    finally:
                        release.set()
                        if jig.poll() is None:
                            jig.kill()
                subprocess.run([probe_bin, "pending"], cwd=project, env=go_env, check=True, timeout=15)
                implementation(project)
                if write_calls != 1 or add_file.exists() != (fault == "cancel"):
                    raise AssertionError("unexpected write count or file state")
                if fault == "cancel" and "return a + b" not in add_file.read_text():
                    raise AssertionError("write lost on cancel")
                print("verified", marker, "file exists:", add_file.exists())
                return
            if fault:
                with subprocess.Popen([probe_bin, "start"], cwd=project, env=go_env) as jig:
                    try:
                        if not written.wait(20):
                            raise TimeoutError("no post-write model call")
                        if fault == "jig":
                            jig.kill()
                        else:
                            server.kill()
                        if jig.wait(timeout=12) == 0:
                            raise AssertionError("interrupted advance unexpectedly succeeded")
                        subprocess.run([probe_bin, "pending"], cwd=project, env=go_env,
                                       check=True, timeout=15)
                        attempts = [json.loads(f.read_text().splitlines()[0])
                                    for f in (project / ".runs").glob("*.jsonl")]
                        if write_calls != 1 or sum(a["Node"] == "implement" for a in attempts) != 1:
                            raise AssertionError("duplicate implementation")
                        if "return a + b" not in add_file.read_text():
                            raise AssertionError("write did not survive")
                        print("post-write interruption verified:", fault)
                    finally:
                        if jig.poll() is None:
                            jig.kill()
                        release.set()
                return
            for command in commands:
                result = subprocess.run(
                    [probe_bin, command],
                    cwd=project,
                    env=go_env,
                    text=True,
                    stdout=subprocess.PIPE,
                    stderr=subprocess.STDOUT,
                    timeout=240,
                )
                print(f"--- go probe {command} (exit {result.returncode}) ---")
                print(result.stdout, end="")
                if result.returncode:
                    raise RuntimeError(f"Go probe {command} failed")

            records = []
            for path in (project / ".runs").glob("*.jsonl"):
                attempt, proof = map(json.loads, path.read_text().splitlines())
                if not proof.get("verified_message"):
                    raise AssertionError("missing persisted message")
                records.append(attempt)
            expected_nodes = {("plan", 0), ("split", 0)}
            expected_nodes.update((node, step) for step in (1, 2)
                                  for node in ("implement", "command", "review", "summary"))
            if {(r["Node"], r["Step"]) for r in records} != expected_nodes:
                raise AssertionError([(r["Node"], r["Step"]) for r in records])
            for key, count in {"Session": 10, "Run": 10, "Operation": 2, "Jig": 1}.items():
                if len({r[key] for r in records}) != count:
                    raise AssertionError("unexpected cardinality: " + key)
            print("verified 10 distinct runs and sessions across 2 Jig operations")
            expected = "package sample\n\nfunc Add(a, b int) int { return a + b }\n"
            if not add_file.is_file() or add_file.read_text(encoding="utf-8") != expected:
                raise AssertionError("add.go is missing or differs from the requested implementation")
            with state_lock:
                if write_calls != 1:
                    raise AssertionError(f"model emitted write {write_calls} times, expected exactly once")
            print("P2 fixture OK: Add implementation exists; write tool emitted once")
        finally:
            server.terminate()
            try:
                server.wait(timeout=5)
            except subprocess.TimeoutExpired:
                server.kill()
                server.wait()
            model.shutdown()
            model.server_close()
            model_thread.join(timeout=2)


if __name__ == "__main__":
    main()
