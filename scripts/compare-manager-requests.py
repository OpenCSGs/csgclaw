"""Compare a clean offline baseline with the candidate."""

import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile


from input_snapshot import ROOT, snapshot
test = Path("internal/runtime/codex/manager_request_test.go")


def measure(tree, revision, work):
    overlay = work / "overlay.json"
    overlay.write_text(json.dumps({"Replace": {str(tree / test): str(ROOT / test)}}))
    result = subprocess.run(
        ["go", "test", "-count=1", "-v", "-overlay", str(overlay),
         "-run", "^TestManagerInstructionRequest$", "./internal/runtime/codex"],
        cwd=tree, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True,
        env=dict(os.environ, GOPROXY="off", GOWORK="off",
                 CSGCLAW_COMPARE_MANAGER_ROOT=str(work / "run"),
                 CSGCLAW_COMPARE_MANAGER_REV=revision),
    )
    matches = re.findall(r"outbound text: copies=(\d+), tokens \(o200k_base\)=(\d+)", result.stdout)
    if result.returncode or len(matches) != 1 or "--- PASS: TestManagerInstructionRequest " not in result.stdout:
        raise SystemExit(f"{revision} request check failed or skipped; run the pinned test with -v")
    copies, tokens = map(int, matches[0])
    print(f"{revision}: copies={copies}, tokens={tokens}", flush=True)
    return copies, tokens


if __name__ == "__main__":
    if len(sys.argv) > 3 or not os.environ.get("CSGCLAW_TEST_CODEX_BINARY"):
        sys.exit("Set CSGCLAW_TEST_CODEX_BINARY and supply optional baseline and candidate refs")
    with tempfile.TemporaryDirectory(prefix="manager-check-") as tmp:
        work = Path(tmp)
        baseline, old_tree = snapshot(sys.argv[1] if len(sys.argv) > 1 else "origin/main", work / "base")
        candidate, new_tree = snapshot(sys.argv[2] if len(sys.argv) > 2 else "HEAD", work / "candidate")
        if old_tree == new_tree or (baseline / test).exists():
            sys.exit("Expected a separate pre-fix baseline tree")
        print("baseline", old_tree, "candidate", new_tree, flush=True)
        name = "internal/template/embed/manager/codex/instructions/AGENTS.md"
        if (baseline / name).read_bytes() != (candidate / name).read_bytes():
            sys.exit("Manager template differs between revisions")
        old, before = measure(baseline, "baseline", work)
        (work / "run").rename(work / "previous")
        new, after = measure(candidate, "candidate", work)
        print(f"tokenizer v0.8.1 o200k_base: delta={after - before}")
        if (old, new) != (2, 1) or after >= before:
            sys.exit("Expected two copies to become one with fewer tokens")
