#!/usr/bin/env python3
"""Black-box acceptance for the native Crush /jig panel and interactive host."""

import json
import os
import re
import shutil
import stat
import subprocess
import sys
import tempfile
import threading
import time
import uuid
from pathlib import Path
from urllib.parse import quote, urlencode

from host_smoke import ModelFixture, make_environment, request_json, stop_process


CHAT_TEXT = "JIG_NATIVE_SMOKE_CHAT_OK"
MODEL_ID = "jig-native-smoke"


class ModelScenario:
    """Return predictable text while steering one question and file proposals."""

    def __init__(self):
        self.lock = threading.Lock()
        self.requests = []

    @staticmethod
    def text(request):
        chunks = []
        for message in request.get("messages", []):
            content = message.get("content", "")
            if isinstance(content, list):
                content = "".join(
                    part.get("text", "") for part in content if isinstance(part, dict)
                )
            chunks.append(str(content))
        return "\n".join(chunks)

    def respond(self, request):
        body = self.text(request)
        with self.lock:
            self.requests.append(request)
            if "clarify-first" in body:
                return "Which task should we run?", None
            if "ordinary chat sentinel" in body:
                return CHAT_TEXT, None
            if request.get("stream") and "\nNODE=work\n" in "\n" + body:
                if "NODE=work\nSTEP=1\n" in body and "ask-question" in body and "\nClarification: " not in body:
                    return json.dumps({"jig_clarification": "Which output label should I use?"}), None
                if "deny-file-edit" in body:
                    return json.dumps({"content": "# refused\n"}), None
                if "cancel-smoke" in body:
                    return json.dumps({"content": "# canceled\n"}), None
                return json.dumps({"content": "# approved\n"}), None
            return "NATIVE_SMOKE_OK", None

    def snapshot(self):
        with self.lock:
            return list(self.requests)


def write_workflow(path, argv):
    definition = {
        "schema_version": 1,
        "start": "plan",
        "steps": ["First approval", "Continue approval", "Resume approval"],
        "nodes": [
            {"id": "plan", "kind": "plan", "prompt": "Make a short plan."},
            {"id": "split", "kind": "split", "prompt": "Use the configured steps."},
            {"id": "work", "kind": "agent", "prompt": "Return the approved full source text."},
            {
                "id": "command",
                "kind": "command",
                "prompt": "Run the one-time approved marker command and report its result.",
                "argv": argv,
                "on_failure": "stop",
                "timeout_ms": 10000,
            },
            {"id": "review", "kind": "agent", "prompt": "Review the latest result briefly."},
            {"id": "step_end", "kind": "step_end"},
            {"id": "finish", "kind": "finish"},
        ],
        "edges": [
            {"from": "plan", "to": "split", "when": "next"},
            {"from": "split", "to": "work", "when": "next"},
            {"from": "work", "to": "command", "when": "next"},
            {"from": "command", "to": "review", "when": "next"},
            {"from": "review", "to": "step_end", "when": "next"},
            {"from": "step_end", "to": "work", "when": "more_steps"},
            {"from": "step_end", "to": "finish", "when": "done"},
        ],
    }
    path.write_text(json.dumps(definition, indent=2) + "\n", encoding="utf-8")


def check_binary(path):
    binary = Path(path).resolve()
    if not binary.is_file() or not os.access(binary, os.X_OK):
        raise SystemExit(f"binary must exist and be executable: {binary}")
    return binary


def require(condition, message):
    if not condition:
        raise AssertionError(message)


def wait_until(probe, label, timeout=40, interval=0.1):
    deadline = time.monotonic() + timeout
    last = None
    while time.monotonic() < deadline:
        try:
            last = probe()
            if last:
                return last
        except (ConnectionError, OSError, TimeoutError) as exc:
            last = exc
        time.sleep(interval)
    raise TimeoutError(f"timed out waiting for {label}: {last!r}")


