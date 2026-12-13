import importlib.util
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock


SCRIPT = Path(__file__).with_name("remote.py")
spec = importlib.util.spec_from_file_location("release_guest_remote", SCRIPT)
remote = importlib.util.module_from_spec(spec)
spec.loader.exec_module(remote)


class DummyProcess:
    returncode = None

    def terminate(self):
        pass

    def wait(self, timeout=None):
        return 0


class QemuMemoryTest(unittest.TestCase):
    def test_linux_guest_has_one_gibibyte_of_memory(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            archive = root / "candidate.tar.gz"
            archive.touch()
            guest = root / "guest"
            guest.mkdir()
            args = [
                "remote.py",
                "--archive",
                str(archive),
                "--guest",
                str(guest),
                "--qemu",
                "qemu-test-double",
            ]

            def unpack_archive(_archive, destination):
                (Path(destination) / "jig").write_text("fake binary", encoding="utf-8")

            with (
                mock.patch.object(remote.sys, "argv", args),
                mock.patch.object(remote.shutil, "unpack_archive", side_effect=unpack_archive),
                mock.patch.object(remote, "wait_healthy"),
                mock.patch.object(remote, "run"),
                mock.patch.object(remote.subprocess, "Popen", return_value=DummyProcess()) as popen,
            ):
                remote.main()

            command = popen.call_args.args[0]
            memory_index = command.index("-m") + 1
            self.assertEqual(command[memory_index], "1024")


if __name__ == "__main__":
    unittest.main()
