#!/usr/bin/env python3
"""Unpack and exercise a Jig release archive without a source tree."""

import argparse
import concurrent.futures
import json
import os
from pathlib import Path
import platform
import re
import shutil
import signal
import socket
import sqlite3
from contextlib import closing
import subprocess
import sys
import tarfile
import tempfile
import time
import urllib.request
import zipfile


TIMEOUT = 45


def run(binary, args=(), *, db=None, env=None, expected=0, cwd=None):
    command = [str(binary)]
    if db is not None:
        command += ["--db", str(db)]
    command += list(map(str, args))
    result = subprocess.run(command, cwd=cwd or Path(binary).parent, env=env, text=True, encoding="utf-8", capture_output=True, timeout=TIMEOUT)
    if result.returncode != expected:
        raise RuntimeError(f"{command!r} exited {result.returncode}, expected {expected}\nstdout={result.stdout}\nstderr={result.stderr}")
    if not result.stdout.strip():
        raise RuntimeError(f"{command!r} produced no JSON response")
    try:
        return json.loads(result.stdout)
    except json.JSONDecodeError as exc:
        raise RuntimeError(f"{command!r} did not produce JSON: {result.stdout!r}") from exc


def extract(archive, destination):
    if zipfile.is_zipfile(archive):
        with zipfile.ZipFile(archive) as bundle:
            for item in bundle.infolist():
                path = Path(item.filename)
                if path.is_absolute() or ".." in path.parts:
                    raise RuntimeError(f"unsafe archive path: {item.filename}")
            bundle.extractall(destination)
    elif tarfile.is_tarfile(archive):
        with tarfile.open(archive, "r:*") as bundle:
            for item in bundle.getmembers():
                path = Path(item.name)
                if path.is_absolute() or ".." in path.parts or item.issym() or item.islnk():
                    raise RuntimeError(f"unsafe archive entry: {item.name}")
            bundle.extractall(destination)
    else:
        raise RuntimeError(f"unsupported archive: {archive}")


def binary_at(directory, windows):
    path = directory / ("jig.exe" if windows else "jig")
    if not path.is_file():
        raise RuntimeError(f"archive does not contain {path.name}")
    if not windows:
        path.chmod(path.stat().st_mode | 0o111)
    return path


def workflow(path, command):
    content = {
        "schema_version": 1, "start": "plan", "steps": ["Portable package acceptance", "Upgrade and resume"],
        "nodes": [
            {"id": "plan", "kind": "plan", "prompt": "Plan the requested change."},
            {"id": "split", "kind": "split", "prompt": "Split the plan into steps."},
            {"id": "explore", "kind": "agent", "prompt": "Inspect the current state."},
            {"id": "execute", "kind": "agent", "prompt": "Implement the current step."},
            {"id": "test", "kind": "command", "prompt": "Check the command result.", "argv": [sys.executable, "-c", command], "on_failure": "stop", "timeout_ms": 10000},
            {"id": "review", "kind": "agent", "prompt": "Review the result."},
            {"id": "record", "kind": "agent", "prompt": "Record the result."},
            {"id": "progress", "kind": "agent", "prompt": "Update progress."},
            {"id": "step_end", "kind": "step_end"}, {"id": "finish", "kind": "finish"},
        ],
        "edges": [
            {"from": "plan", "to": "split", "when": "next"}, {"from": "split", "to": "explore", "when": "next"},
            {"from": "explore", "to": "execute", "when": "next"}, {"from": "execute", "to": "test", "when": "next"},
            {"from": "test", "to": "review", "when": "next"}, {"from": "review", "to": "record", "when": "next"},
            {"from": "record", "to": "progress", "when": "next"}, {"from": "progress", "to": "step_end", "when": "next"},
            {"from": "step_end", "to": "explore", "when": "more_steps"}, {"from": "step_end", "to": "finish", "when": "done"},
        ],
    }
    path.write_text(json.dumps(content), encoding="utf-8")


def assert_status(value, status, revision=None):
    if value.get("status") != status or (revision is not None and value.get("revision") != revision):
        raise RuntimeError(f"expected {status} revision={revision}, got {value}")


