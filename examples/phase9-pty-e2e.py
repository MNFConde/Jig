#!/usr/bin/env python3
"""Exercise stage 9 TUI workflows on native PTY/ConPTY terminals."""

import importlib.util
import json
import os
from pathlib import Path
import re
import shutil
import sqlite3
import sys
import tempfile
import threading
import time
import http.server
import urllib.request

spec = importlib.util.spec_from_file_location("phase5", Path(__file__).with_name("phase5-pty-e2e.py"))
phase5 = importlib.util.module_from_spec(spec)
spec.loader.exec_module(phase5)


def clean_env():
    env = {key: value for key, value in os.environ.items() if not key.upper().startswith("JIG_")}
    env["TERM"] = "xterm-256color"
    env["PYTHONIOENCODING"] = "utf-8"
    return env


def cli(binary, db, *args):
    return json.loads(phase5.run_cli(str(binary), str(db), *map(str, args)))


def workflow(model_url, prompt):
    return {
        "schema_version": 2,
        "start": "plan",
        "model": {"model": "jig-phase9-e2e", "base_url": model_url, "timeout_ms": 60000},
        "nodes": [
            {"id": "plan", "kind": "plan", "prompt": "Create a concise plan."},
            {"id": "split", "kind": "split", "prompt": "Return exactly two ordered steps."},
            {"id": "agent", "kind": "agent", "prompt": prompt},
            {"id": "step_end", "kind": "step_end"},
            {"id": "finish", "kind": "finish"},
        ],
        "edges": [
            {"from": "plan", "to": "split", "when": "next"},
            {"from": "split", "to": "agent", "when": "next"},
            {"from": "agent", "to": "step_end", "when": "next"},
            {"from": "step_end", "to": "agent", "when": "more_steps"},
            {"from": "step_end", "to": "finish", "when": "done"},
        ],
    }


def write_workflow(path, definition):
    path.write_text(json.dumps(definition, ensure_ascii=False, indent=2), encoding="utf-8")


def publish(binary, db, path, definition):
    write_workflow(path, definition)
    result = cli(binary, db, "workflow", "publish", path)
    version = result.get("workflow_version")
    if not version:
        raise RuntimeError(f"workflow publish returned no version: {result}")
    return version


def state(binary, db, session_id):
    return cli(binary, db, "session", "status", "--session", session_id)


def events(binary, db, session_id):
    return cli(binary, db, "session", "events", "--session", session_id)


def latest_session(db):
    connection = sqlite3.connect(db)
    try:
        row = connection.execute("select session_id, status, workflow_version from sessions order by rowid desc limit 1").fetchone()
    finally:
        connection.close()
    if row is None:
        raise RuntimeError("no durable session found")
    return row


def wait_new_session(db, previous_id, timeout=15, terminal=None):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        current = latest_session(db)
        if current[0] != previous_id:
            return current
        time.sleep(0.05)
    details = ""
    if terminal:
        try:
            terminal.drain("__phase9_unreachable__", 0.5, "collect new-session diagnostics")
        except RuntimeError:
            pass
        details = f"; screen={terminal.screen.text()[-1800:]}; terminal={terminal.text()[-2500:]}"
    raise RuntimeError(f"a new session was not persisted within {timeout} seconds{details}")


def refresh_history(terminal, expected, description):
    since = len(terminal.output)
    terminal.send("/history\r")
    terminal.drain("会话已打开", 10, f"{description} refresh", since=since)
    terminal.drain(expected, 10, description)


def assert_active_version(binary, db, expected):
    active = cli(binary, db, "workflow", "active")
    actual = active.get("workflow_version")
    if actual != expected:
        raise RuntimeError(f"active workflow version {actual!r}, expected {expected!r}")


