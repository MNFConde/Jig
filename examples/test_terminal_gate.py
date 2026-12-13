"""Test the acceptance gate without launching an interactive terminal."""
import unittest
from examples import terminal_gate as gate


class TerminalGateTest(unittest.TestCase):
    def test_only_linux_requires_packaged_editor(self):
        self.assertIn("editor", gate.required(9, "linux"))
        for system in ("darwin", "win32"):
            self.assertNotIn("editor", gate.required(9, system))
            self.assertIn("remote", gate.required(9, system))

    def test_missing_skipped_duplicate_or_failed_scenario_fails(self):
        passed = "PASS:offline\nPASS:restart\n"
        gate.verify(8, passed, 0)
        for output, status in [(passed, 1), ("", 0), ("PASS:restart", 0),
                               (passed + "PASS:restart", 0), (passed + "SKIP:optional", 0),
                               ("PASS:offline\nSKIP:restart", 0)]:
            with self.subTest(output=output, status=status), self.assertRaises(RuntimeError):
                gate.verify(8, output, status)

    def test_timeout_cannot_pass_or_publish_raw_output(self):
        import subprocess
        import tempfile
        from pathlib import Path
        from unittest.mock import patch

        timeout = subprocess.TimeoutExpired("candidate", 300, output=b"private-output")
        with (tempfile.TemporaryDirectory() as directory,
              patch.object(gate.platform, "platform", return_value="test"),
              patch.object(gate.platform, "machine", return_value="test"),
              patch.object(gate.subprocess, "run", side_effect=timeout)):
            reports = Path(directory) / "reports"
            with self.assertRaisesRegex(RuntimeError, "phase 5 timed out") as error:
                gate.run(Path("candidate"), reports)
            self.assertNotIn("private-output", str(error.exception))
            summary = gate.json.loads((reports / "summary.json").read_text())
            self.assertEqual(summary["passed"], [])
            self.assertEqual(summary["running"], 5)
