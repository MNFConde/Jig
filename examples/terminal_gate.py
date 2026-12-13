"""Run required terminal scenarios against one native candidate. Never relay raw output."""
import argparse
import json
import os
from pathlib import Path
import platform
import subprocess
import sys

SCENARIOS = {
    5: ("local", "reconnect", "retry"),
    8: ("offline", "restart"),
    9: ("masked", "first-start", "demo", "switch", "local", "remote"),
}


def required(phase, system):
    return SCENARIOS[phase] + (("editor",) if phase == 9 and system == "linux" else ())


def verify(phase, output, status):
    markers = [line for line in output.splitlines() if line.startswith(("PASS:", "SKIP:"))]
    expected = ["PASS:" + name for name in required(phase, sys.platform)]
    if status or markers != expected:
        missing = [name for name in expected if name not in markers]
        raise RuntimeError(f"phase {phase}: exit={status}, missing={missing}, check scenario order and skips")


def run(binary, reports):
    reports.mkdir(parents=True, exist_ok=False)
    summary = {"system": platform.platform(), "arch": platform.machine(),
               "commit": os.getenv("GITHUB_SHA"), "passed": []}
    if os.getenv("GITHUB_RUN_ID"):
        summary["run"] = (f"{os.environ['GITHUB_SERVER_URL']}/{os.environ['GITHUB_REPOSITORY']}"
                          f"/actions/runs/{os.environ['GITHUB_RUN_ID']}")
    for phase in SCENARIOS:
        summary["running"] = phase
        report = reports / "summary.json"
        report.write_text(json.dumps(summary, indent=2), encoding="utf-8")
        script = Path(__file__).with_name(f"phase{phase}-pty-e2e.py")
        env = {k: v for k, v in os.environ.items() if not k.upper().startswith("JIG_")}
        env.update(JIG_PTY_TRACE=str((reports / f"phase{phase}.json").resolve()),
                   PYTHONIOENCODING="utf-8")
        try:
            result = subprocess.run([sys.executable, str(script), "--binary", str(binary.resolve())],
                                    capture_output=True, timeout=300, env=env)
        except subprocess.TimeoutExpired:
            raise RuntimeError(f"phase {phase} timed out") from None
        verify(phase, result.stdout.decode("utf-8", errors="replace"), result.returncode)
        summary["passed"].extend(f"{phase}/{name}" for name in required(phase, sys.platform))
        print(f"phase {phase} passed:", *required(phase, sys.platform), flush=True)
    del summary["running"]
    report.write_text(json.dumps(summary, indent=2), encoding="utf-8")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--reports", type=Path, required=True)
    args = parser.parse_args()
    run(args.binary, args.reports)