def first_start_acceptance(binary, root, model_url):
    db = root / "stage9-first-start.db"
    work = root / "stage9-first-start-work"
    work.mkdir()
    env = clean_env()
    # Keep the model name compact and distinct for narrow terminal diagnostics.
    env.update(JIG_MODEL="p9-first", JIG_MODEL_BASE_URL=model_url)
    terminal = phase5.Terminal([str(binary), "--db", str(db), "tui", "--workdir", str(work)], env, str(work))
    try:
        terminal.drain("ready", 20, "first-start session ready")
        terminal.send("/settings refresh\r")
        terminal.drain("模型：p9-first", 20, "first-start model reuse")
        terminal.send("\x1b")
        terminal.drain("交互 TUI · 首页", 8, "return after first-start model check")
        start = len(terminal.output)
        terminal.send("阶段九首次启动中文任务\r")
        terminal.drain("推进完成：paused", 60, "first-start task pause", since=start)
        session_id, status, _ = latest_session(db)
        if status != "paused":
            raise RuntimeError(f"first-start session status is {status}, expected paused")
        terminal.send("/sessions\r")
        terminal.drain("本页", 10, "first-start session discovery")
        terminal.send("/find stage9-first-start-work\r")
        terminal.drain("已定位会话", 10, "first-start session search")
        terminal.send("\r")
        terminal.drain(f"会话 {session_id}  ·  paused", 15, "first-start session open")
        refresh_history(terminal, "阶段九首次启动中文任务", "first-start history")
    finally:
        terminal.close()

    reopened = phase5.Terminal([str(binary), "--db", str(db), "tui", "--workdir", str(work), "--session", session_id], env, str(work))
    try:
        reopened.drain(f"会话 {session_id}  ·  paused", 15, "first-start session restart")
        reopened.drain("阶段九首次启动中文任务", 8, "history after process restart")
        reopened.send("/continue\r")
        reopened.drain(f"会话 {session_id}  ·  completed", 60, "resume after process restart")
    finally:
        reopened.close()
    print("first-start PTY: environment model reuse, Chinese task, session discovery/history, process restart and pause recovery passed")


