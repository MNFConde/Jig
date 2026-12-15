"""Kill either process while the post-write review is awaiting its answer."""
import argparse
import os
import sys
import tempfile
import threading
from pathlib import Path

from coding_smoke import Case, prepare, wait_until
from host_smoke import ModelFixture, request_json, stop_process


def exercise(root, args, victim):
    blocked, release = threading.Event(), threading.Event()
    case = Case(args.codex)

    def respond(req):
        result = case.respond(req)
        if result[1] and case.nodes[-1] == "review":
            blocked.set()
            if not release.wait(40):
                raise TimeoutError("fault not injected")
        return result

    model = ModelFixture(respond)
    report = model.server.handle_error

    def report_unexpected(request, address):
        # Killing the client during a held response closes the model stream.
        if not (release.is_set() and isinstance(sys.exception(), (BrokenPipeError, ConnectionResetError))):
            report(request, address)

    model.server.handle_error = report_unexpected
    processes = []

    def launch(*argv):
        process = start(*argv)
        processes.append(process)
        return process

    def server():
        process = launch(args.crush.resolve(), "server", "--host", "unix://" + str(sock))
        wait_until(sock.exists)
        sock.chmod(0o600)
        return process

    def host():
        token_file = state / "token"
        previous = token_file.read_text() if token_file.exists() else ""
        process = launch(args.host.resolve(), "-dir", ws, "-crush", sock, "-state", state,
                         "-workflow", root / "workflow.json", "-commands", root / "commands.json",
                         "-edit", "calc.py", "-writer", "work")
        wait_until(lambda: control.exists() and token_file.exists()
                   and token_file.stat().st_size and token_file.read_text() != previous)
        return process, token_file.read_text().strip()

    def get(path):
        return request_json(control, token, "GET", path)

    def post(path, data, expected=202):
        return request_json(control, token, "POST", path, data, expected)

    def idle():
        status = get(query)
        return status if not status["active"] else None

    try:
        ws, state, sock, control, start = prepare(root, model)
        crush = server()
        jig, token = host()
        info = get("/v1/host")
        workspace = info["workspace_id"]
        body = dict(workspace_id=workspace, request_id="original", workflow_id=info["workflow_id"],
                    task="Fix add(a,b) to return a+b.")
        sid = post("/v1/start", body)["session_id"]
        path = "/v1/sessions/" + sid
        query = path + "?workspace_id=" + workspace
        assert blocked.wait(1000 if args.codex else 30), get(query)
        before = get(query)
        source = ws / "calc.py"
        written = source.stat()
        assert before["active"], before
        assert "return a + b" in source.read_text()
        assert (ws / "checks.log").read_text() == "RED\nGREEN\n"
        process = jig if victim == "host" else crush
        process.kill()
        process.wait(timeout=5)
        release.set()
        if victim == "host":
            jig, token = host()
        else:
            sock.unlink(missing_ok=True)
            crush = server()
        assert post("/v1/start", body)["session_id"] == sid
        status = wait_until(idle, 300 if args.codex else 25)
        checkpoint = before["checkpoint_id"]
        request = dict(workspace_id=workspace, checkpoint_id=checkpoint, request_id="recover")
        if status["status"] == "ready":
            post(path + "/resume", request)
            status = wait_until(idle, 300 if args.codex else 25)
        assert status["status"] == "pending_confirmation", status
        assert status["checkpoint_id"] == checkpoint and status["pending_actions"] == ["agent:1:review"], status
        post(path + "/resume", dict(request, request_id="blind"), 409)
        assert case.nodes.count("review") == 1
        request.update(request_id="explicit", revision=status["revision"], action_id="agent:1:review", retry=True)
        for _ in range(2):
            post(path + "/resume", request)
        status = wait_until(idle, 300 if args.codex else 25)
        assert status["status"] == "paused" and status["checkpoint_id"] != checkpoint, status
        assert case.nodes.count("review") == 2 and case.nodes.count("work") == 1
        assert os.path.samestat(written, source.stat())
        assert (ws / "checks.log").read_text() == "RED\nGREEN\n"
        print(victim, "killed, checkpoint retained, only review retried, paused")
    finally:
        release.set()
        for process in reversed(processes):
            stop_process(process)
        model.close()


if __name__ == "__main__":
    if not __debug__:
        raise SystemExit("assertions required")
    parser = argparse.ArgumentParser()
    parser.add_argument("crush", type=Path)
    parser.add_argument("host", type=Path)
    parser.add_argument("--codex", action="store_true", help="send synthetic workflow prompts to Codex (uses quota)")
    args = parser.parse_args()
    for victim in ("host", "crush"):
        with tempfile.TemporaryDirectory(prefix="j15-") as tmp:
            exercise(Path(tmp), args, victim)
