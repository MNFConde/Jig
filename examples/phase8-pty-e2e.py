#!/usr/bin/env python3
"""Exercise stage 8 onboarding with an installed package on native PTY/ConPTY."""
import argparse
from contextlib import closing
import importlib.util
import os
from pathlib import Path
import shutil
import sqlite3
import tempfile
import threading
import http.server

spec = importlib.util.spec_from_file_location("phase5", Path(__file__).with_name("phase5-pty-e2e.py"))
phase5 = importlib.util.module_from_spec(spec)
spec.loader.exec_module(phase5)


def clean_env():
    return {key: value for key, value in os.environ.items() if not key.upper().startswith("JIG_")}


def start(binary, env, work, *args):
    return phase5.Terminal([str(binary), "tui", *args], env, str(work))


def finish(terminal):
    terminal.close()


def main(binary):
    with tempfile.TemporaryDirectory(prefix="jig-stage8-") as temp:
        # Windows may provide an 8.3 temporary path while the process reports
        # the same working directory using its long spelling.
        root = Path(os.path.realpath(temp))
        install = root / "install"
        work = root / "empty-work"
        install.mkdir()
        work.mkdir()
        executable = install / Path(binary).name
        shutil.copy2(binary, executable)
        env = clean_env()
        env["XDG_DATA_HOME"] = str(root / "empty-data")
        env.update(JIG_MODEL="example", JIG_MODEL_BASE_URL="http://127.0.0.1:1/v1", JIG_API_KEY_ENV="JIG_PHASE8_ABSENT")
        terminal = start(executable, env, work)
        try:
            terminal.drain("模型配置", 15, "missing credential setup")
            terminal.drain("credential", 5, "missing credential diagnostic")
            terminal.send("d")
            terminal.drain("模拟演示 · 固定 Mock API", 15, "explicit offline selection")
            terminal.drain(str(work), 5, "working directory")
            terminal.drain("会话已打开", 15, "offline session ready")
            terminal.send("/task inspect the empty project\r")
            terminal.drain("推进完成：paused", 30, "offline first step pause")
            terminal.send("/continue\r\r")
            terminal.drain("completed", 30, "offline task completion")
        finally:
            finish(terminal)
        db = install / "state.db"
        if not db.is_file():
            raise RuntimeError("default database was not created beside executable")
        print("PASS missing credential, explicit offline onboarding, default database, direct task")
        print("PASS:offline")

        model_port = phase5.free_port()
        server = http.server.ThreadingHTTPServer(("127.0.0.1", model_port), phase5.ModelHandler)
        server.daemon_threads = True
        threading.Thread(target=server.serve_forever, daemon=True).start()
        env = clean_env()
        env.update(JIG_MODEL="test-model", JIG_MODEL_BASE_URL=f"http://127.0.0.1:{model_port}/v1", JIG_API_KEY_ENV="JIG_PHASE8_KEY", JIG_PHASE8_KEY="stage8-private-key")
        model_db = root / "model.db"
        terminal = phase5.Terminal([str(executable), "--db", str(model_db), "tui"], env, str(work))
        try:
            terminal.drain("OpenAI 兼容模型 · test-model", 15, "environment model reuse")
            terminal.assert_absent("选择：r 配置", "unexpected configuration prompt")
            terminal.send("inspect using the model\r")
            terminal.drain("paused", 45, "model task pause")
        finally:
            transcript = terminal.text()
            finish(terminal)
        with closing(sqlite3.connect(model_db)) as conn:
            sid, status, version = conn.execute("select session_id,status,workflow_version from sessions").fetchone()
        if status != "paused":
            raise RuntimeError(f"expected durable pause, got {status}")
        terminal = phase5.Terminal([str(executable), "--db", str(model_db), "tui", "--session", sid], env, str(work))
        try:
            terminal.drain(f"会话 {sid}  ·  paused", 15, "reopened paused session")
            terminal.send("\r")
            terminal.drain(f"会话 {sid}  ·  completed", 45, "reopened session completion")
        finally:
            transcript += terminal.text()
            finish(terminal)
            server.shutdown()
            server.server_close()
        with closing(sqlite3.connect(model_db)) as conn:
            status, resumed_version = conn.execute("select status,workflow_version from sessions where session_id=?", (sid,)).fetchone()
        if status != "completed" or version != resumed_version:
            raise RuntimeError(f"resumed session status={status}, version={resumed_version}, original={version}")
        secret = b"stage8-private-key"
        database_artifacts = [model_db, *model_db.parent.glob(model_db.name + "-*")]
        leaked_artifact = next(
            (artifact for artifact in database_artifacts if artifact.is_file() and secret in artifact.read_bytes()),
            None,
        )
        if secret.decode() in transcript or leaked_artifact is not None:
            location = f"database artifact {leaked_artifact.name}" if leaked_artifact is not None else "terminal"
            raise RuntimeError(f"credential leaked into {location}")
        print("PASS environment model, direct task, pause, process restart, resume, credential protection")
        print("PASS:restart")


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--binary", required=True)
    args = parser.parse_args()
    main(Path(args.binary).resolve())
