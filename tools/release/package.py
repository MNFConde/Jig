#!/usr/bin/env python3
"""Build the phase 7 portable Jig archive for the current or requested target."""

import argparse
import os
from pathlib import Path
import platform
import subprocess
import sys
import tarfile
import tempfile
import zipfile


ROOT = Path(__file__).resolve().parents[2]


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--platform", choices=("linux", "windows", "macos"), default=None)
    parser.add_argument("--arch", choices=("amd64", "arm64"), default=None)
    parser.add_argument("--output", type=Path, default=ROOT / "dist")
    args = parser.parse_args()

    target_os = args.platform or {"Linux": "linux", "Windows": "windows", "Darwin": "macos"}.get(platform.system())
    target_arch = args.arch or {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}.get(platform.machine().lower())
    if not target_os or not target_arch:
        parser.error("unsupported target; provide --platform and --arch")
    if (target_os, target_arch) not in (("linux", "amd64"), ("windows", "amd64"), ("macos", "arm64")):
        parser.error("supported candidates are linux/amd64, windows/amd64, and macos/arm64")

    output = args.output.resolve()
    output.mkdir(parents=True, exist_ok=True)
    if target_os == "linux":
        if platform.system() != "Linux" or target_arch != "amd64":
            parser.error("Linux packaging must run natively on Linux amd64 because it invokes make package")
        subprocess.run(["make", "package", f"PACKAGE_DIR={output}", "TARGET_ARCH=amd64"], cwd=ROOT, check=True)
        archive = output / "jig-linux-amd64.tar.gz"
    else:
        suffix = ".exe" if target_os == "windows" else ""
        archive_os = "darwin" if target_os == "macos" else target_os
        name = f"jig-{archive_os}-{target_arch}"
        archive = output / (name + (".zip" if target_os == "windows" else ".tar.gz"))
        with tempfile.TemporaryDirectory(prefix="jig-release-build-") as temp:
            binary = Path(temp) / ("jig.exe" if suffix else "jig")
            env = os.environ.copy()
            env.update(GOOS="windows" if target_os == "windows" else "darwin", GOARCH=target_arch, CGO_ENABLED="0")
            subprocess.run(["go", "build", "-trimpath", "-o", str(binary), "./cmd/jig"], cwd=ROOT, env=env, check=True)
            fd, temporary_archive = tempfile.mkstemp(prefix=f".{name}.", suffix=archive.suffix, dir=output)
            os.close(fd)
            try:
                if target_os == "windows":
                    with zipfile.ZipFile(temporary_archive, "w", zipfile.ZIP_DEFLATED) as zf:
                        zf.write(binary, "jig.exe")
                else:
                    with tarfile.open(temporary_archive, "w:gz") as tf:
                        tf.add(binary, arcname="jig")
                os.replace(temporary_archive, archive)
            finally:
                if os.path.exists(temporary_archive):
                    os.unlink(temporary_archive)
    print(archive)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
