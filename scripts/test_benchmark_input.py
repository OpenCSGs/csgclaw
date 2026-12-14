import importlib.util
import json
from pathlib import Path
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("benchmark", Path(__file__).with_name("benchmark-input.py"))
bench = importlib.util.module_from_spec(spec)
spec.loader.exec_module(bench)


class BenchmarkTest(unittest.TestCase):
    def test_retry_and_missing(self):
        retry = dict(status=503, metrics={"tokens": 5}, usage=None, fields={"id": "x"})
        success = dict(status=200, metrics={"tokens": 7}, usage={"input": 0}, fields={})
        runs = [[dict(retry, fields={"id": key}), success] for key in "abc"]
        report = bench.scenario([runs, runs])
        self.assertEqual(report["baseline"]["varying_fields"], {"1.id": list("abc")})
        self.assertEqual(report["first"]["tokens"]["baseline"]["median"], 5)
        self.assertIsNone(report["first"]["input"]["baseline"]["median"])
        for name, expected in dict(tokens=12, requests=2, retries=1, cached=None,
                                   cached_missing=2, input=0, input_missing=1).items():
            self.assertEqual(report["task"][name]["candidate"]["values"], [expected] * 3)

    def test_multiple_failures(self):
        run = [dict(status=status, metrics=dict(tokens=i), fields={}, usage=None)
               for i, status in enumerate((429, 502, 200))]
        result = bench.scenario([[run], [run]])
        self.assertEqual(result["task"]["retries"]["baseline"]["median"], 2)
        self.assertEqual(result["first_success"]["tokens"]["baseline"]["median"], 2)
        with self.assertRaisesRegex(ValueError, "incomplete"):
            bench.scenario([[run[:-1]], [run]])

    def test_split_gap(self):
        self.assertEqual(bench.split_gap([1, 2, 3, 15, 14, 13]), 12)
        self.assertIsNone(bench.split_gap([1, 2, 3]))
        self.assertIsNone(bench.split_gap([None] * 6))
        self.assertIsNone(bench.split_gap([1, 2, 3, 4, 5, 6, 7]))

    def test_deltas(self):
        data = bench.compare([dict(x=i, y=0) for i in (3, 1, 2)], [dict(x=1, y=2)] * 3)
        self.assertEqual(data["x"]["baseline"], dict(values=[3, 1, 2], min=1, max=3, median=2))
        self.assertEqual(data["x"]["delta"], -1)
        self.assertEqual(data["x"]["percent"], -50)
        self.assertEqual(data["y"]["percent"], "N/A")

    def test_zero_percent(self):
        for value in (-1, -100000000):
            metric = bench.compare([dict(x=value)], [dict(x=value)])["x"]
            self.assertEqual(json.dumps(metric["percent"]), "0")
        metric = bench.compare([dict(x=100000000)], [dict(x=99999999)])["x"]
        self.assertEqual(json.dumps(metric["percent"]), "0")

    def test_invalid_pair(self):
        with self.assertRaisesRegex(ValueError, "three repeats"):
            bench.benchmark("base", "head", 2, False)
        with patch.object(bench, "snapshot", return_value=(Path("."), "same")):
            with self.assertRaisesRegex(ValueError, "distinct"):
                bench.benchmark("base", "head", 3, False)

    def test_paired_capture(self):
        def capture(tree, work):
            (work / "home").mkdir()
            tokens = 20 if tree.name == "before" else 15
            return {"manager/hello": [dict(status=200, metrics=dict(tokens=tokens),
                                           usage=None, fields={})]}

        with patch.object(bench, "snapshot", side_effect=lambda ref, tree: (tree, ref)), \
                patch.object(bench, "capture", side_effect=capture) as mock:
            result = bench.benchmark("base", "head", 3, False)
            self.assertEqual(mock.call_count, 6)
            self.assertTrue(result["comparable"])
            self.assertEqual(result["candidate_tree"], "head")
            for scope in ("first", "task"):
                metric = result["scenarios"]["manager/hello"][scope]["tokens"]
                self.assertEqual(metric["delta"], -5)
                self.assertEqual(metric["percent"], -25)
                self.assertEqual(metric["max_within_run_range"], 0)


if __name__ == "__main__":
    unittest.main()