def local_acceptance(binary, root, model_url):
    db = root / "stage9-local.db"
    work = root / "stage9-local-work"
    target_work = root / "stage9-list-target"
    work.mkdir()
    target_work.mkdir()
    initial_file = root / "stage9-initial.json"
    v1 = publish(binary, db, initial_file, workflow(model_url, "Original agent prompt."))
    old = cli(binary, db, "session", "create", "--workdir", work)
    target = cli(binary, db, "session", "create", "--workdir", target_work)

    draft_path = root / "stage9-draft.json"
    draft = workflow(model_url, "Draft agent prompt.")
    draft["future_extension"] = {"retained": ["stage9", "草稿"]}
    draft["nodes"][2]["future_node_option"] = {"keep": True}
    write_workflow(draft_path, draft)
    valid_draft_path = root / "stage9-valid-draft.json"
    write_workflow(valid_draft_path, workflow(model_url, "阶段九中文草稿提示"))
    saved_path = root / "stage9-saved-draft.json"
    env = clean_env()
    env.update(JIG_MODEL="jig-phase9-e2e", JIG_MODEL_BASE_URL=model_url)
    terminal = phase5.Terminal(
        [str(binary), "--db", str(db), "tui", "--workdir", str(work), "--session", old["session_id"]],
        env,
        str(work),
    )
    try:
        terminal.drain(f"会话 {old['session_id']}  ·  ready", 15, "local session start")

        terminal.resize(10, 50)
        terminal.send("/help\r")
        terminal.drain("工作流：/workflow", 10, "compact help in a small terminal")
        terminal.resize(40, 140)
        terminal.send("\x1b")
        terminal.drain("交互 TUI · 首页", 10, "restore full terminal after compact layout")

        # Exercise the menu with keyboard input, then return to the command path.
        terminal.send("\t2")
        terminal.drain("交互 TUI · 工作流", 8, "keyboard workflow navigation")
        terminal.drain("活跃工作流版本", 5, "active workflow version")
        terminal.send("\x1b")
        terminal.drain("交互 TUI · 首页", 5, "navigation return")

        terminal.send("/workflow load " + json.dumps(str(draft_path), ensure_ascii=False) + "\r")
        terminal.drain("已载入草稿并保留解析诊断", 10, "unknown-field workflow draft load")
        terminal.send('/workflow set nodes.agent.prompt "阶段九中文草稿提示"\r')
        terminal.drain("原始未知字段仍保留", 5, "workflow field edit")
        terminal.send("/workflow save " + json.dumps(str(saved_path), ensure_ascii=False) + "\r")
        terminal.drain("工作流草稿已保存到新文件", 10, "non-overwriting workflow save")
        saved = json.loads(saved_path.read_text(encoding="utf-8"))
        if saved.get("future_extension") != {"retained": ["stage9", "草稿"]}:
            raise RuntimeError("workflow save dropped an unknown top-level field")
        if saved["nodes"][2].get("future_node_option") != {"keep": True}:
            raise RuntimeError("workflow save dropped an unknown node field")

        terminal.send("/workflow load " + json.dumps(str(valid_draft_path), ensure_ascii=False) + "\r")
        terminal.drain("已从客户端文件载入草稿", 10, "valid workflow reload")
        terminal.send("/workflow set model.timeout_ms -1\r")
        terminal.send("/workflow validate\r")
        terminal.drain("工作流草稿无效，原文已保留", 12, "invalid workflow diagnostics")
        assert_active_version(binary, db, v1)

        terminal.send("/workflow set model.timeout_ms 60000\r")
        terminal.send("/workflow validate\r")
        terminal.drain("工作流校验通过", 12, "workflow validation")
        terminal.send("/workflow publish\r")
        terminal.drain("发布成功", 15, "workflow publication")
        v2 = cli(binary, db, "workflow", "active").get("workflow_version")
        if not v2 or v2 == v1:
            raise RuntimeError(f"published workflow did not create a new active version: v1={v1}, v2={v2}")

        terminal.send("/sessions\r")
        terminal.drain("本页", 10, "local session list")
        terminal.send("/find stage9-list-target\r")
        terminal.drain("已定位会话", 10, "cross-page session search")
        terminal.send("\r")
        terminal.drain(f"会话 {target['session_id']}  ·  ready", 15, "keyboard session selection")
        if state(binary, db, old["session_id"]).get("workflow_version") != v1:
            raise RuntimeError("publishing a workflow changed the existing session binding")

        previous_id = latest_session(db)[0]
        terminal.send("/new\r")
        new_id, _, new_version = wait_new_session(db, previous_id, terminal=terminal)
        terminal.drain(f"会话 {new_id}  ·  ready", 15, "new local session")
        if new_version != v2:
            raise RuntimeError(f"new session bound {new_version}, expected active {v2}")
        terminal.send("阶段九中文输入验收\r")
        terminal.drain("paused", 45, "Chinese task and step pause")
        refresh_history(terminal, "阶段九中文输入验收", "durable Chinese history")
        terminal.send("/continue\r")
        terminal.drain(f"会话 {new_id}  ·  completed", 45, "new session completion")
        if state(binary, db, new_id).get("workflow_version") != v2:
            raise RuntimeError("new session version changed while resuming")
        old_events = events(binary, db, new_id)
        if "阶段九中文输入验收" not in json.dumps(old_events, ensure_ascii=False):
            raise RuntimeError("Chinese user message was not committed to durable history")
    finally:
        terminal.close()

    if state(binary, db, old["session_id"]).get("workflow_version") != v1:
        raise RuntimeError("old session no longer uses its original workflow snapshot")
    print("local PTY: keyboard navigation, session search/history, Chinese input, workflow edit/validation/publication and version isolation passed")
    return db, work, v1, v2


