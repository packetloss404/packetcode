import runpy
import unittest
from pathlib import Path

verify_cancellation = runpy.run_path(str(Path(__file__).with_name("zed-smoke.py")))["verify_cancellation"]


class CancellationTests(unittest.TestCase):
    def test_only_provider_receipt_confirms_cancellation(self):
        verify_cancellation("listening\nSMOKE_CANCELLED\n")
        for text in ("", "SMOKE_WAIT\n", "log: SMOKE_CANCELLED\n",
                     "SMOKE_CANCELLED\nSMOKE_CANCELLED\n"):
            with self.subTest(text=text), self.assertRaisesRegex(RuntimeError, "exactly one"):
                verify_cancellation(text)

    def test_later_cancel_does_not_mask_timeout(self):
        with self.assertRaisesRegex(RuntimeError, "timed out"):
            verify_cancellation("SMOKE_WAIT_TIMEOUT\nSMOKE_CANCELLED\n")


if __name__ == "__main__":
    unittest.main()
