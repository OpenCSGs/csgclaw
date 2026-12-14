"""Offline checks for the Manager request comparison's revision guard."""

from pathlib import Path
import runpy
import subprocess
import unittest
from unittest.mock import patch


comparison = runpy.run_path(str(Path(__file__).with_name("compare-manager-requests.py")))


class MeasurementTest(unittest.TestCase):
    def test_requires_one_passing_capture(self):
        capture = "outbound text: copies=2, tokens (o200k_base)=10000\n"
        passed = "--- PASS: TestManagerInstructionRequest (1s)\n"
        for output, code in [
            ("--- SKIP: TestManagerInstructionRequest (0s)", 0),
            (passed, 0),
            (capture + capture + passed, 0),
            (capture + passed, 1),
        ]:
            result = subprocess.CompletedProcess([], code, stdout=output)
            with self.subTest(output=output, code=code), patch(
                "subprocess.run", return_value=result
            ), patch.object(Path, "write_text"), self.assertRaises(SystemExit):
                comparison["measure"](Path("."), "baseline", Path("."))


if __name__ == "__main__":
    unittest.main()