def remote_acceptance(binary, root, model_url):
    db = root / "stage9-remote.db"
    work = root / "stage9-remote-work"
    second_work = root / "stage9-remote-list-target"
    client_work = root / "stage9-remote-client-work"
    work.mkdir()
    second_work.mkdir()
    client_work.mkdir()
    initial_file = root / "stage9-remote-initial.json"
    v1 = publish(binary, db, initial_file, workflow(model_url, "Remote original prompt."))
    old = cli(binary, db, "session", "create", "--workdir", work)
    target = cli(binary, db, "session", "create", "--workdir", second_work)

    api_port, proxy_port = phase5.free_port(), phase5.free_port()
    server = phase5.start_http_server(str(binary), str(db), api_port)
    Proxy = type("Phase9Proxy", (phase5.DropProxyHandler,), {})
    Proxy.target_port = api_port
    Proxy.drop_next_transient = True
    Proxy.stream_after_values = []
    Proxy.stream_path_values = []
    Proxy.dropped = threading.Event()
    proxy = http.server.ThreadingHTTPServer(("127.0.0.1", proxy_port), Proxy)
    proxy.daemon_threads = True
    proxy_thread = threading.Thread(target=proxy.serve_forever, daemon=True)
    proxy_thread.start()

    draft_path = root / "stage9-remote-draft.json"
    write_workflow(draft_path, workflow(model_url, "Remote edited prompt."))
    terminal = phase5.Terminal(
        [str(binary), "--db", str(root / "client-must-not-be-used.db"), "tui", "--server", f"http://127.0.0.1:{proxy_port}", "--workdir", str(client_work), "--session", old["session_id"]],
        clean_env(),
        str(root),
    )
    try:
        terminal.drain(f"会话 {old['session_id']}  ·  ready", 18, "remote session start")
        terminal.send("/sessions\r")
        terminal.drain("本页", 10, "remote session list path scope")
        terminal.send("/find stage9-remote-list-target\r")
        terminal.drain("已定位会话", 12, "remote session search")
        terminal.send("\r")
        terminal.drain(f"会话 {target['session_id']}  ·  ready", 15, "remote keyboard session selection")
        terminal.send("/switch " + old["session_id"] + "\r")
        terminal.drain(f"会话 {old['session_id']}  ·  ready", 15, "remote pinned session restore")

        terminal.send("/workflow load " + json.dumps(str(draft_path), ensure_ascii=False) + "\r")
        terminal.drain("已从客户端文件载入草稿", 10, "remote client workflow load")
        terminal.send('/workflow set nodes.agent.prompt "远程中文工作流提示"\r')
        terminal.send("/workflow validate\r")
        terminal.drain("工作流校验通过", 12, "remote workflow validation")
        terminal.send("/workflow publish\r")
        terminal.drain("发布成功", 15, "remote workflow publication")
        v2 = cli(binary, db, "workflow", "active").get("workflow_version")
        if not v2 or v2 == v1:
            raise RuntimeError(f"remote publication did not change active version: {v1} -> {v2}")
        if state(binary, db, old["session_id"]).get("workflow_version") != v1:
            raise RuntimeError("remote workflow publication changed the existing session binding")

        previous_id = latest_session(db)[0]
        new_command_start = len(terminal.output)
        terminal.send("/new")
        terminal.drain("> /new", 8, "remote new-session command entered", since=new_command_start)
        terminal.send("\r")
        new_id, _, new_version = wait_new_session(db, previous_id, timeout=18, terminal=terminal)
        terminal.drain(f"会话 {new_id}  ·  ready", 18, "remote session creation")
        if new_version != v2:
            raise RuntimeError(f"remote new session bound {new_version}, expected {v2}")

        request_start = phase5.ModelHandler.request_count
        stream_path = f"/api/v1/sessions/{new_id}/events/stream"
        deadline = time.monotonic() + 8
        while not any(path.startswith(stream_path) for path in Proxy.stream_path_values) and time.monotonic() < deadline:
            time.sleep(0.05)
        if not any(path.startswith(stream_path) for path in Proxy.stream_path_values):
            raise RuntimeError(f"remote session did not establish its initial event stream: {Proxy.stream_path_values}")
        terminal.send("远程断线恢复中文任务\r")
        terminal.drain("PLAN_LIVE_FRAGMENT_A", 25, "remote streamed model output")
        terminal.drain("事件流断开", 12, "remote transient stream disconnect")
        if not Proxy.dropped.wait(8):
            raise RuntimeError("remote editor proxy did not drop the stream")
        terminal.drain("paused", 50, "remote durable pause after reconnect")
        session_streams = [path for path in Proxy.stream_path_values if path.startswith(stream_path)]
        if len(session_streams) < 2:
            raise RuntimeError(f"remote SSE did not reconnect automatically: {Proxy.stream_path_values}")
        refresh_history(terminal, "远程断线恢复中文任务", "remote durable history")
        terminal.send("/continue\r")
        terminal.drain(f"会话 {new_id}  ·  completed", 50, "remote resume after reconnect")
        expected_calls = 4
        actual_calls = phase5.ModelHandler.request_count - request_start
        if actual_calls != expected_calls:
            raise RuntimeError(f"remote stream recovery changed model call count: {actual_calls}, expected {expected_calls}")
        if "远程断线恢复中文任务" not in json.dumps(events(binary, db, new_id), ensure_ascii=False):
            raise RuntimeError("remote user message is missing from committed history")
        if (root / "client-must-not-be-used.db").exists():
            raise RuntimeError("remote TUI created or used a local database")
    finally:
        terminal.close()
        proxy.shutdown()
        proxy.server_close()
        proxy_thread.join(timeout=3)
        server.terminate()
        try:
            server.wait(timeout=5)
        except Exception:
            server.kill()
            server.wait()

    print("remote PTY: server paths, session/history operations, remote workflow publication, disconnect cursor recovery and pinned versions passed")


