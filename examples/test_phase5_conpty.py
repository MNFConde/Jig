"""Check the Windows adapter's backend selection and output handling on any host."""
import importlib.util
import pathlib
import sys
import types
import unittest
from unittest import mock

spec = importlib.util.spec_from_file_location("phase5_pty", pathlib.Path(__file__).with_name("phase5-pty-e2e.py"))
phase5 = importlib.util.module_from_spec(spec)
spec.loader.exec_module(phase5)


class WindowsConPTYTest(unittest.TestCase):
    def test_explicit_conpty_and_output_after_child_exit(self):
        process = mock.Mock()
        process.spawn.return_value = True
        process.get_exitstatus.return_value = 0
        process.read.side_effect = ["", "\x1b[2J\x1b[H会话 ready"] + [""] * 1000
        pty = mock.Mock(return_value=process)
        module = types.SimpleNamespace(Backend=types.SimpleNamespace(ConPTY=0), PTY=pty, WinptyError=OSError)
        with mock.patch.dict(sys.modules, {"winpty": module}), mock.patch.object(phase5.shutil, "which", return_value="C:\\jig.exe"):
            terminal = phase5.WindowsConPTY(["jig.exe", "--db", "a b.db"], {"PYWINPTY_BACKEND": "1"}, "C:\\work")
            self.assertEqual(terminal.capture_until_exit(), 0)
            self.assertIn("会话 ready", terminal.screen.text())
            terminal.close()
        pty.assert_called_once_with(140, 40, backend=0)
        self.assertEqual(process.spawn.call_args.kwargs["cmdline"], ' --db "a b.db"')
        self.assertEqual(process.spawn.call_args.kwargs["cwd"], "C:\\work")

    def test_live_read_errors_are_not_silenced(self):
        process = mock.Mock()
        process.spawn.return_value = True
        process.get_exitstatus.return_value = None
        process.read.side_effect = OSError("injected read failure")
        module = types.SimpleNamespace(Backend=types.SimpleNamespace(ConPTY=0), PTY=mock.Mock(return_value=process), WinptyError=OSError)
        with mock.patch.dict(sys.modules, {"winpty": module}), mock.patch.object(phase5.shutil, "which", return_value="jig.exe"):
            terminal = phase5.WindowsConPTY(["jig.exe"], {}, ".")
            with self.assertRaisesRegex(OSError, "injected read failure"):
                terminal.read_ready()


if __name__ == "__main__":
    unittest.main()
