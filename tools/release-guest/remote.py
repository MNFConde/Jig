#!/usr/bin/env python3
"""Run an installed native TUI against an isolated Linux Jig backend."""

import argparse
import importlib.util
import json
import os
import re
import shutil
import socket
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
spec = importlib.util.spec_from_file_location("phase5_pty", ROOT / "examples" / "phase5-pty-e2e.py")
phase5 = importlib.util.module_from_spec(spec)
spec.loader.exec_module(phase5)


def free_port():
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        return listener.getsockname()[1]


def fetch_json(url):
    with urllib.request.urlopen(url, timeout=10) as response:
        return json.load(response)


def wait_healthy(base, process):
    deadline = time.monotonic() + 180
    while time.monotonic() < deadline:
        if process.poll() is not None:
            raise RuntimeError(f"Linux guest exited with code {process.returncode}")
        try:
            with urllib.request.urlopen(base + "/healthz", timeout=2) as response:
                if response.status == 200:
                    return
        except (OSError, urllib.error.URLError):
            time.sleep(0.5)
    raise RuntimeError("Linux guest did not become healthy within 180 seconds")


def check_session(binary, base, client_cwd, workdir, expected):
    argv = [str(binary), "tui", "--server", base]
    if workdir is not None:
        argv.extend(["--workdir", workdir])
    terminal = phase5.Terminal(argv, os.environ.copy(), str(client_cwd))
    try:
        terminal.drain("ready", 60, "new remote session")
        screen = terminal.screen.text()
        match = re.search(r"会话\s+([0-9a-f]{32})", screen)
        if not match:
            raise RuntimeError(f"new session ID not visible: {screen}")
        session_id = match.group(1)
        terminal.send("/demo\r\r")
        terminal.drain("已选择离线演示", 30, "offline demonstration confirmation")
        terminal.send("/run\r\r")
        terminal.drain("completed", 90, "remote workflow completion")
        batch = fetch_json(f"{base}/api/v1/sessions/{session_id}/events")
        commands = [event for event in batch["events"] if event["type"] == "command"]
        if len(commands) != 1:
            raise RuntimeError(f"expected one durable command event: {commands}")
        result = commands[0]["data"]["result"]
        actual = result["stdout"].strip().splitlines()
        if result["exit_code"] != 0 or actual != ["Linux", expected]:
            raise RuntimeError(f"server reported {actual!r}, expected Linux and {expected!r}: {result}")
        if batch["session"]["status"] != "completed":
            raise RuntimeError(f"unexpected durable session: {batch['session']}")
        print(f"remote session {session_id}: workdir argument {workdir!r} -> Linux {actual[1]}")
    finally:
        terminal.close()


def run(binary, base, client_cwd):
    check_session(binary, base, client_cwd, None, "/jig-ci")
    check_session(binary, base, client_cwd, "remote-sub", "/jig-ci/remote-sub")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--archive", required=True, help="native candidate zip or tar.gz")
    parser.add_argument("--guest", required=True, help="directory containing vmlinuz and initrd.cpio.gz")
    parser.add_argument("--qemu", default="qemu-system-x86_64")
    args = parser.parse_args()
    archive = Path(args.archive).resolve()
    guest = Path(args.guest).resolve()
    with tempfile.TemporaryDirectory(prefix="jig-mixed-os-") as temporary:
        root = Path(temporary)
        install = root / "install"
        install.mkdir()
        shutil.unpack_archive(str(archive), str(install))
        binary = install / ("jig.exe" if os.name == "nt" else "jig")
        if not binary.is_file():
            raise RuntimeError(f"candidate package does not contain {binary.name}")
        port = free_port()
        base = f"http://127.0.0.1:{port}"
        command = [args.qemu, "-machine", "accel=tcg", "-cpu", "max", "-m", "1024", "-smp", "2",
                   "-kernel", str(guest / "vmlinuz"), "-initrd", str(guest / "initrd.cpio.gz"),
                   "-append", "console=ttyS0 panic=-1", "-nographic", "-monitor", "none", "-no-reboot",
                   "-netdev", f"user,id=net0,hostfwd=tcp:127.0.0.1:{port}-:8080",
                   "-device", "virtio-net-pci,netdev=net0"]
        log_path = root / "guest.log"
        with log_path.open("w+b") as log:
            process = subprocess.Popen(command, cwd=root, stdout=log, stderr=subprocess.STDOUT)
            try:
                wait_healthy(base, process)
                run(binary, base, root)
            except Exception:
                log.flush()
                log.seek(0)
                print("Linux guest log:\n" + log.read().decode("utf-8", errors="replace")[-16000:], file=sys.stderr)
                raise
            finally:
                process.terminate()
                try:
                    process.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait()
    print("native TUI connected to a real Linux guest and verified both server workdirs")


if __name__ == "__main__":
    main()