def editor_close_acceptance(binary, root, model_url):
    if sys.platform != "linux":
        print("editor PTY: skipped on this platform; packaged web editor is supported on Linux only")
        return
    db = root / "stage9-editor.db"
    work = root / "stage9-editor-work"
    work.mkdir()
    initial_file = root / "stage9-editor-initial.json"
    v1 = publish(binary, db, initial_file, workflow(model_url, "Editor original prompt."))
    old = cli(binary, db, "session", "create", "--workdir", work)

    opener_dir = root / "fake-browser"
    opener_dir.mkdir()
    opener = opener_dir / "xdg-open"
    opener.write_text('#!/bin/sh\nprintf "%s" "$1" > "$JIG_PHASE9_EDITOR_URL_FILE"\n', encoding="utf-8")
    opener.chmod(0o755)
    url_file = root / "editor-url.txt"
    env = clean_env()
    env.update(JIG_MODEL="jig-phase9-e2e", JIG_MODEL_BASE_URL=model_url)
    env["PATH"] = str(opener_dir) + os.pathsep + env.get("PATH", os.defpath)
    env["JIG_PHASE9_EDITOR_URL_FILE"] = str(url_file)

    draft_path = root / "stage9-editor-draft.json"
    write_workflow(draft_path, workflow(model_url, "Unsaved TUI prompt."))
    terminal = phase5.Terminal(
        [str(binary), "--db", str(db), "tui", "--workdir", str(work), "--session", old["session_id"]],
        env,
        str(Path(binary).parent),
    )
    lease_url = None
    lease_id = None
    try:
        terminal.drain(f"会话 {old['session_id']}  ·  ready", 15, "editor TUI start")
        terminal.send("/workflow load " + json.dumps(str(draft_path), ensure_ascii=False) + "\r")
        terminal.drain("已从客户端文件载入草稿", 10, "editor scenario draft load")
        terminal.send('/workflow set nodes.agent.prompt "保留的未保存草稿"\r')
        terminal.send("/workflow editor\r")
        terminal.drain("网页编辑器已打开", 20, "TUI editor startup")
        deadline = __import__("time").monotonic() + 5
        while __import__("time").monotonic() < deadline and not url_file.exists():
            __import__("time").sleep(0.05)
        if not url_file.exists():
            raise RuntimeError("the browser opener did not receive the editor URL")
        lease_url = url_file.read_text(encoding="utf-8")
        if not re.fullmatch(r"http://127\.0\.0\.1:\d+", lease_url):
            raise RuntimeError(f"editor URL was not loopback: {lease_url!r}")

        def post(url, body, origin):
            request = urllib.request.Request(url, data=body, method="POST", headers={"Content-Type": "application/json", "Origin": origin})
            with urllib.request.urlopen(request, timeout=10) as response:
                return response.status, response.read()

        status, lease_body = post(lease_url + "/api/v1/editor/leases", b"{}", lease_url)
        if status != 201:
            raise RuntimeError(f"editor lease create status {status}")
        lease_id = json.loads(lease_body)["lease_id"]
        external = workflow(model_url, "Published in editor before page close.")
        status, publication_body = post(lease_url + "/api/v1/workflows/publish", json.dumps(external).encode(), lease_url)
        if status != 200:
            raise RuntimeError(f"editor workflow publish status {status}: {publication_body!r}")
        external_version = json.loads(publication_body).get("workflow_version")
        if not external_version or external_version == v1:
            raise RuntimeError("external editor did not publish a distinct version")

        since = len(terminal.output)
        status, _ = post(lease_url + f"/api/v1/editor/leases/{lease_id}/release", b"", lease_url)
        lease_id = None
        if status != 204:
            raise RuntimeError(f"editor lease release status {status}")
        terminal.drain("活跃版本已刷新", 12, "editor closure refresh", since=since)
        if "有未保存修改" not in terminal.screen.text():
            raise RuntimeError("editor closure discarded the unsaved TUI draft")
        assert_active_version(binary, db, external_version)
        if state(binary, db, old["session_id"]).get("workflow_version") != v1:
            raise RuntimeError("editor close changed an existing session snapshot")
        terminal.send("\x03")
        terminal.drain("工作流草稿有未保存修改", 8, "unsaved draft exit warning")
        terminal.send("\x03")
    finally:
        if lease_id:
            try:
                request = urllib.request.Request(lease_url + f"/api/v1/editor/leases/{lease_id}/release", data=b"", method="POST", headers={"Content-Type": "text/plain", "Origin": lease_url})
                urllib.request.urlopen(request, timeout=3).close()
            except Exception:
                pass
        terminal.close()

    print("Linux PTY: TUI-started editor lease release, active-version refresh, pinned-session isolation and unsaved draft retention passed")


