from __future__ import annotations

import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).with_name("budget.py")


class BudgetCLITest(unittest.TestCase):
    def setUp(self) -> None:
        self.temp = tempfile.TemporaryDirectory()
        self.repo = Path(self.temp.name)
        self.git("init", "-q")
        self.git("config", "user.email", "budget-test@example.invalid")
        self.git("config", "user.name", "Budget Test")

    def tearDown(self) -> None:
        self.temp.cleanup()

    def git(self, *args: str) -> str:
        result = subprocess.run(
            ["git", *args], cwd=self.repo, check=True, text=True,
            stdout=subprocess.PIPE, stderr=subprocess.PIPE,
        )
        return result.stdout.strip()

    def commit(self, message: str) -> str:
        self.git("add", "-A")
        self.git("commit", "-qm", message)
        return self.git("rev-parse", "HEAD")

    def check(self, base: str, head: str) -> tuple[subprocess.CompletedProcess[str], dict]:
        result = subprocess.run(
            [sys.executable, str(SCRIPT), str(self.repo), base, head, "--json"],
            check=False, text=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
        )
        payload = json.loads(result.stdout) if result.stdout else {}
        return result, payload

    def test_additions_are_listed_separately_from_existing_budget(self) -> None:
        (self.repo / "tracked.go").write_text("package tracked\n", encoding="utf-8")
        base = self.commit("base")
        (self.repo / "tracked.go").write_text("package tracked\n// change\n", encoding="utf-8")
        (self.repo / "new_module.go").write_text("package newmodule\n" + "// line\n" * 550, encoding="utf-8")
        head = self.commit("add module")

        result, report = self.check(base, head)

        self.assertEqual(0, result.returncode)
        self.assertTrue(report["passed"])
        self.assertEqual(1, report["existing_changed_lines"])
        self.assertEqual(["new_module.go"], report["added_modules"])

    def test_existing_file_and_line_limits_are_enforced(self) -> None:
        for index in range(11):
            (self.repo / f"file{index}.go").write_text("package p\n", encoding="utf-8")
        base = self.commit("base")
        for index in range(11):
            path = self.repo / f"file{index}.go"
            path.write_text(path.read_text(encoding="utf-8") + "// changed\n", encoding="utf-8")
        head = self.commit("touch eleven files")

        result, report = self.check(base, head)

        self.assertEqual(1, result.returncode)
        self.assertFalse(report["passed"])
        self.assertEqual(11, report["existing_files"])
        self.assertEqual(11, report["existing_changed_lines"])

    def test_deleted_file_lines_count_against_budget(self) -> None:
        (self.repo / "large.go").write_text("package p\n" + "// line\n" * 510, encoding="utf-8")
        base = self.commit("base")
        (self.repo / "large.go").unlink()
        head = self.commit("delete file")

        result, report = self.check(base, head)

        self.assertEqual(1, result.returncode)
        self.assertEqual(1, report["existing_files"])
        self.assertEqual(511, report["existing_changed_lines"])

    def test_rename_is_treated_as_delete_and_new_module(self) -> None:
        (self.repo / "old.go").write_text("package p\n" + "// line\n" * 510, encoding="utf-8")
        base = self.commit("base")
        (self.repo / "old.go").rename(self.repo / "new.go")
        head = self.commit("rename file")

        result, report = self.check(base, head)

        self.assertEqual(1, result.returncode)
        self.assertEqual(1, report["existing_files"])
        self.assertEqual(511, report["existing_changed_lines"])
        self.assertEqual(["new.go"], report["added_modules"])

    def test_binary_diff_fails_closed(self) -> None:
        (self.repo / "image.bin").write_bytes(b"\x00old")
        base = self.commit("base")
        (self.repo / "image.bin").write_bytes(b"\x00new payload")
        head = self.commit("binary change")

        result, report = self.check(base, head)

        self.assertEqual(1, result.returncode)
        self.assertFalse(report["passed"])
        self.assertEqual(["image.bin"], report["binary_files"])


if __name__ == "__main__":
    unittest.main()