def version_of(binary, cwd):
    result = subprocess.run([str(binary), "--version"], cwd=cwd, text=True, encoding="utf-8", capture_output=True, timeout=TIMEOUT)
    if result.returncode != 0 or not result.stdout.strip():
        raise RuntimeError(f"--version failed: {result.returncode}: {result.stderr}")
    return result.stdout.strip()


def linux_editor_acceptance(binary, install, root, db):
    assets = install / "web" / "dist"
    missing = install / "web" / "dist.missing"
    assets.rename(missing)
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        port = listener.getsockname()[1]
    try:
        failure = subprocess.run([str(binary), "--db", str(db), "editor", "--listen", f"127.0.0.1:{port}", "--no-browser"], cwd=install, text=True, encoding="utf-8", capture_output=True, timeout=TIMEOUT)
    finally:
        missing.rename(assets)
    if failure.returncode == 0 or "editor assets not found" not in failure.stdout + failure.stderr:
        raise RuntimeError(f"missing editor assets did not produce the expected error: {failure.stdout} {failure.stderr}")
    with socket.socket() as probe:
        if probe.connect_ex(("127.0.0.1", port)) == 0:
            raise RuntimeError("editor listened despite missing assets")

    log_path = root / "editor.stderr"
    process = None
    try:
        with log_path.open("w", encoding="utf-8") as log:
            process = subprocess.Popen([str(binary), "--db", str(db), "editor", "--no-browser"], cwd=install, stdout=subprocess.DEVNULL, stderr=log)
            deadline = time.monotonic() + TIMEOUT
            url = None
            while time.monotonic() < deadline:
                if process.poll() is not None:
                    break
                log.flush()
                content = log_path.read_text(encoding="utf-8", errors="replace")
                match = re.search(r"Jig editor: (http://127\.0\.0\.1:\d+)", content)
                if match:
                    url = match.group(1)
                    break
                time.sleep(.05)
            if not url:
                raise RuntimeError(f"editor did not start: {log_path.read_text(encoding='utf-8', errors='replace')}")
            with urllib.request.urlopen(url + "/", timeout=TIMEOUT) as response:
                html = response.read().decode("utf-8")
            match = re.search(r"(?:src|href)=\"(/assets/[^\"]+\.(?:js|css))\"", html)
            if not match:
                raise RuntimeError("editor HTML does not reference a built JS or CSS asset")
            with urllib.request.urlopen(url + match.group(1), timeout=TIMEOUT) as response:
                asset = response.read()
            if response.status != 200 or not asset:
                raise RuntimeError("editor static asset request returned an empty response")
    finally:
        if process is not None and process.poll() is None:
            process.send_signal(signal.SIGINT)
            try:
                process.wait(timeout=TIMEOUT)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait(timeout=TIMEOUT)
    print("PASS Linux editor missing-resource recovery, loopback startup and built asset serving")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--archive", required=True, type=Path)
    parser.add_argument("--platform", choices=("linux", "windows", "macos"), required=True)
    parser.add_argument("--arch", choices=("amd64", "arm64"), required=True)
    parser.add_argument("--previous-binary", type=Path, help="native executable from the previously supported build")
    args = parser.parse_args()
    host_os = {"Linux": "linux", "Windows": "windows", "Darwin": "macos"}.get(platform.system())
    host_arch = {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}.get(platform.machine().lower())
    if (host_os, host_arch) != (args.platform, args.arch):
        parser.error(f"native evidence requires exact runner match; current runner is {host_os}/{host_arch}")

    with tempfile.TemporaryDirectory(prefix="jig-package-accept-") as temporary:
        root = Path(temporary)
        install = root / "install"
        install.mkdir()
        extract(args.archive.resolve(), install)
        binary = binary_at(install, args.platform == "windows")
        if args.platform == "linux" and not (install / "web" / "dist" / "index.html").is_file():
            raise RuntimeError("Linux package is missing web/dist/index.html")
        print("PASS archive extraction and package contents")

        # A clean install, publish, and a paused session that survives replacing the installation.
        db = root / "outside" / "state.db"
        work = root / "work"
        work.mkdir()
        config = root / "workflow.json"
        log = work / "runs.log"
        workflow(config, f"from pathlib import Path; p=Path('runs.log'); p.write_text(p.read_text()+'run\\n' if p.exists() else 'run\\n')")
        version = version_of(binary, install)
        print(f"PASS executable version: {version}")
        if args.platform == "linux":
            linux_editor_acceptance(binary, install, root, db)
        published = run(binary, ["workflow", "publish", config], db=db)
        if not published.get("workflow_version"):
            raise RuntimeError(f"publish returned no version: {published}")
        session = run(binary, ["session", "create", "--workdir", work], db=db)
        sid = session["session_id"]
        run(binary, ["session", "add", "--session", sid, "--revision", 0, "--text", "Run portable acceptance"], db=db)
        # Same revision requests race: exactly one advances, the other must be a conflict.
        def resume():
            return subprocess.run([str(binary), "--db", str(db), "session", "step", "--session", sid, "--revision", "1"], cwd=install, text=True, encoding="utf-8", capture_output=True, timeout=TIMEOUT)
        with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
            outcomes = list(pool.map(lambda _: resume(), range(2)))
        success = [item for item in outcomes if item.returncode == 0]
        conflict = [item for item in outcomes if item.returncode == 3]
        if len(success) != 1 or len(conflict) != 1:
            raise RuntimeError(f"same revision race returned {[item.returncode for item in outcomes]}")
        if json.loads(conflict[0].stdout).get("error", {}).get("code") != "conflict":
            raise RuntimeError(f"losing concurrent request was not a revision conflict: {conflict[0].stdout}")
        final = json.loads(success[0].stdout)
        assert_status(final, "paused", 2)
        if log.read_text() != "run\n":
            raise RuntimeError("concurrent same-revision execution duplicated command side effect")
        stale = run(binary, ["session", "step", "--session", sid, "--revision", 1], db=db, expected=3)
        if stale.get("error", {}).get("code") != "conflict":
            raise RuntimeError(f"stale revision returned no conflict: {stale}")
        print("PASS publish, cross-process session, stale revision conflict and same-revision concurrency")

        # Interrupt a launched external command before its result is journaled,
        # then explicitly authorize exactly one retry from a fresh CLI process.
        failure_json = root / "retry-workflow.json"
        workflow(failure_json, "import time; from pathlib import Path; p=Path('runs.log'); p.write_text(p.read_text()+'attempt\\n' if p.exists() else 'attempt\\n'); marker=Path('allow-success'); Path('started').touch(); exec('while not marker.exists(): time.sleep(.02)') if not marker.exists() else None; Path('finished').touch()")
        run(binary, ["workflow", "publish", failure_json], db=db)
        retry_session = run(binary, ["session", "create", "--workdir", work], db=db)
        run(binary, ["session", "add", "--session", retry_session["session_id"], "--revision", 0, "--text", "Exercise explicit retry"], db=db)
        interrupted = None
        try:
            interrupted = subprocess.Popen([str(binary), "--db", str(db), "session", "step", "--session", retry_session["session_id"], "--revision", "1"], cwd=install, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            started = work / "started"
            deadline = time.monotonic() + TIMEOUT
            while not started.exists() and time.monotonic() < deadline:
                if interrupted.poll() is not None:
                    raise RuntimeError("command exited before creating its started marker")
                time.sleep(.02)
            if not started.exists():
                raise RuntimeError("timed out waiting for command to start")
            interrupted.kill()
            interrupted.wait(timeout=TIMEOUT)
        finally:
            if interrupted is not None and interrupted.poll() is None:
                interrupted.kill()
                interrupted.wait(timeout=TIMEOUT)
            # Lets a child command exit even if a platform leaves it briefly
            # alive after its CLI parent is interrupted.
            (work / "allow-success").touch()
        deadline = time.monotonic() + 2
        while not (work / "finished").exists() and time.monotonic() < deadline:
            time.sleep(.02)
        failure = run(binary, ["session", "failure", "--session", retry_session["session_id"]], db=db)
        actions = failure.get("failure", {}).get("actions", [])
        if not actions:
            raise RuntimeError(f"failure query did not include recoverable action: {failure}")
        key = actions[0]["key"]
        pending = run(binary, ["session", "resume", "--session", retry_session["session_id"], "--revision", 1], db=db, expected=4)
        assert_status(pending, "pending_confirmation", 2)
        retried = run(binary, ["session", "retry", "--session", retry_session["session_id"], "--revision", 2, "--action", key], db=db)
        assert_status(retried, "ready", 3)
        recovered = run(binary, ["session", "resume", "--session", retry_session["session_id"], "--revision", 3], db=db)
        if recovered.get("status") not in ("paused", "completed"):
            raise RuntimeError(f"explicit retry did not resume: {recovered}")
        if (work / "runs.log").read_text().splitlines().count("attempt") != 2:
            raise RuntimeError("explicit retry did not produce exactly two actual command attempts")
        print("PASS unknown command result and explicit retry recovery")

        # Change the active workflow, then replace the installation and ensure the
        # paused session still resumes its originally pinned version and actions.
        other_config = root / "other-workflow.json"
        other = json.loads(config.read_text(encoding="utf-8"))
        other["steps"][0] = "Different active workflow"
        other_config.write_text(json.dumps(other), encoding="utf-8")
        other_version = run(binary, ["workflow", "publish", other_config], db=db)["workflow_version"]
        if other_version == published["workflow_version"]:
            raise RuntimeError("workflow republish did not change the active version")
        shutil.rmtree(install)
        install.mkdir()
        extract(args.archive.resolve(), install)
        binary = binary_at(install, args.platform == "windows")
        resumed = run(binary, ["session", "status", "--session", sid], db=db)
        assert_status(resumed, "paused", 2)
        if resumed.get("workflow_version") != published["workflow_version"]:
            raise RuntimeError("reinstalled package did not retain the paused session's pinned workflow version")
        completed = run(binary, ["session", "resume", "--session", sid, "--revision", 2], db=db)
        assert_status(completed, "completed", 3)
        if completed.get("workflow_version") != published["workflow_version"]:
            raise RuntimeError("resumed session switched to the newly active workflow")
        events = run(binary, ["session", "events", "--session", sid], db=db).get("events", [])
        actions = [event for event in events if event.get("type") == "command"]
        if len(actions) != 2 or any(event.get("workflow_version") != published["workflow_version"] for event in actions):
            raise RuntimeError(f"expected two command events bound to the original workflow: {actions}")
        if log.read_text().splitlines().count("run") != 2:
            raise RuntimeError("expected exactly two real command side effects across install replacement")
        print("PASS replacing installed files preserves external paused-session data")

        # Default DB location and --db isolation use separate controlled homes.
        home = root / "home"
        xdg = root / "xdg"
        home.mkdir()
        xdg.mkdir()
        env = os.environ.copy()
        env.update(HOME=str(home), USERPROFILE=str(home), XDG_DATA_HOME=str(xdg))
        env.pop("APPDATA", None)
        env.pop("JIG_DB", None)
        run(binary, ["workflow", "publish", config], env=env)
        default_db = binary.parent / "state.db"
        if not default_db.is_file():
            raise RuntimeError("default database was not created next to the executable")
        if (xdg / "jig" / "state.db").exists():
            raise RuntimeError("unexpected database under legacy XDG location")
        isolated = root / "override.db"
        run(binary, ["workflow", "publish", config], db=isolated, env=env)
        run(binary, ["session", "create", "--workdir", work], db=isolated, env=env)
        if not isolated.is_file():
            raise RuntimeError("--db override did not create its database")
        if isolated.resolve() == default_db.resolve():
            raise RuntimeError("--db override aliases the default database")

        unset = dict(env)
        unset.pop("XDG_DATA_HOME", None)
        fallback = root / "fallback-home"
        fallback.mkdir()
        unset.update(HOME=str(fallback), USERPROFILE=str(fallback))
        run(binary, ["workflow", "publish", config], env=unset)
        if not default_db.is_file() or (fallback / ".local" / "share" / "jig" / "state.db").exists():
            raise RuntimeError("default database changed with home directory")
        print("PASS executable-relative default and --db override isolation")

        if args.previous_binary:
            previous = args.previous_binary.resolve()
            if not previous.is_file():
                raise RuntimeError(f"previous binary does not exist: {previous}")
            installed_previous = install / ("jig.exe" if args.platform == "windows" else "jig")
            shutil.copyfile(previous, installed_previous)
            if args.platform != "windows":
                installed_previous.chmod(installed_previous.stat().st_mode | 0o111)
            previous_version = version_of(installed_previous, install)
            legacy_db = root / "legacy-state.db"
            legacy_work = root / "legacy-work"
            legacy_work.mkdir()
            legacy_config = root / "legacy-workflow.json"
            legacy_log = legacy_work / "legacy-runs.log"
            workflow(legacy_config, "from pathlib import Path; p=Path('legacy-runs.log'); p.write_text(p.read_text()+'run\\n' if p.exists() else 'run\\n')")
            legacy_publish = run(installed_previous, ["workflow", "publish", legacy_config], db=legacy_db)
            legacy_session = run(installed_previous, ["session", "create", "--workdir", legacy_work], db=legacy_db)
            legacy_id = legacy_session["session_id"]
            run(installed_previous, ["session", "add", "--session", legacy_id, "--revision", 0, "--text", "Preserve session from previous version"], db=legacy_db)
            legacy_paused = run(installed_previous, ["session", "step", "--session", legacy_id, "--revision", 1], db=legacy_db)
            assert_status(legacy_paused, "paused", 2)
            if legacy_paused.get("workflow_version") != legacy_publish.get("workflow_version") or legacy_log.read_text() != "run\n":
                raise RuntimeError("previous executable did not create a correctly bound paused session")

            backup = root / "before-upgrade.db"
            with closing(sqlite3.connect(legacy_db)) as source, closing(sqlite3.connect(backup)) as snapshot:
                source.backup(snapshot)

            shutil.rmtree(install)
            install.mkdir()
            extract(args.archive.resolve(), install)
            binary = binary_at(install, args.platform == "windows")
            candidate_version = version_of(binary, install)
            status = run(binary, ["session", "status", "--session", legacy_id], db=legacy_db)
            assert_status(status, "paused", 2)
            if status.get("workflow_version") != legacy_publish.get("workflow_version"):
                raise RuntimeError("candidate did not preserve the previous version's paused-session binding")
            legacy_resumed = run(binary, ["session", "resume", "--session", legacy_id, "--revision", 2], db=legacy_db)
            assert_status(legacy_resumed, "completed", 3)
            legacy_events = run(binary, ["session", "events", "--session", legacy_id], db=legacy_db).get("events", [])
            legacy_actions = [event for event in legacy_events if event.get("type") == "command"]
            if len(legacy_actions) != 2 or any(event.get("workflow_version") != legacy_publish.get("workflow_version") for event in legacy_actions):
                raise RuntimeError("candidate did not preserve previous session's two command events and workflow version")
            if legacy_log.read_text() != "run\nrun\n":
                raise RuntimeError("previous session upgrade did not preserve exactly two command side effects")
            print(f"PASS previous-version upgrade: baseline={previous_version}; candidate={candidate_version}; pinned workflow preserved; actions=2")

            # Restore only for inspection. The candidate already executed step two.
            shutil.copyfile(previous, binary)
            restored = root / "restored.db"
            shutil.copyfile(backup, restored)
            if version_of(binary, install) != previous_version:
                raise RuntimeError("rollback did not restore the previous executable")
            recovered = run(binary, ["session", "status", "--session", legacy_id], db=restored)
            assert_status(recovered, "paused", 2)
            if recovered.get("workflow_version") != legacy_publish["workflow_version"] or legacy_log.read_text() != "run\nrun\n":
                raise RuntimeError("rollback changed workflow binding or repeated an external effect")
            print("PASS previous executable reads restored checkpoint without replay")
        else:
            print("INFO no --previous-binary supplied; replacement check used the candidate archive on both installs")

    print(f"portable package acceptance passed: {args.platform}/{args.arch}; candidate={version}")
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (RuntimeError, subprocess.SubprocessError, OSError, KeyError, ValueError) as error:
        print(f"package acceptance failed: {error}", file=sys.stderr)
        raise SystemExit(1)
