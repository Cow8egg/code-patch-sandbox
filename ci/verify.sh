#!/usr/bin/env bash
# Usage: bash ci/verify.sh on a disposable Linux x86_64 worker.
set -euo pipefail
umask 077
scratch=$(mktemp -d)
trap 'rm -rf -- "$scratch"' EXIT
[[ $(uname -sm) == 'Linux x86_64' ]]
curl -fsSL --max-time 180 --retry 2 https://go.dev/dl/go1.27.5.linux-amd64.tar.gz -o "$scratch/go.tgz"
echo "174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91  $scratch/go.tgz" | sha256sum -c -
tar -C "$scratch" -xzf "$scratch/go.tgz"
export GOROOT="$scratch/go" PATH="$scratch/go/bin:$PATH"
python3 -m venv "$scratch/qa"
source "$scratch/qa/bin/activate"
python3 -m pip install --require-hashes -r ci/requirements.txt
python3 -m compileall -q ci cloud
black --check cloud ci
flake8 --max-line-length=105 cloud ci
mypy --check-untyped-defs --cache-dir=/dev/null cloud ci
bash run verify
