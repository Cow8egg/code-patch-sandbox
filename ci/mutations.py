"""Remove one guarantee at a time and require the matching test to notice.

python3 ci/mutations.py            unit tests, no Docker
python3 ci/mutations.py --sandbox  supervisor and live hostile patches, needs Docker
"""

from concurrent.futures import ThreadPoolExecutor
import json
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

CASES = json.loads(Path("ci/mutations.json").read_text())


def copy_tree(dest):
    """Copy the sources without reports, caches or Git data."""
    skip = shutil.ignore_patterns(".git", ".review", ".cache", "__pycache__")
    shutil.copytree(".", dest, ignore=skip)


def mutate(dest, case):
    path = dest / case["file"]
    source = path.read_text()
    if source.count(case["original"]) != 1:
        raise RuntimeError(f"mutation anchor changed: {case}")
    path.write_text(source.replace(case["original"], case["replacement"]))


def unit_command(case):
    package = "./" + str(Path(case["file"]).parent)
    return ["go", "test", "-count=1", "-run", f"^{case['target']}$", package]


def sandbox_command(case):
    if case["target"].startswith("Test"):
        return ["bash", "ci/worker.sh"]
    return ["bash", "run", "demo", "containment", "-case", case["target"]]


def survived(case):
    """Return an explanation unless the intended check failed for the intended reason."""
    command = sandbox_command(case) if "proof" in case else unit_command(case)
    proof = case.get("proof", f"--- FAIL: {case['target']}")
    with tempfile.TemporaryDirectory() as root:
        dest = Path(root) / "copy"
        copy_tree(dest)
        mutate(dest, case)
        result = subprocess.run(
            command, cwd=dest, capture_output=True, timeout=400, text=True
        )
    output = result.stdout + result.stderr
    if result.returncode == 0 or proof not in output:
        return f"NOT CAUGHT {case}\n{output[-2000:]}"
    print(f"caught  {case['file']} · {case['target']} · {proof}", flush=True)
    return None


def main():
    live = sys.argv[1:] == ["--sandbox"]
    if sys.argv[1:] and not live:
        sys.exit(__doc__)
    cases = CASES["sandbox" if live else "unit"]
    with ThreadPoolExecutor(3 if live else 4) as pool:
        failures = [text for text in pool.map(survived, cases) if text]
    if failures:
        sys.exit("\n".join(failures))
    if not live:
        subprocess.run(["go", "test", "-count=1", "./..."], timeout=300, check=True)
    print(f"{len(cases)} of {len(cases)} weakened copies were caught")


if __name__ == "__main__":
    main()
