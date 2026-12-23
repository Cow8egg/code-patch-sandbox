"""Run from the root with python3 ci/mutations.py. No network or Docker needed."""

from pathlib import Path
import shutil
import subprocess
import tempfile

cases = [
    ("policy.go", "if c.Limits != t.Limits", "if false", "TestProtectedBeforeLaunch"),
    (
        "policy.go",
        "if e.Path != shipping.Path || !strings.HasPrefix",
        "if e.Path == shipping.Path && !strings.HasPrefix",
        "TestProtectedBeforeLaunch",
    ),
    (
        "inspect.go",
        "!strings.HasPrefix(file, allowed+",
        "false && !strings.HasPrefix(file, allowed+",
        "TestScopeAndImports",
    ),
    ("review.go", '5000, "FREE"', '5000, "4.90"', "TestHostOracle"),
    ("review.go", "if !s.Clean", "if false", "TestBadEvidence"),
    ("review.go", "if s.Data.Hash !=", "if false && s.Data.Hash !=", "TestBadEvidence"),
    ("runtime.go", "--network=none", "--network=bridge", "TestRuntimeGuards"),
    (
        "runtime.go",
        '"automountServiceAccountToken": false',
        '"automountServiceAccountToken": true',
        "TestRuntimeGuards",
    ),
    (
        "internal/shipping/shipping.go",
        "os.Mkdir(root",
        "os.MkdirAll(root",
        "TestFreshCheckout",
    ),
    (
        "worker/serve.go",
        "if !used.CompareAndSwap",
        "if false && !used.CompareAndSwap",
        "TestSingleUseSession",
    ),
]


def run_mutations():
    """Reject setup failures, missing test discovery and surviving mutants."""
    with tempfile.TemporaryDirectory() as root:
        dest = Path(root)
        for file in [*Path(".").glob("*.go"), Path("go.mod"), Path("index.html")]:
            shutil.copy(file, dest)
        for directory in ["worker", "internal"]:
            shutil.copytree(directory, dest / directory)
        for filename, original, changed, test in cases:
            path = dest / filename
            source = path.read_text()
            if source.count(original) != 1:
                raise RuntimeError(f"mutation anchor changed in {filename}: {original}")
            path.write_text(source.replace(original, changed))
            result = subprocess.run(
                ["go", "test", "./...", "-count=1", "-run", "^" + test + "$"],
                cwd=root,
                capture_output=True,
                timeout=120,
                text=True,
            )
            if result.returncode == 0 or f"--- FAIL: {test}" not in result.stdout:
                raise RuntimeError(
                    f"mutant survived or did not build: {filename} {test}"
                )
            print(f"Detected {filename} · {test}")
            path.write_text(source)
    subprocess.run(["go", "test", "-count=1", "./..."], timeout=120, check=True)


if __name__ == "__main__":
    run_mutations()
