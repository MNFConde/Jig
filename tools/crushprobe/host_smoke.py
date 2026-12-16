#!/usr/bin/env python3
"""Black-box smoke test for the Jig host and a patched Crush binary."""

import http.client
import http.server
import json
import os
import secrets
import socket
import stat
import subprocess
import sys
import tempfile
import threading
import time
import uuid
from pathlib import Path
from urllib.parse import quote, urlencode


MODEL_ID = "jig-host-smoke"
MODEL_TEXT = "JIG_HOST_SMOKE_MODEL_OK"
POLL_SECONDS = 60


class UnixHTTPConnection(http.client.HTTPConnection):
    """HTTP connection that talks to one local Unix domain socket."""

    def __init__(self, socket_path, timeout=5):
        super().__init__("localhost", timeout=timeout)
        self.socket_path = str(socket_path)

    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.settimeout(self.timeout)
        self.sock.connect(self.socket_path)


class ModelFixture:
    def __init__(self, respond=None, *, allow_chat=None):
        self.requests = []
        self.tool_requests = []
        self.lock = threading.Lock()
        fixture = self
        self.key = secrets.token_hex(32)

        class Handler(http.server.BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

            def log_message(self, *_args):
                pass

            def do_POST(self):
                if not secrets.compare_digest(self.headers.get("Authorization", ""), "Bearer " + fixture.key):
                    self.send_error(403)
                    return
                try:
                    size = int(self.headers.get("Content-Length", "0"))
                    request = json.loads(self.rfile.read(size))
                except (ValueError, json.JSONDecodeError) as exc:
                    self.send_error(400, f"invalid model request: {exc}")
                    return

                tools = request.get("tools")
                with fixture.lock:
                    fixture.requests.append(request)
                    if tools not in (None, []):
                        fixture.tool_requests.append(request)

                if tools not in (None, []) and not (allow_chat and allow_chat(request)):
                    self._send_json(400, {"error": {"message": "tools are not allowed in this smoke test"}})
                    return

                answer, usage = (MODEL_TEXT, None) if respond is None else respond(request)
                now = int(time.time())
                if request.get("stream"):
                    chunks = [
                        {
                            "id": "chatcmpl-jig-host-smoke",
                            "object": "chat.completion.chunk",
                            "created": now,
                            "model": MODEL_ID,
                            "choices": [{
                                "index": 0,
                                "delta": {"role": "assistant", "content": answer},
                                "finish_reason": None,
                            }],
                        },
                        {
                            "id": "chatcmpl-jig-host-smoke",
                            "object": "chat.completion.chunk",
                            "created": now,
                            "model": MODEL_ID,
                            "choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}],
                        },
                    ]
                    if usage:
                        chunks[-1]["usage"] = usage
                    body = "".join("data: " + json.dumps(item) + "\n\n" for item in chunks)
                    body += "data: [DONE]\n\n"
                    encoded = body.encode("utf-8")
                    self.send_response(200)
                    self.send_header("Content-Type", "text/event-stream")
                    self.send_header("Content-Length", str(len(encoded)))
                    self.end_headers()
                    self.wfile.write(encoded)
                    return

                self._send_json(200, {
                    "usage": usage,
                    "id": "chatcmpl-jig-host-smoke",
                    "object": "chat.completion",
                    "created": now,
                    "model": MODEL_ID,
                    "choices": [{
                        "index": 0,
                        "message": {"role": "assistant", "content": answer},
                        "finish_reason": "stop",
                    }],
                })

            def _send_json(self, status, value):
                encoded = json.dumps(value).encode("utf-8")
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(encoded)))
                self.end_headers()
                self.wfile.write(encoded)

        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.server.daemon_threads = True
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()

    @property
    def base_url(self):
        return f"http://127.0.0.1:{self.server.server_port}/v1"

    def close(self):
        self.server.shutdown()
        self.server.server_close()
        self.thread.join(timeout=2)