def main(binary):
    binary = Path(binary).resolve()
    if not binary.is_file():
        raise FileNotFoundError(f"Jig binary does not exist: {binary}")
    phase5.ModelHandler.request_count = 0
    phase5.ModelHandler.fail_next_model = False
    model_port = phase5.free_port()
    model = http.server.ThreadingHTTPServer(("127.0.0.1", model_port), phase5.ModelHandler)
    model.daemon_threads = True
    thread = threading.Thread(target=model.serve_forever, daemon=True)
    thread.start()
    try:
        with tempfile.TemporaryDirectory(prefix="jig-stage9-pty-") as temporary:
            root = Path(temporary)
            model_url = f"http://127.0.0.1:{model_port}/v1"
            first_start_acceptance(binary, root, model_url)
            local_acceptance(binary, root, model_url)
            remote_acceptance(binary, root, model_url)
            editor_close_acceptance(binary, root, model_url)
    finally:
        model.shutdown()
        model.server_close()
        thread.join(timeout=3)
    print("Stage 9 TUI terminal acceptance passed")


if __name__ == "__main__":
    import argparse

    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", required=True, help="candidate Jig binary extracted from the native package")
    try:
        main(parser.parse_args().binary)
    except Exception as exc:
        print(f"Stage 9 terminal acceptance failed: {exc}", file=sys.stderr)
        raise