def main():
    if not __debug__:
        raise SystemExit("run without -O; assertions are part of this acceptance")
    if len(sys.argv) != 3:
        raise SystemExit("usage: native_smoke.py CRUSH_BINARY JIG_HOST_BINARY")
    crush_binary, host_binary = map(check_binary, sys.argv[1:])
    for required in ("tmux", "curl"):
        if not shutil.which(required):
            raise SystemExit(f"required executable not found in PATH: {required}")

    scenario = ModelScenario()
    def ordinary(request):
        return "ordinary chat sentinel" in ModelScenario.text(request)
    model = ModelFixture(scenario.respond, allow_chat=ordinary)
    crush = host = event_stream = None
    tmux_started = False
    with tempfile.TemporaryDirectory(prefix="j13-") as temp:
        root = Path(temp).resolve()
        home = root / "home"
        workspace = root / "workspace"
        state_dir = root / "state"
        for directory in (home, workspace, state_dir):
            directory.mkdir(mode=0o700)
            os.chmod(directory, 0o700)
        crush_socket = root / "crush.sock"
        host_socket = state_dir / "host.sock"
        token_path = state_dir / "token"
        workflow_path = root / "workflow.json"
        command_policy_path = root / "commands.json"
        crush_config_path = workspace / "crush.json"
        source_path = workspace / "marker.py"
        marker_log = workspace / "commands.log"
        (workspace / "AGENTS.md").write_text("Probe", encoding="utf-8")
        source_path.write_text("# original\n", encoding="utf-8")

        python = Path(sys.executable).resolve()
        code = 'from pathlib import Path; Path("commands.log").open("a").write("ran" + chr(10))'
        argv = [str(python), "-I", "-S", "-c", code]
        write_workflow(workflow_path, argv)
        command_policy_path.write_text(json.dumps([argv], indent=2) + "\n", encoding="utf-8")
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
                        "name": "Jig Native Smoke Fixture",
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

        crush_log_path = root / "crush.log"
        host_log_path = root / "host.log"
        crush_log = crush_log_path.open("wb", buffering=0)
        host_log = host_log_path.open("wb", buffering=0)
        env = make_environment(home, root)
        env["JIG_HOST_STATE"] = str(state_dir)
        env["LANG"]="C.UTF-8"
        env["TERM"] = "xterm-256color"
        tmux_socket = root / "tmux.sock"
        tm = ["tmux", "-S", str(tmux_socket)]

        def api(path, data=None, status=200):
            curl = ["curl", "-sS", "--unix-socket", str(crush_socket), "-m", "12",
                    "-w", "%{http_code}", "http://localhost/v1" + path]
            if data is not None:
                curl[-1:-1] = ["--json", json.dumps(data)]
            raw = subprocess.check_output(curl)
            actual = int(raw[-3:])
            if actual != status:
                raise RuntimeError(f"Crush API {path}: HTTP {actual}, expected {status}: {raw[:-3]!r}")
            return json.loads(raw[:-3]) if raw[:-3] else None

        def tui(*args):
            return subprocess.check_output(tm + list(args), cwd=workspace, env=env, text=True)

        def capture():
            return tui("capture-pane", "-p")

        def submit(text):
            tui("set-buffer", "-b", "j13-paste", text)
            tui("paste-buffer", "-p", "-b", "j13-paste")
            time.sleep(0.15)
            tui("send-keys", "Enter")

        def type_submit(text):
            for char in text:
                tui("send-keys", "-l", char)
                time.sleep(0.015)
            tui("send-keys", "Enter")

        def panel(text, label, timeout=10):
            return wait_until(lambda: (view if text in (view := capture()) else None), label, timeout)

        def close_panel(marker):
            tui("send-keys", "Escape")
            wait_until(lambda: marker not in capture(), "Esc closes Jig panel", timeout=5)

        def get_host(path, expected=200):
            if not token_path.is_file() or host_socket.is_symlink():
                raise ConnectionError("interactive host endpoint is not ready")
            return request_json(host_socket, token_path.read_text(encoding="utf-8").strip(),
                                "GET", path, expected=expected)

        def host_path(session_id):
            return "/v1/sessions/" + quote(session_id, safe="") + "?" + urlencode({
                "workspace_id": workspace_id,
            })

        def status(session_id):
            return get_host(host_path(session_id))

        def wait_prompt(session_id, kind):
            result = wait_until(
                lambda: (snapshot if (snapshot := status(session_id)).get("prompt") and
                         snapshot["prompt"].get("kind") == kind else None),
                f"{kind} prompt for {session_id}", timeout=60,
            )
            require(result.get("active") is True, f"prompt session is not active: {result!r}")
            require(result["prompt"].get("prompt_id"), f"prompt omitted ID: {result!r}")
            return result

        def wait_inactive(session_id, expected=None):
            result = wait_until(
                lambda: (snapshot if not (snapshot := status(session_id)).get("active") else None),
                f"inactive session {session_id}", timeout=60,
            )
            if expected is not None:
                require(result.get("status") == expected,
                        f"session {session_id} ended {result.get('status')!r}, expected {expected}: {result!r}")
            return result

        def submit_status(session_id):
            submit(f"/jig status {session_id}")
            return panel(f"Jig status {session_id}", f"status panel for {session_id}")

        def answer(session_id, prompt_id, value, label):
            submit(f"/jig answer {session_id} {prompt_id} {value}")
            text = panel(f"Jig accepted {session_id}", f"{label} answer acknowledgement")
            close_panel(f"Jig accepted {session_id}")
            return text

        def ensure_control_not_in_model():
            requests = scenario.snapshot()
            control = [request for request in requests if "/jig " in ModelScenario.text(request)]
            require(not control, f"native control text reached model: {control!r}")

        def start_host():
            nonlocal host
            host = subprocess.Popen(
                [str(host_binary), "-dir", str(workspace), "-state", str(state_dir),
                 "-crush", str(crush_socket), "-workflow", str(workflow_path),
                 "-commands", str(command_policy_path), "-edit", "marker.py", "-writer", "work",
                 "-interactive"],
                cwd=workspace,
                env=env,
                stdout=host_log,
                stderr=subprocess.STDOUT,
            )
            info = wait_until(
                lambda: (response if "interactive" in (response := get_host("/v1/host")).get("capabilities", []) else None),
                "interactive Jig host", timeout=20,
            )
            require(info.get("path") == str(workspace), f"host bound to unexpected directory: {info!r}")
            require(stat.S_IMODE(host_socket.stat().st_mode) == 0o600,
                    f"host socket mode is not private: {stat.S_IMODE(host_socket.stat().st_mode):04o}")
            require(stat.S_IMODE(token_path.stat().st_mode) == 0o600,
                    f"host token mode is not private: {stat.S_IMODE(token_path.stat().st_mode):04o}")
            return info

        def start_and_answer():
            tui("send-keys", "/")
            panel("Jig Status", "slash opens native Jig command", 4)
            close_panel("Jig Status")
            # Check malformed input before dispatching any workflow.
            type_submit("/jig invalid")
            panel("Jig usage", "invalid command diagnostic")
            close_panel("Jig usage")
            require(not scenario.snapshot(), "invalid command reached the model")
            tui("send-keys", "-l", "unsent draft")
            tui("send-keys", "C-p")
            panel("Jig Status", "Ctrl+P commands")
            type_submit("jig define")
            panel("基于", "load default definition")
            tui("send-keys", "C-g", "x", "C-s")
            panel("失败", "reject malformed workflow")
            close_panel("失败")
            tui("send-keys", "C-p")
            type_submit("jig define")
            panel("基于", "reopen draft")
            draft = json.loads(workflow_path.read_text(encoding="utf-8"))
            draft["steps"][0] = "Custom approval"
            tui("send-keys", "C-g")
            tui("set-buffer", "-b", "workflow", json.dumps(draft))
            tui("paste-buffer", "-p", "-b", "workflow")
            tui("send-keys", "C-t")
            panel("校验通过", "validate workflow")
            tui("send-keys", "C-s")
            panel("已发布", "publish workflow")
            close_panel("已发布")
            tui("send-keys", "C-p")
            type_submit("jig select")
            panel("Custom approval", "choose new version")
            tui("send-keys", "Down", "Enter")
            panel("unsent draft", "selection preserved chat draft")
            versions = get_host("/v1/workflows?workspace_id=" + workspace_id)["workflows"]
            require(len(versions) == 2 and not scenario.snapshot(), "selection dispatched work")
            tui("send-keys", "C-p")
            type_submit("jig status")
            panel("New workflow", "new task input")
            close_panel("New workflow")
            panel("unsent draft", "preserved chat draft")
            tui("send-keys", "C-u")
            wait_until(lambda: "unsent draft" not in capture(), "clear draft", timeout=4)
            type_submit("/jig")
            panel("New workflow", "slash selection")
            type_submit("ask-question native smoke 中文")
            question_view = panel("Which output label", "automatic question refresh", 30)
            require(all(x in question_view for x in ("├─", "│  └─", "1/3", "Your answer", "中文")),
                    f"missing workflow hierarchy or action: {question_view}")
            index = get_host("/v1/sessions?workspace_id=" + workspace_id)
            session_id = index["sessions"][0]["session_id"]
            ensure_control_not_in_model()
            close_panel("Which output label")
            selected = versions[0]["workflow_id"].split(":")[-1][:10]
            panel(f"Jig {selected} 1/3", "selected workflow status hint")

            require(status(session_id)["workflow_version"] == versions[0]["workflow_id"],
                    "start did not use selected version")
            question = wait_prompt(session_id, "question")
            question_id = question["prompt"]["prompt_id"]
            status_panel = submit_status(session_id)
            require(f"question {question_id}" in status_panel, f"question prompt ID missing: {status_panel!r}")
            require(f"Jig status {session_id}" in status_panel, "status panel omitted session ID")
            require("active=true" in status_panel, "status panel omitted active prompt state")
            close_panel(f"Jig status {session_id}")
            still_waiting = status(session_id)
            require(still_waiting.get("prompt", {}).get("prompt_id") == question_id,
                    "closing the UI canceled the pending question")
            status_panel = submit_status(session_id)
            require(f"question {question_id}" in status_panel, "reopened panel lost the pending question")
            close_panel(f"Jig status {session_id}")

            # Kill the native client while the host still owns the prompt, then
            # relaunch Crush in the same workspace/session and query it again.
            tui("kill-server")
            wait_until(lambda: subprocess.run(tm + ["has-session"], env=env,
                                              stderr=subprocess.DEVNULL).returncode != 0,
                       "client shutdown", timeout=5)
            tui("new-session", "-d", "-x", "130", "-y", "42", str(crush_binary), "--host",
                "unix://" + str(crush_socket), "--session", tui_session)
            wait_until(tui_ready, "restarted native Crush TUI", timeout=30)
            status_panel = submit_status(session_id)
            require(f"question {question_id}" in status_panel,
                    "restarted client did not find the same pending question")
            close_panel(f"Jig status {session_id}")
            type_submit("/jig")
            panel("Your answer", "question input without ID")
            type_submit("Use green output")
            panel("Replace once", "automatic file approval", 30)
            close_panel("Replace once")
            duplicate = request_json(
                host_socket, token_path.read_text(encoding="utf-8").strip(), "POST",
                "/v1/sessions/" + session_id + "/answer",
                {"workspace_id": workspace_id, "prompt_id": question_id, "answer": "Use green output"},
                expected=409,
            )
            require(duplicate.get("code") == "conflict", f"duplicate answer did not conflict: {duplicate!r}")
            return session_id

        def approve_step(session_id):
            # Approve the one-time file replacement, then the command. Esc closes
            # and reopening the panel must show the same still-pending prompt.
            approval = wait_prompt(session_id, "approval")
            approval_id = approval["prompt"]["prompt_id"]
            status_panel = submit_status(session_id)
            require(f"approval {approval_id}" in status_panel, f"approval ID missing: {status_panel!r}")
            require("Replace once" in status_panel, f"file approval scope missing: {status_panel!r}")
            close_panel(f"Jig status {session_id}")
            require(status(session_id).get("prompt", {}).get("prompt_id") == approval_id,
                    "closing the UI canceled the pending file approval")
            status_panel = submit_status(session_id)
            require(f"approval {approval_id}" in status_panel, "reopened panel lost the file approval")
            close_panel(f"Jig status {session_id}")
            type_submit("/jig")
            panel("Replace once", "keyboard approval")
            tui("send-keys", "Enter")
            time.sleep(0.2)
            require(status(session_id)["prompt"]["prompt_id"] == approval_id, "implicit permission")
            tui("send-keys", "Right", "Enter")
            panel("Run once", "keyboard approval advanced", 30)
            close_panel("Run once")
            wait_until(lambda: source_path.read_text(encoding="utf-8") == "# approved\n", "file replacement")

            approval = wait_prompt(session_id, "approval")
            command_approval_id = approval["prompt"]["prompt_id"]
            type_submit(f"/jig status {session_id}")
            status_panel = panel(f"Jig status {session_id}", "typed slash status panel")
            require(f"approval {command_approval_id}" in status_panel, "command approval ID missing")
            require("Run once" in status_panel, f"command approval scope missing: {status_panel!r}")
            close_panel(f"Jig status {session_id}")
            type_submit("/jig")
            panel("Run once", "command approval without ID")
            tui("send-keys", "Right", "Enter")
            panel("Paused", "automatic pause refresh", 30)
            close_panel("Jig Workflow")
            wait_inactive(session_id, "paused")
            require(marker_log.read_text(encoding="utf-8").splitlines() == ["ran"],
                    "approved command did not run exactly once")
            status_panel = submit_status(session_id)
            require("paused" in status_panel and "Last check" in status_panel and "exit 0" in status_panel,
                    "status panel omitted the paused state or verification")
            close_panel(f"Jig status {session_id}")
            print(f"start/question/file approval/command approval passed: session={session_id}")

        def check_restart(session_id):
            # A disconnected host reports locally. Reopening the same state dir
            # must not advance the checkpoint; status is an explicit re-query.
            model_requests_before_native = len(scenario.snapshot())
            stop_process(host)
            submit(f"/jig status {session_id}")
            disconnected = panel("Jig unavailable", "disconnected-host panel")
            require("/jig status" not in disconnected, "disconnected command was echoed into the panel")
            close_panel("Jig unavailable")
            require(len(scenario.snapshot()) == model_requests_before_native,
                    "disconnected status reached the model")
            info = start_host()
            require(info["workspace_id"] == workspace_id, "workspace identity changed")
            recovered = status(session_id)
            require(recovered.get("status") == "paused" and not recovered.get("active"),
                    f"host restart changed the paused checkpoint: {recovered!r}")
            require(marker_log.read_text(encoding="utf-8").splitlines() == ["ran"],
                    "host restart replayed the approved command")
            status_panel = submit_status(session_id)
            require("paused" in status_panel, "explicit reconnect status did not show paused state")
            close_panel(f"Jig status {session_id}")
            require(len(scenario.snapshot()) == model_requests_before_native,
                    "reconnect status invoked the model")

        def check_resume(session_id):
            # Continue and resume are separately exercised. The final approval
            # is denied and must leave the command side effect unchanged.
            type_submit("/jig")
            panel("enter continue", "continue without ID")
            tui("send-keys", "Enter")
            panel("Run once", "second command approval", 30)
            close_panel("Run once")
            approval = wait_prompt(session_id, "approval")
            status_panel = submit_status(session_id)
            require(f"approval {approval['prompt']['prompt_id']}" in status_panel,
                    "continued step omitted its approval ID")
            close_panel(f"Jig status {session_id}")
            answer(session_id, approval["prompt"]["prompt_id"], "allow", "continued command")
            wait_inactive(session_id, "paused")
            require(marker_log.read_text(encoding="utf-8").splitlines() == ["ran", "ran"],
                    "continued command did not run exactly once")

            submit(f"/jig resume {session_id}")
            accepted = panel(f"Jig accepted {session_id}", "resume acknowledgement")
            require("Jig accepted " + session_id in accepted, f"resume was not accepted: {accepted!r}")
            close_panel(f"Jig accepted {session_id}")
            approval = wait_prompt(session_id, "approval")
            status_panel = submit_status(session_id)
            require(f"approval {approval['prompt']['prompt_id']}" in status_panel,
                    "resumed step omitted its approval ID")
            close_panel(f"Jig status {session_id}")
            answer(session_id, approval["prompt"]["prompt_id"], "deny", "command refusal")
            denied = wait_inactive(session_id, "pending_confirmation")
            require(denied.get("prompt") is None, f"denied command left a prompt active: {denied!r}")
            require(marker_log.read_text(encoding="utf-8").splitlines() == ["ran", "ran"],
                    "denied command ran or repeated a prior action")
            print(f"continue/resume/command refusal passed: session={session_id}")

        def check_two_clients():
            # Denying a file replacement preserves the current source and never
            # reaches the configured command node.
            submit("/jig start deny-file-edit native smoke")
            started = panel("Jig started ", "file refusal start panel")
            deny_match = re.search(r"Jig started ([0-9a-f]{32})", started)
            require(deny_match is not None, f"file refusal start omitted session ID: {started!r}")
            deny_session = deny_match.group(1)
            close_panel("Jig started")
            approval = wait_prompt(deny_session, "approval")
            require("Replace once" in approval["prompt"].get("text", ""),
                    f"expected file approval, got {approval!r}")
            status_panel = submit_status(deny_session)
            require(f"approval {approval['prompt']['prompt_id']}" in status_panel,
                    "file refusal status omitted approval ID")
            close_panel(f"Jig status {deny_session}")
            deny_prompt = approval["prompt"]["prompt_id"]
            first_window = tui("display-message", "-p", "#{window_id}").strip()
            peer = api(crush_workspace + "/sessions", {"title": "Independent chat"})["id"]
            tui("new-window", "-n", "peer", str(crush_binary), "--host",
                "unix://" + str(crush_socket), "--session", peer)
            wait_until(tui_ready, "second native client", timeout=20)
            require(deny_prompt in submit_status(deny_session), "second client lost approval")
            close_panel(f"Jig status {deny_session}")

            # Cancel is target-specific and removes the unresolved approval
            # without running either the edit or the command.
            submit("/jig start cancel-smoke native smoke")
            started = panel("Jig started ", "cancel start panel")
            cancel_match = re.search(r"Jig started ([0-9a-f]{32})", started)
            require(cancel_match is not None, f"cancel start omitted session ID: {started!r}")
            cancel_session = cancel_match.group(1)
            close_panel("Jig started")
            approval = wait_prompt(cancel_session, "approval")
            status_panel = submit_status(cancel_session)
            require(f"approval {approval['prompt']['prompt_id']}" in status_panel,
                    "cancel target approval omitted prompt ID")
            close_panel(f"Jig status {cancel_session}")
            type_submit("/jig")
            panel("cancel-smoke", "latest selected workflow")
            tui("send-keys", "C-Right")
            panel("deny-file-edit", "switch without ID")
            close_panel("Jig Workflow")
            submit(f"/jig answer {cancel_session} {deny_prompt} allow")
            panel("HTTP 409", "cross-session answer rejected")
            close_panel("HTTP 409")
            submit(f"/jig cancel {cancel_session}")
            accepted = panel(f"Jig accepted {cancel_session}", "cancel acknowledgement")
            require("Jig accepted " + cancel_session in accepted, f"cancel was not accepted: {accepted!r}")
            close_panel(f"Jig accepted {cancel_session}")
            canceled = wait_inactive(cancel_session)
            require(canceled.get("prompt") is None, f"cancel left a prompt active: {canceled!r}")
            require(source_path.read_text(encoding="utf-8") == "# approved\n",
                    "canceled file approval changed the source")
            require(marker_log.read_text(encoding="utf-8").splitlines() == ["ran", "ran"],
                    "canceled session executed the command")
            print(f"cancel and target isolation passed: session={cancel_session}")

            require(deny_prompt in submit_status(deny_session), "cancel affected the other workflow")
            close_panel(f"Jig status {deny_session}")
            answer(deny_session, deny_prompt, "deny", "file refusal")
            wait_inactive(deny_session, "pending_confirmation")
            require(source_path.read_text(encoding="utf-8") == "# approved\n",
                    "denied file replacement changed the source")
            require(marker_log.read_text(encoding="utf-8").splitlines() == ["ran", "ran"],
                    "denied file replacement reached the command node")

            tui("select-window", "-t", first_window)
            submit(f"/jig answer {deny_session} {deny_prompt} allow")
            panel("HTTP 409", "second client already answered")
            close_panel("HTTP 409")
            pending = submit_status(deny_session)
            require("pending_confirmation" in pending and "confirm" in pending and "retry" in pending,
                    "missing recovery options")
            close_panel(f"Jig status {deny_session}")
            require(not api(crush_workspace + "/sessions/" + peer + "/messages"),
                    "workflow control polluted the second chat")
            print("two native clients: wrong session and late answers rejected, other workflow preserved")

        def check_editor():
            tui("send-keys", "C-p")
            type_submit("jig select")
            panel("Custom approval", "editor version list")
            tui("send-keys", "Down", "Enter")
            panel("Ctrl+Y 切换 · 聊天", "chat is still default")
            submit("clarify-first")
            panel("Which task should we run?", "clarification in chat", 25)
            tui("send-keys", "C-y")
            panel("Enter 提交首步", "explicit start mode")
            task = "ask-question editor-only"
            type_submit(task)
            view = panel("回答 · Which output label", "editor question", 30)
            require("Jig Workflow" not in view, "editor opened status")
            sid = get_host("/v1/sessions?workspace_id=" + workspace_id)["sessions"][0]["session_id"]
            require(status(sid)["task"] == task and sid[:10] in view, "wrong input or target")
            tui("send-keys", "C-y", "C-y")
            panel("Enter 提交首步", "second start mode")
            type_submit("ask-question another-run")
            panel("回答 · Which output label", "second question", 30)
            other = get_host("/v1/sessions?workspace_id=" + workspace_id)["sessions"][0]["session_id"]
            require(other != sid and other[:10] in capture(), "second run not bound")
            other_prompt = wait_prompt(other, "question")["prompt"]["prompt_id"]
            tui("send-keys", "C-y", "C-y", "C-y")
            panel(sid[:10] + " · 回答", "choose earlier instance", 15)
            type_submit("blue label")
            panel("空 Enter 查看审批", "editor approval", 25)
            require(status(other)["prompt"]["prompt_id"] == other_prompt,
                    "response reached wrong instance")
            prompt = wait_prompt(sid, "approval")["prompt"]["prompt_id"]
            type_submit("allow")
            time.sleep(0.3)
            require(status(sid)["prompt"]["prompt_id"] == prompt and "allow" in capture(),
                    "plain text authorized or lost draft")
            tui("send-keys", "C-u", "Enter")
            panel("一次性审批", "explicit approval form")
            panel("Run once", "command scope")
            tui("send-keys", "Right", "Enter")
            panel("Enter 继续", "editor pause", 30)
            tui("send-keys", "Enter")
            panel("空 Enter 查看审批", "continued in editor", 30)
            tui("send-keys", "Enter")
            panel("Run once", "second approval")
            tui("send-keys", "Left", "Enter")
            wait_inactive(sid, "pending_confirmation")
            history = json.dumps(api(crush_workspace + "/sessions/" + tui_session + "/messages"))
            require("clarify-first" in history and task not in history and "blue label" not in history,
                    "workflow draft leaked into chat")
            tui("send-keys", "C-p")
            type_submit("jig select")
            panel("解除选择", "deselect option")
            tui("send-keys", "Up", "Enter")
            panel("Ctrl+Y 切换 · 聊天", "deselection resets target")
            tui("send-keys", "C-y")
            panel(sid[:10], "deselection removes new start")
            require("Enter 提交首步" not in capture(), "stale selection")
            print("editor clarification, multiple runs, answer, approval, continue and deselection passed")

        def check_chat():
            # Plain chat remains the only thing written to this TUI session.
            before_chat = len(scenario.snapshot())
            submit("ordinary chat sentinel")
            def ordinary_chat_seen():
                return any("ordinary chat sentinel" in ModelScenario.text(req)
                           for req in scenario.snapshot()[before_chat:])

            wait_until(ordinary_chat_seen, "ordinary chat model request", timeout=20)
            wait_until(lambda: (view if CHAT_TEXT in (view := capture()) else None),
                       "ordinary chat reply", timeout=20)
            messages = api(crush_workspace + "/sessions/" + tui_session + "/messages")
            history_text = json.dumps(messages, ensure_ascii=False)
            require("ordinary chat sentinel" in history_text,
                    "ordinary chat was not persisted in the Crush TUI session")
            require("/jig " not in history_text,
                    f"native controls leaked into Crush chat history: {history_text!r}")
            ensure_control_not_in_model()
            all_requests = scenario.snapshot()
            with model.lock:
                require(all(ordinary(req) for req in model.tool_requests), "workflow received tools")
            print(f"ordinary chat isolation passed: model_requests={len(all_requests) - before_chat}")

        try:
            crush = subprocess.Popen(
                [str(crush_binary), "server", "--host", "unix://" + str(crush_socket)],
                cwd=workspace,
                env=env,
                stdout=crush_log,
                stderr=subprocess.STDOUT,
            )
            wait_until(crush_socket.exists, "Crush Unix socket", timeout=20)
            require(stat.S_ISSOCK(crush_socket.lstat().st_mode), "Crush endpoint is not a Unix socket")
            os.chmod(crush_socket, 0o600)

            client_id = str(uuid.uuid4())
            workspace_record = api("/workspaces", {"path": str(workspace), "client_id": client_id})
            crush_workspace = "/workspaces/" + workspace_record["id"]
            tui_session = api(crush_workspace + "/sessions", {"title": "Jig Native Smoke"})["id"]
            event_stream = subprocess.Popen(
                ["curl", "-sS", "-N", "--unix-socket", str(crush_socket),
                 "http://localhost/v1" + crush_workspace + "/events?client_id=" + client_id],
                stdout=subprocess.PIPE,
                stderr=subprocess.DEVNULL,
                env=env,
            )
            threading.Thread(target=lambda: sum(1 for _ in event_stream.stdout), daemon=True).start()
            time.sleep(0.2)
            api(crush_workspace + "/current-session?client_id=" + client_id, {"session_id": tui_session})
            api(crush_workspace + "/agent/init", {"interactive": True})
            require(api(crush_workspace + "/agent")["is_ready"], "Crush agent failed to initialize")

            info = start_host()
            workspace_id = info["workspace_id"]
            tmux_started = True
            tui("new-session", "-d", "-x", "130", "-y", "42", str(crush_binary), "--host",
                "unix://" + str(crush_socket), "--session", tui_session)

            def tui_ready():
                view = capture()
                if "choose a provider and model" in view:
                    tui("send-keys", "Enter")
                    time.sleep(0.4)
                    view = capture()
                return view if "NORMAL" in view else None

            wait_until(tui_ready, "native Crush TUI", timeout=30)
            time.sleep(0.2)
            require(not scenario.snapshot(), "model was called before any smoke action")

            session_id = start_and_answer()
            approve_step(session_id)
            check_restart(session_id)
            check_resume(session_id)
            check_two_clients()
            check_chat()
            check_editor()
        except Exception as exc:
            last_view = capture() if tmux_started else ""
            stop_process(host)
            stop_process(crush)
            crush_output = crush_log_path.read_text(encoding="utf-8", errors="replace")[-8000:]
            host_output = host_log_path.read_text(encoding="utf-8", errors="replace")[-8000:]
            details = [str(exc), last_view]
            if host_output:
                details.append("--- jig-host log ---\n" + host_output)
            if crush_output:
                details.append("--- Crush log ---\n" + crush_output)
            raise RuntimeError("\n".join(details)) from exc
        finally:
            if tmux_started:
                subprocess.run(tm + ["kill-server"], env=env, stderr=subprocess.DEVNULL, check=False)
            if event_stream:
                event_stream.terminate()
                try:
                    event_stream.wait(timeout=3)
                except subprocess.TimeoutExpired:
                    event_stream.kill()
            stop_process(host)
            stop_process(crush)
            host_log.close()
            crush_log.close()
            model.close()


if __name__ == "__main__":
    main()
