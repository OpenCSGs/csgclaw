"""Offline paired Codex input benchmark. Never export request text or process logs."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import statistics
import subprocess
import tempfile

from input_snapshot import snapshot

ROOT = Path(__file__).resolve().parents[1]
PACKAGE = Path("internal/runtime/codex")
HARNESS = PACKAGE / "input_benchmark_test.go"
DATA = ROOT / PACKAGE / "testdata/input_benchmark"
SAMPLES = DATA / "scenarios.json"
USAGE = ("input", "output", "total", "cached")


def capture(tree, work):
    overlay = work / "overlay.json"
    overlay.write_text(json.dumps({"Replace": {str(tree / HARNESS): str(ROOT / HARNESS)}}))
    home = work / "home"
    home.mkdir()
    result = subprocess.run(
        ["go", "test", "-count=1", "-v", "-overlay", str(overlay),
         "-run", "^TestInputBenchmark$", "./internal/runtime/codex"],
        cwd=tree, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
        timeout=420, env=dict(os.environ, GOPROXY="off", GOWORK="off",
                              INPUT_BENCHMARK=str(SAMPLES), INPUT_BENCH_HOME=str(home)),
    )
    if result.returncode or "--- PASS: TestInputBenchmark " not in result.stdout:
        raise ValueError("Codex verification or scenario failed")
    rows = {}
    for line in result.stdout.splitlines():
        if line.startswith("BENCH "):
            _, role, name, data = line.split(" ", 3)
            key = role + "/" + name
            if key in rows:
                raise ValueError("duplicate sample")
            rows[key] = json.loads(data)
    expected = {role + "/" + name for role in ("manager", "worker")
                for name in ("hello", "goal", "continue", "collaboration", "browser")}
    if set(rows) != expected or not all(rows.values()):
        raise ValueError("incomplete capture")
    return rows


def successful(request):
    return 200 <= request["status"] < 300


def aggregate(requests):
    values = {"requests": len(requests), "retries": sum(not successful(r) for r in requests[:-1])}
    for name in requests[0]["metrics"]:
        values[name] = sum(r["metrics"][name] for r in requests)
    for name in USAGE:
        counts = [(r["usage"] or {}).get(name) for r in requests]
        values[name + "_missing"] = counts.count(None)
        known = [x for x in counts if x is not None]
        values[name] = sum(known) if known else None
    return values


def stats(values):
    present = [v for v in values if v is not None]
    return dict(values=values, median=statistics.median(present) if present else None,
                min=min(present, default=None), max=max(present, default=None))


def split_gap(values):
    # Independent groups on the same revision, with equal sample sizes.
    n = len(values) // 2
    if n < 3 or len(values) % 2 or None in values:
        return None
    return abs(statistics.median(values[:n]) - statistics.median(values[-n:]))


def compare(before, after):
    result = {}
    for key in before[0]:
        base, candidate = [stats([v[key] for v in runs]) for runs in (before, after)]
        a, b = base["median"], candidate["median"]
        delta = None if None in (a, b) else b - a
        spans = [side["max"] - side["min"] for side in (base, candidate)
                 if side["min"] is not None]
        percent = "N/A"
        if a and delta is not None:
            percent = round(100 * delta / a, 5) or 0
        result[key] = dict(baseline=base, candidate=candidate, delta=delta,
                           baseline_split_gap=split_gap(base["values"]),
                           candidate_split_gap=split_gap(candidate["values"]),
                           max_within_run_range=max(spans, default=None),
                           percent=percent)
    return result


def scenario(pair):
    report = {}
    for scope, end in (("first", 1), ("task", None)):
        report[scope] = compare(*[[aggregate(run[:end]) for run in runs] for runs in pair])
    if any(not successful(run[-1]) for runs in pair for run in runs):
        raise ValueError("incomplete scenario")
    report["first_success"] = compare(*[
        [aggregate([next(r for r in run if successful(r))]) for run in runs]
        for runs in pair])
    for side, runs in zip(("baseline", "candidate"), pair):
        changes = {}
        for i, attempts in enumerate(zip(*runs, strict=True)):
            for field in sorted(set().union(*(r["fields"] for r in attempts))):
                hashes = [r["fields"].get(field) for r in attempts]
                if len(set(hashes)) > 1:
                    changes[f"{i + 1}.{field}"] = hashes
        report[side] = dict(varying_fields=changes, attempts=[
            [{k: v for k, v in r.items() if k != "fields"} for r in run] for run in runs])
    return report


def benchmark(baseline, candidate, repeats, control):
    if repeats < 3:
        raise ValueError("need three repeats")
    samples = [[], []]
    with tempfile.TemporaryDirectory(prefix="csgclaw-bench-") as tmp:
        work = Path(tmp)
        before = snapshot(candidate if control else baseline, work / "before")
        after = snapshot(candidate, work / "after")
        if not control and before[1] == after[1]:
            raise ValueError("need distinct comparison trees")
        for i in range(repeats):
            for j, (tree, _) in enumerate((before, after)):
                samples[j].append(capture(tree, work))
                (work / "home").rename(work / f"done-{i}-{j}")
    return dict(comparable=not control, mode="control" if control else "paired",
                baseline_tree=before[1], candidate_tree=after[1], repeats=repeats,
                script_sha256=hashlib.sha256(Path(__file__).read_bytes()).hexdigest(),
                codex="0.167.1", model="gpt-5.5", tokenizer="v0.8.1 o200k_base",
                serialization="Go encoding/json compact sorted keys, EscapeHTML=false, UseNumber",
                skills="bundled role defaults, isolated home", memory="disabled",
                tools=["native", "review_document", "browser_title"],
                synthetic=True, billable=False, samples=json.loads(SAMPLES.read_text()),
                harness_sha256=hashlib.sha256((ROOT / HARNESS).read_bytes()).hexdigest(),
                scenarios={key: scenario([[run[key] for run in runs] for runs in samples])
                           for key in sorted(samples[0][0])})


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--baseline", default="origin/main")
    parser.add_argument("--candidate", default="HEAD")
    parser.add_argument("--repeats", type=int, default=6)
    parser.add_argument("--control", action="store_true", help="repeat candidate on both sides")
    args = parser.parse_args()
    try:
        print(json.dumps(benchmark(args.baseline, args.candidate, args.repeats, args.control),
                         ensure_ascii=False, sort_keys=True, indent=2))
    except (OSError, ValueError, KeyError, TypeError, subprocess.SubprocessError) as error:
        reason = str(error) if type(error) is ValueError else "check revisions and pinned environment"
        print(json.dumps(dict(comparable=False, error=type(error).__name__, reason=reason)))
        raise SystemExit(1)
