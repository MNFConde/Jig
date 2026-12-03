#!/usr/bin/env python3
"""Real PTY acceptance for Jig's TUI using a delayed local OpenAI-compatible SSE service."""
import fcntl
import codecs
import http.client
import http.server
import json
import os
import pty
import re
import select
import shutil
import signal
import socket
import struct
import subprocess
import sys
import tempfile
import termios
import threading
import time
import unicodedata
import urllib.parse
import urllib.request

ROOT = os.path.abspath(os.path.join(os.path.dirname(__file__), ".."))
CHUNK_DELAY = 0.45


def free_port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


def content_text(message):
    content = message.get("content", "")
    if isinstance(content, list):
        return "\n".join(str(item.get("text", "")) for item in content if isinstance(item, dict))
    return str(content)


class ModelHandler(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    request_count = 0

    def log_message(self, *_args):
        pass

    def do_POST(self):
        size = int(self.headers.get("Content-Length", "0"))
        payload = json.loads(self.rfile.read(size))
        prompt = "\n".join(content_text(message) for message in payload.get("messages", []))
        type(self).request_count += 1
        if "Node: split" in prompt:
            chunks = ['{"steps":[{"id":"inspect","title":"Inspect input"}', ',{"id":"verify","title":"Verify output"}]}']
        elif "Node: plan" in prompt:
            chunks = ["PLAN_LIVE_FRAGMENT_A", "PLAN_LIVE_FRAGMENT_B"]
        elif "Step ID: verify" in prompt:
            chunks = ["VERIFY_LIVE_FRAGMENT_A", "VERIFY_LIVE_FRAGMENT_B"]
        else:
            chunks = ["INSPECT_LIVE_FRAGMENT_A", "INSPECT_LIVE_FRAGMENT_B"]

        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Cache-Control", "no-cache")
        self.send_header("Connection", "keep-alive")
        self.end_headers()
        try:
            for index, text in enumerate(chunks):
                self.write_chunk(text, None)
                if index + 1 < len(chunks):
                    time.sleep(CHUNK_DELAY)
            self.write_chunk("", "stop")
            self.wfile.write(b"data: [DONE]\n\n")
            self.wfile.flush()
        except (BrokenPipeError, ConnectionResetError):
            pass

    def write_chunk(self, text, finish):
        delta = {"content": text}
        chunk = {
            "id": "phase5-e2e",
            "object": "chat.completion.chunk",
            "created": int(time.time()),
            "model": "jig-phase5-e2e",
            "choices": [{"index": 0, "delta": delta, "finish_reason": finish}],
        }
        self.wfile.write(("data: " + json.dumps(chunk, ensure_ascii=False) + "\n\n").encode())
        self.wfile.flush()


class DropProxyHandler(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    target_port = 0
    drop_lock = threading.Lock()
    drop_next_transient = True
    stream_after_values = []
    dropped = threading.Event()

    def log_message(self, *_args):
        pass

    def do_GET(self):
        parsed = urllib.parse.urlsplit(self.path)
        is_stream = parsed.path.endswith("/events/stream")
        if is_stream:
            with self.drop_lock:
                self.stream_after_values.append(urllib.parse.parse_qs(parsed.query).get("after", ["0"])[0])
        conn = http.client.HTTPConnection("127.0.0.1", self.target_port, timeout=180)
        headers = {"Host": f"127.0.0.1:{self.target_port}", "Connection": "keep-alive"}
        try:
            conn.request("GET", self.path, headers=headers)
            upstream = conn.getresponse()
            content_type = upstream.getheader("Content-Type", "application/json")
            self.send_response(upstream.status)
            self.send_header("Content-Type", content_type)
            self.send_header("Connection", "close")
            if not is_stream:
                body = upstream.read()
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)
                return
            self.end_headers()
            saw_transient = False
            while True:
                line = upstream.readline()
                if not line:
                    break
                self.wfile.write(line)
                self.wfile.flush()
                if line.startswith(b"event: transient"):
                    saw_transient = True
                if saw_transient and line.strip() == b"":
                    with self.drop_lock:
                        should_drop = type(self).drop_next_transient
                        if should_drop:
                            type(self).drop_next_transient = False
                            type(self).dropped.set()
                    if should_drop:
                        break
                    saw_transient = False
        except (BrokenPipeError, ConnectionResetError, OSError):
            pass
        finally:
            conn.close()
            self.close_connection = True

    def do_POST(self):
        size = int(self.headers.get("Content-Length", "0"))
        body = self.rfile.read(size)
        conn = http.client.HTTPConnection("127.0.0.1", self.target_port, timeout=180)
        try:
            conn.request("POST", self.path, body=body, headers={
                "Host": f"127.0.0.1:{self.target_port}",
                "Content-Type": self.headers.get("Content-Type", "application/json"),
                "Connection": "close",
            })
            upstream = conn.getresponse()
            response_body = upstream.read()
            self.send_response(upstream.status)
            self.send_header("Content-Type", upstream.getheader("Content-Type", "application/json"))
            self.send_header("Content-Length", str(len(response_body)))
            self.send_header("Connection", "close")
            self.end_headers()
            self.wfile.write(response_body)
        except (BrokenPipeError, ConnectionResetError, OSError):
            pass
        finally:
            conn.close()
            self.close_connection = True


class VTScreen:
    """Track the current terminal contents after ANSI cursor updates."""

    def __init__(self, rows, columns):
        self.rows, self.columns = rows, columns
        self.decoder = codecs.getincrementaldecoder("utf-8")("replace")
        self.pending_text = ""
        self.clear()

    def clear(self):
        self.cells = [[" "] * self.columns for _ in range(self.rows)]
        self.row = self.column = 0

    def text(self):
        return "\n".join("".join(line).rstrip() for line in self.cells)

    def _write(self, char):
        if unicodedata.combining(char):
            if self.column > 0:
                self.cells[self.row][self.column - 1] += char
            return
        width = 2 if unicodedata.east_asian_width(char) in ("F", "W") else 1
        if self.column + width > self.columns:
            self.column, self.row = 0, min(self.rows - 1, self.row + 1)
        self.cells[self.row][self.column] = char
        if width == 2 and self.column + 1 < self.columns:
            self.cells[self.row][self.column + 1] = ""
        self.column = min(self.columns - 1, self.column + width)

    def feed(self, data):
        text = self.pending_text + self.decoder.decode(data, final=False)
        self.pending_text = ""
        index = 0
        while index < len(text):
            char = text[index]
            if char == "\x1b":
                if index + 1 >= len(text):
                    self.pending_text = text[index:]
                    break
                if text[index + 1] == "[":
                    end = index + 2
                    while end < len(text) and not ("@" <= text[end] <= "~"):
                        end += 1
                    if end >= len(text):
                        self.pending_text = text[index:]
                        break
                    self._csi(text[index + 2:end], text[end])
                    index = end + 1
                    continue
                if text[index + 1] == "]":
                    end = index + 2
                    while end < len(text) and text[end] not in ("\x07", "\x1b"):
                        end += 1
                    if end < len(text) and text[end] == "\x1b" and end + 1 < len(text) and text[end + 1] == "\\":
                        end += 1
                    elif end >= len(text) or (text[end] == "\x1b" and end + 1 >= len(text)):
                        self.pending_text = text[index:]
                        break
                    index = min(end + 1, len(text))
                    continue
                if index + 1 >= len(text):
                    self.pending_text = text[index:]
                    break
                index += 2
                continue
            if char == "\r":
                self.column = 0
            elif char == "\n":
                self.row = min(self.rows - 1, self.row + 1)
            elif char == "\b":
                self.column = max(0, self.column - 1)
            elif char == "\t":
                self.column = min(self.columns - 1, (self.column // 8 + 1) * 8)
            elif char >= " ":
                self._write(char)
            index += 1

    def _csi(self, raw_parameters, final):
        if raw_parameters.startswith("?"):
            return
        values = [int(value) if value.isdigit() else 0 for value in raw_parameters.split(";") if value]
        first = values[0] if values else 0
        amount = first or 1
        if final in ("H", "f"):
            self.row = min(self.rows - 1, max(0, (values[0] if values else 1) - 1))
            self.column = min(self.columns - 1, max(0, (values[1] if len(values) > 1 else 1) - 1))
        elif final == "A":
            self.row = max(0, self.row - amount)
        elif final == "B":
            self.row = min(self.rows - 1, self.row + amount)
        elif final == "C":
            self.column = min(self.columns - 1, self.column + amount)
        elif final == "D":
            self.column = max(0, self.column - amount)
        elif final == "G":
            self.column = min(self.columns - 1, max(0, amount - 1))
        elif final == "J" and first in (2, 3):
            self.clear()
        elif final == "K":
            mode = first
            start, end = (self.column, self.columns) if mode == 0 else (0, self.column + 1) if mode == 1 else (0, self.columns)
            for column in range(start, end):
                self.cells[self.row][column] = " "


class Terminal:
    def __init__(self, argv, env):
        self.master, slave = pty.openpty()
        self.screen = VTScreen(40, 140)
        fcntl.ioctl(slave, termios.TIOCSWINSZ, struct.pack("HHHH", self.screen.rows, self.screen.columns, 0, 0))
        self.process = subprocess.Popen(argv, stdin=slave, stdout=slave, stderr=slave, cwd=ROOT, env=env, start_new_session=True, close_fds=True)
        os.close(slave)
        os.set_blocking(self.master, False)
        self.output = bytearray()

    def drain(self, until, timeout, description, since=0):
        deadline = time.monotonic() + timeout
        needle = until.encode()
        while time.monotonic() < deadline:
            if needle.decode() in self.screen.text():
                return
            if self.process.poll() is not None:
                raise RuntimeError(f"TUI exited while waiting for {description}; exit={self.process.returncode}; output={self.text()[-5000:]}")
            ready, _, _ = select.select([self.master], [], [], 0.1)
            if ready:
                try:
                    data = os.read(self.master, 65536)
                    if data:
                        self.output.extend(data)
                        self.screen.feed(data)
                except BlockingIOError:
                    pass
                except OSError:
                    break
        raise RuntimeError(f"timed out waiting for {description} ({until!r}); screen={self.screen.text()[-2500:]}; output={self.text()[-2500:]}")

    def send(self, text):
        os.write(self.master, text.encode())

    def text(self):
        raw = self.output.decode("utf-8", errors="replace")
        return re.sub(r"\x1b\[[0-?]*[ -/]*[@-~]", "", raw)

    def assert_absent(self, text, description):
        if text in self.text():
            raise RuntimeError(f"{description} appeared too early: {text}")

    def close(self):
        if self.process.poll() is None:
            try:
                self.send("\x03")
                self.process.wait(timeout=5)
            except Exception:
                self.process.terminate()
                try:
                    self.process.wait(timeout=3)
                except subprocess.TimeoutExpired:
                    self.process.kill()
                    self.process.wait()
        os.close(self.master)


def run_cli(binary, db, *args, env=None):
    result = subprocess.run([binary, "--db", db, *args], cwd=ROOT, env=env, text=True, capture_output=True, timeout=60)
    if result.returncode != 0:
        raise RuntimeError(f"command failed: {args}\nstdout={result.stdout}\nstderr={result.stderr}")
    return result.stdout


def create_session(binary, db, workdir):
    return json.loads(run_cli(binary, db, "session", "create", "--workdir", workdir))


def start_http_server(binary, db, port):
    process = subprocess.Popen([binary, "--db", db, "serve", "--listen", f"127.0.0.1:{port}"], cwd=ROOT, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    deadline = time.monotonic() + 10
    while time.monotonic() < deadline:
        if process.poll() is not None:
            raise RuntimeError(f"jig serve exited early: {process.returncode}")
        try:
            with urllib.request.urlopen(f"http://127.0.0.1:{port}/healthz", timeout=0.3) as response:
                if response.status == 200:
                    return process
        except Exception:
            time.sleep(0.1)
    process.terminate()
    raise RuntimeError("jig HTTP server did not become healthy")


def configure_workflow(binary, db, path, model_url, workdir):
    definition = {
        "schema_version": 2,
        "start": "plan",
        "model": {"model": "jig-phase5-e2e", "base_url": model_url, "timeout_ms": 60000},
        "nodes": [
            {"id": "plan", "kind": "plan", "prompt": "Create a concise plan."},
            {"id": "split", "kind": "split", "prompt": "Return exactly two ordered steps."},
            {"id": "agent", "kind": "agent", "prompt": "Describe the current step in one short sentence."},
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
    with open(path, "w", encoding="utf-8") as file:
        json.dump(definition, file, ensure_ascii=False, indent=2)
    run_cli(binary, db, "workflow", "publish", path)
    return create_session(binary, db, workdir)


def verify_status(binary, db, session_id, expected_status, expected_revision):
    state = json.loads(run_cli(binary, db, "session", "status", "--session", session_id))
    if state.get("status") != expected_status or state.get("revision") != expected_revision:
        raise RuntimeError(f"persisted state mismatch: got {state}, expected {expected_status}/revision {expected_revision}")
    return state


def local_tui_acceptance(binary, db, workflow_path, model_url, root):
    work = os.path.join(root, "local-work")
    os.makedirs(work)
    first = configure_workflow(binary, db, workflow_path, model_url, work)
    second = create_session(binary, db, work)
    terminal = Terminal([binary, "--db", db, "tui", "--workdir", work, "--session", first["session_id"]], os.environ.copy())
    try:
        terminal.drain(f"会话 {first['session_id']}  ·", 10, "local session and graph")
        terminal.drain("流程（只读）", 5, "read-only graph")
        terminal.drain("plan(plan)", 5, "workflow topology")
        terminal.send("TUI_ACCEPTANCE_INPUT\r")
        terminal.drain("revision 1", 10, "message append")
        terminal.send(f"/switch {second['session_id']}\r")
        terminal.drain(f"会话 {second['session_id']}  ·", 10, "session switch")
        terminal.drain(f"会话 {second['session_id']}  ·  ready", 5, "second session state")
        switch_back_start = len(terminal.output)
        terminal.send(f"/switch {first['session_id']}\r")
        terminal.drain(f"会话 {first['session_id']}  ·  ready", 10, "switch back", since=switch_back_start)
        terminal.send("/run\r")
        terminal.drain("PLAN_LIVE_FRAGMENT_A", 20, "first live model fragment")
        terminal.assert_absent("PLAN_LIVE_FRAGMENT_B", "second model fragment")
        terminal.drain("PLAN_LIVE_FRAGMENT_B", 10, "second live model fragment")
        terminal.drain(f"会话 {first['session_id']}  ·  paused", 40, "step boundary pause")
        terminal.drain("revision 2", 5, "paused revision")
        terminal.send("/continue\r")
        terminal.drain("VERIFY_LIVE_FRAGMENT_A", 20, "resumed live model output")
        terminal.drain(f"会话 {first['session_id']}  ·  completed", 40, "workflow completion")
        terminal.drain("revision 3", 5, "completed revision")
        text = terminal.text()
        for required in ("TUI_ACCEPTANCE_INPUT", "流程（只读）", "inspect", "verify", "PLAN_LIVE_FRAGMENT_A", "PLAN_LIVE_FRAGMENT_B", "INSPECT_LIVE_FRAGMENT_A", "VERIFY_LIVE_FRAGMENT_A"):
            if required not in text:
                raise RuntimeError(f"local TUI transcript missing {required!r}")
    finally:
        terminal.close()
    state = verify_status(binary, db, first["session_id"], "completed", 3)
    other = verify_status(binary, db, second["session_id"], "ready", 0)
    if state["workflow_version"] != other["workflow_version"]:
        raise RuntimeError("sessions unexpectedly bound to different workflow versions")
    print(f"local PTY: input, live multi-fragment output, read-only graph, session switch, paused/resume/completed verified ({first['session_id']})")


def remote_tui_acceptance(binary, db, workflow_path, model_url, root):
    work = os.path.join(root, "remote-work")
    os.makedirs(work)
    session = configure_workflow(binary, db, workflow_path, model_url, work)
    api_port, proxy_port = free_port(), free_port()
    server = start_http_server(binary, db, api_port)
    Proxy = type("Proxy", (DropProxyHandler,), {})
    Proxy.target_port = api_port
    Proxy.drop_next_transient = True
    Proxy.stream_after_values = []
    Proxy.dropped = threading.Event()
    proxy = http.server.ThreadingHTTPServer(("127.0.0.1", proxy_port), Proxy)
    proxy.daemon_threads = True
    proxy_thread = threading.Thread(target=proxy.serve_forever, daemon=True)
    proxy_thread.start()
    terminal = Terminal([binary, "--db", db, "tui", "--server", f"http://127.0.0.1:{proxy_port}", "--workdir", work, "--session", session["session_id"]], os.environ.copy())
    try:
        terminal.drain(f"会话 {session['session_id']}  ·", 15, "remote session loaded")
        terminal.drain("流程（只读）", 5, "remote workflow snapshot")
        terminal.send("REMOTE_ACCEPTANCE_INPUT\r")
        terminal.drain("revision 1", 15, "remote message append")
        terminal.send("/run\r")
        terminal.drain("PLAN_LIVE_FRAGMENT_A", 20, "remote live model output")
        terminal.drain("事件流断开", 10, "simulated SSE drop")
        if not Proxy.dropped.wait(5):
            raise RuntimeError("proxy did not cut the SSE connection after a transient frame")
        terminal.drain("连接恢复", 10, "SSE reconnect")
        terminal.drain(f"会话 {session['session_id']}  ·  paused", 45, "remote pause")
        try:
            terminal.drain("revision 2", 5, "remote paused revision")
        except RuntimeError as exc:
            durable_state = json.loads(run_cli(binary, db, "session", "status", "--session", session["session_id"]))
            raise RuntimeError(f"TUI did not reconcile paused state; durable state={durable_state}; {exc}") from exc
        terminal.send("/continue\r")
        terminal.drain(f"会话 {session['session_id']}  ·  completed", 45, "remote completion")
        try:
            terminal.drain("revision 3", 5, "remote completed revision")
        except RuntimeError as exc:
            durable_state = json.loads(run_cli(binary, db, "session", "status", "--session", session["session_id"]))
            raise RuntimeError(f"TUI did not reconcile completed state; durable state={durable_state}; {exc}") from exc
    finally:
        terminal.close()
        proxy.shutdown()
        proxy.server_close()
        server.terminate()
        try:
            server.wait(timeout=5)
        except subprocess.TimeoutExpired:
            server.kill()
            server.wait()
    if len(Proxy.stream_after_values) < 2:
        raise RuntimeError(f"expected SSE reconnect; stream cursors were {Proxy.stream_after_values}")
    if Proxy.stream_after_values[0] != Proxy.stream_after_values[1]:
        raise RuntimeError(f"reconnect moved cursor across a transient frame: {Proxy.stream_after_values}")
    state = verify_status(binary, db, session["session_id"], "completed", 3)
    events = json.loads(run_cli(binary, db, "session", "events", "--session", session["session_id"]))
    rendered = json.dumps(events, ensure_ascii=False)
    for marker in ("PLAN_LIVE_FRAGMENT_A", "PLAN_LIVE_FRAGMENT_B", "INSPECT_LIVE_FRAGMENT_A", "VERIFY_LIVE_FRAGMENT_A"):
        if marker not in rendered:
            raise RuntimeError(f"committed events missing completed model response {marker!r}")
    print(f"HTTP PTY: transient frame dropped, cursor {Proxy.stream_after_values[0]} reconnected, durable state {state['status']}/revision {state['revision']} verified ({session['session_id']})")


def main():
    with tempfile.TemporaryDirectory(prefix="jig-phase5-pty-") as temp:
        binary = os.path.join(temp, "jig")
        subprocess.run(["go", "build", "-o", binary, "./cmd/jig"], cwd=ROOT, check=True)
        model_port = free_port()
        ModelHandler.request_count = 0
        model = http.server.ThreadingHTTPServer(("127.0.0.1", model_port), ModelHandler)
        model.daemon_threads = True
        thread = threading.Thread(target=model.serve_forever, daemon=True)
        thread.start()
        try:
            model_url = f"http://127.0.0.1:{model_port}/v1"
            workflow_path = os.path.join(temp, "phase5-workflow.json")
            local_tui_acceptance(binary, os.path.join(temp, "local.db"), workflow_path, model_url, temp)
            remote_tui_acceptance(binary, os.path.join(temp, "remote.db"), workflow_path, model_url, temp)
        finally:
            model.shutdown()
            model.server_close()
        if ModelHandler.request_count < 8:
            raise RuntimeError(f"expected streamed model calls, only saw {ModelHandler.request_count}")
        print(f"delayed OpenAI-compatible SSE service handled {ModelHandler.request_count} model calls")
        print("阶段 5 PTY 验收通过")


if __name__ == "__main__":
    try:
        main()
    except Exception as exc:
        print(f"阶段 5 PTY 验收失败：{exc}", file=sys.stderr)
        raise
