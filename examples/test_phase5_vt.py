"""Unit checks for PTY screen parsing across arbitrary read boundaries."""
import importlib.util
import pathlib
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


if __name__ == "__main__":
    unittest.main()