def stop_process(process):
    if process is None or process.poll() is not None:
        return
    process.terminate()
    try:
        process.wait(timeout=5)
    except subprocess.TimeoutExpired:
        process.kill()
        process.wait(timeout=5)


def read_log(path):
    try:
        text = Path(path).read_text(encoding="utf-8", errors="replace")
    except OSError:
        return ""
    return text[-6000:]


def require_mode(path, expected):
    actual = stat.S_IMODE(Path(path).stat().st_mode)
    if actual != expected:
        raise AssertionError(f"{path} mode is {actual:04o}, expected {expected:04o}")


def request_json(socket_path, token, method, path, body=None, expected=200):
    connection = UnixHTTPConnection(socket_path, timeout=10)
    try:
        headers = {"Authorization": "Bearer " + token, "Accept": "application/json"}
        payload = None
        if body is not None:
            payload = json.dumps(body).encode("utf-8")
            headers["Content-Type"] = "application/json"
        connection.request(method, path, body=payload, headers=headers)
        response = connection.getresponse()
        raw = response.read(1 << 20)
        if response.status != expected:
            raise RuntimeError(
                f"{method} {path} returned HTTP {response.status}, expected {expected}: "
                f"{raw[:1200].decode('utf-8', errors='replace')}"
            )
        try:
            value = json.loads(raw) if raw else None
        except json.JSONDecodeError as exc:
            raise RuntimeError(f"{method} {path} returned invalid JSON: {raw[:500]!r}") from exc
        if not isinstance(value, dict):
            raise RuntimeError(f"{method} {path} returned a non-object JSON response: {value!r}")
        return value
    finally:
        connection.close()


def make_environment(home, runtime_dir):
    proxy = "http://127.0.0.1:1"
    env = {
        "PATH": os.environ.get("PATH", ""),
        "HOME": str(home),
        "XDG_CONFIG_HOME": str(home / ".config"),
        "XDG_DATA_HOME": str(home / ".local" / "share"),
        "XDG_CACHE_HOME": str(home / ".cache"),
        "XDG_RUNTIME_DIR": str(runtime_dir),
        "LANG": os.environ.get("LANG", "C.UTF-8"),
        "TERM": os.environ.get("TERM", "xterm-256color"),
        "CRUSH_CLIENT_SERVER": "1",
        "CRUSH_DISABLE_PROVIDER_AUTO_UPDATE": "1",
        "HTTP_PROXY": proxy,
        "HTTPS_PROXY": proxy,
        "ALL_PROXY": proxy,
        "http_proxy": proxy,
        "https_proxy": proxy,
        "all_proxy": proxy,
        "NO_PROXY": "127.0.0.1,localhost",
        "no_proxy": "127.0.0.1,localhost",
    }
    return env


def write_workflow(path):
    workflow = {
        "schema_version": 1,
        "start": "plan",
        "steps": ["Complete host smoke task"],
        "nodes": [
            {"id": "plan", "kind": "plan", "prompt": "Plan the requested task."},
            {"id": "split", "kind": "split", "prompt": "Prepare its single configured step."},
            {"id": "work", "kind": "agent", "prompt": "Complete the smoke task."},
            {"id": "step_end", "kind": "step_end"},
            {"id": "finish", "kind": "finish"},
        ],
        "edges": [
            {"from": "plan", "to": "split", "when": "next"},
            {"from": "split", "to": "work", "when": "next"},
            {"from": "work", "to": "step_end", "when": "next"},
            {"from": "step_end", "to": "work", "when": "more_steps"},
            {"from": "step_end", "to": "finish", "when": "done"},
        ],
    }
    path.write_text(json.dumps(workflow, indent=2) + "\n", encoding="utf-8")


