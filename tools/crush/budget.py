#!/usr/bin/env python3
"""Check a Crush integration patch against the stage 10 pilot budget."""

from __future__ import annotations

import argparse
import json
import subprocess
import sys
from dataclasses import asdict, dataclass
from pathlib import Path

MAX_EXISTING_FILES = 10
MAX_CHANGED_LINES = 500


class BudgetError(Exception):
    """Raised when the comparison cannot be measured safely."""


@dataclass
class Change:
    path: str
    status: str
    added: int
    deleted: int
    binary: bool


@dataclass
class Report:
    base: str
    head: str
    existing_files: int
    existing_changed_lines: int
    added_modules: list[str]
    binary_files: list[str]
    limits: dict[str, int]
    passed: bool


def git(repo: Path, *args: str) -> bytes:
    result = subprocess.run(
        ["git", "-C", str(repo), *args],
        check=False,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
    )
    if result.returncode:
        message = result.stderr.decode("utf-8", errors="replace").strip()
        raise BudgetError(message or f"git {' '.join(args)} failed")
    return result.stdout


def _name_status(repo: Path, base: str, head: str) -> dict[str, str]:
    raw = git(repo, "diff", "--no-renames", "--name-status", "-z", base, head)
    fields = raw.split(b"\0")
    if fields and fields[-1] == b"":
        fields.pop()
    if len(fields) % 2:
        raise BudgetError("git returned malformed name-status data")
    changes: dict[str, str] = {}
    for index in range(0, len(fields), 2):
        status = fields[index].decode("ascii", errors="replace")
        path = fields[index + 1].decode("utf-8", errors="surrogateescape")
        changes[path] = status
    return changes


def _numstat(repo: Path, base: str, head: str) -> dict[str, tuple[int, int, bool]]:
    raw = git(repo, "diff", "--no-renames", "--numstat", "-z", base, head)
    fields = raw.split(b"\0")
    if fields and fields[-1] == b"":
        fields.pop()
    stats: dict[str, tuple[int, int, bool]] = {}
    for record in fields:
        try:
            added, deleted, path = record.split(b"\t", 2)
        except ValueError as exc:
            raise BudgetError("git returned malformed numstat data") from exc
        name = path.decode("utf-8", errors="surrogateescape")
        binary = added == b"-" or deleted == b"-"
        stats[name] = (
            0 if binary else int(added),
            0 if binary else int(deleted),
            binary,
        )
    return stats


def inspect(repo: Path, base: str, head: str) -> Report:
    repo = repo.resolve()
    if not (repo / ".git").exists():
        raise BudgetError(f"not a git repository: {repo}")
    git(repo, "rev-parse", "--verify", f"{base}^{{commit}}")
    git(repo, "rev-parse", "--verify", f"{head}^{{commit}}")

    statuses = _name_status(repo, base, head)
    stats = _numstat(repo, base, head)
    existing_paths = [path for path, status in statuses.items() if status != "A"]
    added_modules = sorted(path for path, status in statuses.items() if status == "A")
    binary_files = sorted(path for path, (_, _, binary) in stats.items() if binary)

    changed_lines = sum(
        added + deleted
        for path, (added, deleted, binary) in stats.items()
        if path in existing_paths and not binary
    )
    passed = (
        len(existing_paths) <= MAX_EXISTING_FILES
        and changed_lines <= MAX_CHANGED_LINES
        and not binary_files
    )
    return Report(
        base=base,
        head=head,
        existing_files=len(existing_paths),
        existing_changed_lines=changed_lines,
        added_modules=added_modules,
        binary_files=binary_files,
        limits={"existing_files": MAX_EXISTING_FILES, "changed_lines": MAX_CHANGED_LINES},
        passed=passed,
    )


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("repo", type=Path, help="Crush git repository")
    parser.add_argument("base", help="base commit SHA or ref")
    parser.add_argument("head", help="head commit SHA or ref")
    parser.add_argument("--json", action="store_true", help="print machine-readable JSON")
    args = parser.parse_args(argv)
    try:
        report = inspect(args.repo, args.base, args.head)
    except BudgetError as exc:
        print(f"budget check failed: {exc}", file=sys.stderr)
        return 2

    if args.json:
        print(json.dumps(asdict(report), ensure_ascii=False, indent=2))
    else:
        state = "PASS" if report.passed else "FAIL"
        print(f"{state}: {report.existing_files}/{MAX_EXISTING_FILES} existing files, "
              f"{report.existing_changed_lines}/{MAX_CHANGED_LINES} changed lines")
        print(f"Added modules ({len(report.added_modules)}):")
        for path in report.added_modules:
            print(f"  {path}")
        if report.binary_files:
            print("Binary changes cannot be measured as line changes:")
            for path in report.binary_files:
                print(f"  {path}")
    return 0 if report.passed else 1


if __name__ == "__main__":
    raise SystemExit(main())
