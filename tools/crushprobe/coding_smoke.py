"""Exercise the authorized edit against synthetic data, optionally via Codex CLI."""
import argparse
import json
import os
import re
import sqlite3
import subprocess
import tempfile
import time
import uuid
from pathlib import Path

from coding_case import setup
from host_smoke import ModelFixture, make_environment, request_json, stop_process, MODEL_ID


def codex(prompt):
    with tempfile.TemporaryDirectory() as cwd:
        result = subprocess.run(
            ["codex", "exec", "--skip-git-repo-check", "--ephemeral", "-s", "read-only",
             "--json", "-"], input="No tools. Reply only to this isolated workflow node. "
             "Use one brief sentence unless JSON requested. Task: fix add(a,b) to return a+b.\n" + prompt,
            cwd=cwd, text=True, capture_output=True, timeout=120, check=True)
    answer = usage = None
    for line in result.stdout.splitlines():
        event = json.loads(line)
        if event["type"] == "item.completed":
            item = event["item"]
            if item["type"] == "agent_message":
                answer = item["text"]
            elif item["type"] != "reasoning":
                raise RuntimeError("unexpected model action")
        if event["type"] == "turn.completed":
            usage = event["usage"]
    if not answer or not usage:
        raise RuntimeError("missing Codex result")
    return answer, usage["input_tokens"], usage["output_tokens"]


class Case:
    def __init__(self, real):
        self.real = real
        self.nodes = []
        self.tokens = [0, 0]
        self.samples = []

    def respond(self, req):
        # Crush also generates auxiliary titles. Only workflow prompts are
        # forwarded to the real model. No system prompts or local config.
        content = next((m["content"] for m in reversed(req["messages"])
                        if m["role"] == "user"), "")
        if isinstance(content, list):
            content = "".join(x.get("text", "") for x in content)
        match = re.match(r"NODE=(\w+)\nSTEP=(\d+)\n", content)
        if not match or not req.get("stream"):
            return "Addition", None
        node, step = match.groups()
        prompt = content[match.start():]
        self.nodes.append(node)
        print("step", step, node, flush=True)
        if self.real:
            text, inp, out = codex(prompt)
        else:
            text = json.dumps({"content": "def add(a, b):\n    return a + b\n"}) if node == "work" else node + " checked"
            inp, out = 150, 12
        self.samples.append((inp, out))
        self.tokens[0] += inp
        self.tokens[1] += out
        return text, {"prompt_tokens": inp, "completion_tokens": out, "total_tokens": inp + out}


def wait_until(probe, timeout=25):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        result = probe()
        if result:
            return result
        time.sleep(.1)
    raise TimeoutError("workflow timed out")


def prepare(root, model):
    home, ws, state = (root / name for name in ("home", "workspace", "state"))
    for path in (home, ws, state):
        path.mkdir(mode=0o700)
    setup(root, ws)
    config = {"options": {"disable_default_providers": True, "disable_provider_auto_update": True,
                          "disable_metrics": True},
              "providers": {"local": {"type": "openai-compat", "base_url": model.base_url,
                                      "api_key": model.key, "models": [{"id": MODEL_ID,
                                      "name": "coding", "context_window": 128000}]}},
              "models": {k: {"provider": "local", "model": MODEL_ID} for k in ("large", "small")}}
    (ws / "crush.json").write_text(json.dumps(config))
    sock, host_sock = root / "crush.sock", state / "host.sock"
    env = make_environment(home, root)

    def start(*argv):
        return subprocess.Popen(argv, cwd=ws, env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)

    return ws, state, sock, host_sock, start


def exercise(root, args, model, case):
    ws, state, sock, host_sock, start = prepare(root, model)
    host = None
    crush = start(args.crush.resolve(), "server", "--host", "unix://" + str(sock))
    try:
        wait_until(sock.exists)
        sock.chmod(0o600)
        for step in (1, 2):
            host = start(args.host.resolve(), "-dir", ws, "-crush", sock, "-state", state,
                         "-workflow", root / "workflow.json", "-commands", root / "commands.json",
                         "-edit", "calc.py", "-writer", "work")
            wait_until(host_sock.exists)
            token = (state / "token").read_text().strip()

            def get(path):
                return request_json(host_sock, token, "GET", path)

            info = get("/v1/host")
            assert "single-file-edit" in info["capabilities"]
            body = {"workspace_id": info["workspace_id"], "request_id": str(uuid.uuid4())}
            if step == 1:
                path = "/v1/start"
                body.update(workflow_id=info["workflow_id"], task="Fix add(a,b) to return a+b.")
            else:
                assert get(query)["usage"] == status["usage"]
                path = "/v1/sessions/" + sid + "/continue"
                body["checkpoint_id"] = status["checkpoint_id"]
            for _ in range(2):
                accepted = request_json(host_sock, token, "POST", path, body, 202)
                sid = accepted["session_id"]
            query = "/v1/sessions/" + sid + "?workspace_id=" + info["workspace_id"]
            status = wait_until(lambda: (s if not (s := get(query))["active"] else None), 1000)
            print(status, case.tokens, flush=True)
            assert status["status"] == ("paused" if step == 1 else "completed")
            assert status["usage"] == dict(input_tokens=case.tokens[0], output_tokens=case.tokens[1], unknown_attempts=0)
            stop_process(host)
            source = (ws / "calc.py").stat()
            if step == 1:
                before = source
            else:
                assert os.path.samestat(before, source)
        assert (ws / "checks.log").read_text().splitlines() == ["RED", "GREEN", "GREEN", "GREEN"]
        assert not model.tool_requests
        assert case.nodes == ["plan", "split", "split"] + ["explore", "test", "work", "verify", "review", "summary"] * 2
        with sqlite3.connect(state / "sessions.db") as db:
            rows = db.execute("SELECT seq,event_type,node_id,data FROM events ORDER BY seq").fetchall()
            assert [r[0] for r in rows] == list(range(1, len(rows)+1))
            assert rows[11][1] == "paused"
            assert [r[2] for r in rows if r[1] in ("phase", "command")] == case.nodes[3:]
            results = [json.loads(r[3])["result"] for r in rows if r[1] == "command"]
            assert [(r["exit_code"], r["stdout"].strip()) for r in results] == [
                (1, "RED"), (0, "GREEN"), (0, "GREEN"), (0, "GREEN")]
            usage = db.execute("SELECT input,output FROM host_attempts a LEFT JOIN host_usage "
                               "USING(run_id) ORDER BY a.rowid").fetchall()
            assert usage == case.samples
            print("events", len(rows), "checks RED GREEN GREEN GREEN")
    finally:
        stop_process(host)
        stop_process(crush)


if __name__ == "__main__":
    if not __debug__:
        raise SystemExit("assertions required")
    parser = argparse.ArgumentParser()
    parser.add_argument("crush", type=Path)
    parser.add_argument("host", type=Path)
    parser.add_argument("--codex", action="store_true")
    args = parser.parse_args()
    case = Case(args.codex)
    model = ModelFixture(case.respond)
    try:
        with tempfile.TemporaryDirectory(prefix="j12-") as tmp:
            exercise(Path(tmp), args, model, case)
    finally:
        model.close()
