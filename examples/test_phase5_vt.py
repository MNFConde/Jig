"""Unit checks for PTY screen parsing across arbitrary read boundaries."""
import importlib.util
import os
import pathlib
import sys
import tempfile
import unittest

spec = importlib.util.spec_from_file_location("phase5_pty", pathlib.Path(__file__).with_name("phase5-pty-e2e.py"))
phase5 = importlib.util.module_from_spec(spec)
spec.loader.exec_module(phase5)


class VTScreenChunkingTest(unittest.TestCase):
    def test_byte_at_a_time_matches_single_read(self):
        payload = "\x1b[2J\x1b[H会话 abc · paused revision 2\r\n第二行\x1b[2K".encode()
        expected = phase5.VTScreen(8, 40)
        expected.feed(payload)
        actual = phase5.VTScreen(8, 40)
        for byte in payload:
            actual.feed(bytes([byte]))
        self.assertEqual(actual.text(), expected.text())

    def test_split_csi_and_osc_are_preserved(self):
        payload = b"\x1b]0;title\x07\x1b[2;3HOK"
        expected = phase5.VTScreen(4, 12)
        expected.feed(payload)
        actual = phase5.VTScreen(4, 12)
        for chunk in (payload[:2], payload[2:7], payload[7:10], payload[10:]):
            actual.feed(chunk)
        self.assertEqual(actual.text(), expected.text())


@unittest.skipIf(os.name == "nt", "Unix PTY integration test")
class TerminalOutputBoundaryTest(unittest.TestCase):
    def test_close_drains_output_until_graceful_exit(self):
        with tempfile.TemporaryDirectory() as directory:
            marker = pathlib.Path(directory) / "exited"
            script = (
                "import pathlib, sys, tty\n"
                "tty.setraw(sys.stdin.fileno())\n"
                "print('ready', flush=True)\n"
                "sys.stdin.read(1)\n"
                "sys.stdout.write('x' * 200000); sys.stdout.flush()\n"
                "pathlib.Path(sys.argv[1]).write_text('exited')\n"
            )
            terminal = phase5.UnixPTY([sys.executable, "-u", "-c", script, str(marker)], os.environ.copy(), cwd=directory)
            terminal.drain("ready", 3, "signal handler ready")
            terminal.close()
            self.assertEqual(terminal.process.returncode, 0)
            self.assertEqual(marker.read_text(), "exited")

    def test_old_screen_text_does_not_satisfy_a_new_output_boundary(self):
        script = "import sys; print('ready', flush=True); sys.stdin.readline(); print('ready', flush=True); sys.stdin.readline()"
        terminal = phase5.UnixPTY([sys.executable, "-u", "-c", script], os.environ.copy(), cwd=os.getcwd())
        try:
            terminal.drain("ready", 3, "initial output")
            boundary = len(terminal.output)
            with self.assertRaisesRegex(RuntimeError, "timed out"):
                terminal.drain("ready", 0.2, "new output", since=boundary)
            terminal.send("continue\r")
            terminal.drain("ready", 3, "new output", since=boundary)
            terminal.send("done\r")
            terminal.process.wait(timeout=3)
        finally:
            terminal.close()


if __name__ == "__main__":
    unittest.main()


class TerminalTraceTest(unittest.TestCase):
    def test_wait_failure_masks_expected_text_input_and_screen(self):
        import json
        from unittest.mock import patch

        with tempfile.TemporaryDirectory() as directory:
            path = pathlib.Path(directory) / "trace.json"
            adapter = "WindowsConPTY" if os.name == "nt" else "UnixPTY"
            with patch.object(phase5, adapter) as factory, patch.dict(os.environ, {"JIG_PTY_TRACE": str(path)}):
                terminal = phase5.Terminal([], {}, directory)
                factory.return_value.screen.text.return_value = "模型配置 │ secret-on-screen"
                factory.return_value.drain.side_effect = RuntimeError("private-output")
                terminal.send("private-input")
                with self.assertRaisesRegex(RuntimeError, "wait failed") as error:
                    terminal.drain("private-value", 1, "credential prompt")
                terminal.close()
                raw = path.read_text(encoding="utf-8")
                for secret in ("secret-on-screen", "private-output", "private-input", "private-value"):
                    self.assertNotIn(secret, raw + str(error.exception))
                record = json.loads(raw)
                self.assertEqual(record["steps"], ["credential prompt"])
                self.assertIn("模型配置", record["labels"])
                self.assertIn("│", record["layout"])

    def test_background_title_does_not_confirm_modal_closed(self):
        screen = phase5.VTScreen(8, 50)
        title = "交互 TUI · 首页"
        screen.feed((title + "\r\n│ 设置").encode())
        self.assertFalse(phase5.screen_matches(screen, b"", title, 0, absent="│ 设置"))
        screen.feed(b"\r\x1b[2K")
        self.assertTrue(phase5.screen_matches(screen, b"", title, 0, absent="│ 设置"))
