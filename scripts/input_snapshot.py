"""Export only committed Git inputs for the offline Codex measurements."""

from pathlib import Path
import subprocess
import tarfile


ROOT = Path(__file__).resolve().parents[1]


def snapshot(ref, tree):
    revision = subprocess.check_output(
        ["git", "rev-parse", "--verify", "--end-of-options", ref + "^{tree}"],
        cwd=ROOT, text=True,
    ).strip()
    tree.mkdir()
    archive = tree / "source.tar"
    subprocess.run(
        ["git", "archive", "--format=tar", "--output", str(archive), revision,
         "go.mod", "go.sum", "internal", "scripts", "web/static-dist"],
        cwd=ROOT, check=True,
    )
    with tarfile.open(archive) as source:
        source.extractall(tree, filter="data")
    archive.unlink()
    if (tree / "scripts/codex-cli-version.txt").read_text().strip() != "0.167.1":
        raise ValueError("Codex pin drift")
    return tree, revision