def main():
    if len(sys.argv) not in (3, 4):
        raise SystemExit("usage: host_smoke.py CRUSH_BINARY JIG_HOST_BINARY [UI_TEST_BINARY]")

    crush_binary = Path(sys.argv[1]).resolve()
    host_binary = Path(sys.argv[2]).resolve()
    for binary in (crush_binary, host_binary):
        if not binary.is_file():
            raise SystemExit(f"binary does not exist: {binary}")
        if not os.access(binary, os.X_OK):
            raise SystemExit(f"binary is not executable: {binary}")

    probe = Path(sys.argv[3]).resolve() if len(sys.argv) == 4 else None
    model = ModelFixture()
    crush = None
    host = None
    with tempfile.TemporaryDirectory(prefix="jig11-host-smoke-") as tmp:
        root = Path(tmp).resolve()
        home = root / "home"
        workspace = root / "workspace"
        state_dir = root / "state"
        for directory in (home, workspace, state_dir):
            directory.mkdir(mode=0o700)
        os.chmod(home, 0o700)
        os.chmod(workspace, 0o700)
        os.chmod(state_dir, 0o700)

        crush_socket = root / "crush.sock"
        host_socket = state_dir / "host.sock"
        token_path = state_dir / "token"
        workflow_path = root / "workflow.json"
        crush_config_path = workspace / "crush.json"
        crush_log_path = root / "crush.log"
        host_log_path = root / "host.log"
        write_workflow(workflow_path)

        crush_config = {
            "options": {
                "disable_default_providers": True,
                "disable_provider_auto_update": True,
                "disable_metrics": True,
            },
            "providers": {
                "local": {
                    "type": "openai-compat",
                    "base_url": model.base_url,
                    "api_key": model.key,
                    "models": [{
                        "id": MODEL_ID,
                        "name": "Jig Host Smoke Fixture",
                        "context_window": 32768,
                    }],
                },
            },
            "models": {
                "large": {"provider": "local", "model": MODEL_ID},
                "small": {"provider": "local", "model": MODEL_ID},
            },
        }
        crush_config_path.write_text(json.dumps(crush_config), encoding="utf-8")

        env = make_environment(home, root)
        try:
            with crush_log_path.open("w", encoding="utf-8") as crush_log:
                crush = subprocess.Popen(
                    [str(crush_binary), "server", "--host", "unix://" + str(crush_socket)],
                    cwd=workspace,
                    env=env,
                    stdout=crush_log,
                    stderr=subprocess.STDOUT,
                )
                deadline = time.monotonic() + 15
                while not crush_socket.exists():
                    if crush.poll() is not None:
                        raise RuntimeError(f"Crush exited during startup with {crush.returncode}")
                    if time.monotonic() >= deadline:
                        raise TimeoutError("Crush did not create its Unix socket")
                    time.sleep(0.05)
                if not stat.S_ISSOCK(crush_socket.lstat().st_mode):
                    raise AssertionError(f"Crush endpoint is not a Unix socket: {crush_socket}")
                os.chmod(crush_socket, 0o600)
                require_mode(crush_socket, 0o600)

            with host_log_path.open("w", encoding="utf-8") as host_log:
                host = subprocess.Popen(
                    [
                        str(host_binary),
                        "-dir", str(workspace),
                        "-state", str(state_dir),
                        "-crush", str(crush_socket),
                        "-workflow", str(workflow_path),
                        *(["-interactive"] if probe else []),
                    ],
                    cwd=workspace,
                    env=env,
                    stdout=host_log,
                    stderr=subprocess.STDOUT,
                )

                token = None
                host_info = None
                deadline = time.monotonic() + 20
                last_connect_error = None
                while time.monotonic() < deadline:
                    if host.poll() is not None:
                        raise RuntimeError(f"Jig host exited during startup with {host.returncode}")
                    if host_socket.is_symlink() or token_path.is_symlink():
                        raise AssertionError("host socket and bearer token must not be symlinks")
                    if token_path.is_file():
                        token = token_path.read_text(encoding="utf-8").strip()
                    if token and host_socket.exists():
                        try:
                            host_info = request_json(host_socket, token, "GET", "/v1/host")
                            break
                        except (ConnectionError, OSError) as exc:
                            last_connect_error = exc
                    time.sleep(0.05)
                if host_info is None:
                    raise TimeoutError(f"Jig host did not become ready: {last_connect_error}")

                if not stat.S_ISSOCK(host_socket.stat().st_mode):
                    raise AssertionError(f"host endpoint is not a Unix socket: {host_socket}")
                require_mode(state_dir, 0o700)
                require_mode(host_socket, 0o600)
                require_mode(token_path, 0o600)
                if len(token) < 32:
                    raise AssertionError("host bearer token is shorter than 32 characters")

                workspace_id = host_info.get("workspace_id")
                workflow_id = host_info.get("workflow_id")
                if not isinstance(workspace_id, str) or not workspace_id:
                    raise AssertionError(f"GET /v1/host omitted workspace_id: {host_info!r}")
                if not isinstance(workflow_id, str) or not workflow_id:
                    raise AssertionError(f"GET /v1/host omitted workflow_id: {host_info!r}")
                if host_info.get("protocol_version") != 1:
                    raise AssertionError(f"unsupported host protocol response: {host_info!r}")

                request_id = str(uuid.uuid4())
                task = "Run the isolated one-step host smoke workflow."
                accepted = request_json(
                    host_socket,
                    token,
                    "POST",
                    "/v1/start",
                    {
                        "workspace_id": workspace_id,
                        "workflow_id": workflow_id,
                        "task": task,
                        "request_id": request_id,
                    },
                    expected=202,
                )
                session_id = accepted.get("session_id")
                if not isinstance(session_id, str) or not session_id:
                    raise AssertionError(f"POST /v1/start omitted session_id: {accepted!r}")

                status_path = (
                    "/v1/sessions/" + quote(session_id, safe="") + "?" +
                    urlencode({"workspace_id": workspace_id})
                )
                deadline = time.monotonic() + POLL_SECONDS
                last_status = None
                while time.monotonic() < deadline:
                    if host.poll() is not None:
                        raise RuntimeError(f"Jig host exited during workflow with {host.returncode}")
                    last_status = request_json(host_socket, token, "GET", status_path)
                    status = last_status.get("status")
                    if status == "completed":
                        break
                    if status in {"failed", "pending_confirmation", "cancelled"}:
                        raise RuntimeError(f"workflow ended in {status}: {last_status!r}")
                    time.sleep(0.2)
                else:
                    raise TimeoutError(f"workflow did not complete within {POLL_SECONDS}s: {last_status!r}")

                if probe:
                    result = subprocess.run(
                        [str(probe), "-test.run=^TestJigConversationProbe$", "-test.v"],
                        env=dict(env, JIG_HOST_STATE=str(state_dir), JIG_PROBE_WORKSPACE=str(workspace)),
                        cwd=workspace, timeout=45, stdout=subprocess.PIPE, text=True,
                    )
                    print(result.stdout, end="")
                    result.check_returncode()
                    if "--- PASS: TestJigConversationProbe " not in result.stdout:
                        raise AssertionError("conversation probe missing or skipped")

                with model.lock:
                    call_count = len(model.requests)
                    tool_call_count = len(model.tool_requests)
                if call_count < 1:
                    raise AssertionError("workflow completed without calling the fake model")
                if tool_call_count:
                    raise AssertionError(f"fake model received {tool_call_count} request(s) with tools")

                print(
                    "host smoke passed: "
                    f"workspace={workspace_id} workflow={workflow_id} session={session_id} "
                    f"status=completed model_calls={call_count} tools=0"
                )
        except Exception as exc:
            stop_process(host)
            stop_process(crush)
            crush_output = read_log(crush_log_path)
            host_output = read_log(host_log_path)
            details = [str(exc)]
            if host_output:
                details.append("--- jig-host log ---\n" + host_output)
            if crush_output:
                details.append("--- Crush log ---\n" + crush_output)
            raise RuntimeError("\n".join(details)) from exc
        finally:
            stop_process(host)
            stop_process(crush)
            model.close()


if __name__ == "__main__":
    main()
