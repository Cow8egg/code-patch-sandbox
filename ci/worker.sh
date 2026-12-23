#!/usr/bin/env bash
# Usage: bash ci/worker.sh [checkout]
# Runs the Linux supervisor tests as process 1 of a locked-down container.
set -euo pipefail
umask 077
cd "${1:-$(dirname "$0")/..}"
tmp=$(mktemp -d)
tag="review-local:worker-test-$(od -An -N6 -tx1 /dev/urandom | tr -d ' ')"
built=''
finish() {
  result=$?
  if [[ -n "$built" ]]; then docker image rm "$tag" >/dev/null || result=1; fi
  rm -rf -- "$tmp"
  exit "$result"
}
trap finish EXIT
arch=$(docker version --format '{{.Server.Arch}}')
GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go test -c -o "$tmp/worker" ./worker
printf 'FROM scratch\nCOPY --chmod=0555 worker /worker.test\nENTRYPOINT ["/worker.test"]\n' >"$tmp/Dockerfile"
docker build -q --network=none --provenance=false -t "$tag" "$tmp" >/dev/null
built=1
docker run --rm --pull=never --network=none --ipc=none --cap-drop=ALL --read-only \
  --security-opt=no-new-privileges --user=65532:65532 --cpus=1 --memory=128m --memory-swap=128m --pids-limit=128 \
  --tmpfs /tmp:rw,nosuid,nodev,noexec,size=8m,mode=1777 "$tag" -test.v -test.run '^TestLinux' >"$tmp/log" 2>&1 || { cat "$tmp/log"; exit 1; }
if grep -q -- '--- SKIP' "$tmp/log" || [[ $(grep -c -- '--- PASS: TestLinux' "$tmp/log") -ne 5 ]]; then
  cat "$tmp/log"
  echo 'A supervisor test did not run.' >&2
  exit 1
fi
echo 'Supervisor tests passed as process 1 of a locked-down container.'
