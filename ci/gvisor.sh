#!/usr/bin/env bash
# Usage: bash ci/gvisor.sh node KIND_NODE   add gVisor to a disposable kind node
#        bash ci/gvisor.sh docker           add gVisor to Docker on a disposable CI machine
set -euo pipefail
umask 022
mode=${1:-}
[[ "$mode" == docker || ("$mode" == node && "${2:-}" == patch-*) ]] || { sed -n 2,3p "$0" >&2; exit 2; }
if [[ "$mode" == docker && ( -z ${CI:-} || $(uname -s) != Linux ) ]]; then
  echo 'This changes the Docker engine. It only runs on a disposable Linux CI machine.' >&2
  exit 2
fi
scratch=$(mktemp -d)
trap 'rm -rf -- "$scratch"' EXIT
release=20261214
case "$(docker version --format '{{.Server.Arch}}')" in
  arm64) arch=aarch64; sum=0afc778f8fb97022db7de6f8cabff82c2d9e588b3630126634f2b2e0c3f3e97dc76994ee015fad0a3d611386ea445e9fdb4d84dafca63528c29abbd1fcb6f09d ;;
  amd64) arch=x86_64; sum=d35b77097cb495e00b506532a66fd0459563cf20aee32df660eed4c51da48f4f39af2551b30cdca0d4e68c51c421ea78a92da22d6e6d4655d756887df9298181 ;;
  *) echo 'No pinned gVisor build for this architecture.' >&2; exit 2 ;;
esac
curl -fsSL --max-time 300 --retry 2 "https://storage.googleapis.com/gvisor/releases/release/$release/$arch/gvisor.tar.bz2" -o "$scratch/gvisor.tar.bz2"
if command -v sha512sum >/dev/null; then sha512sum -c - <<<"$sum  $scratch/gvisor.tar.bz2"; else shasum -a 512 -c - <<<"$sum  $scratch/gvisor.tar.bz2"; fi
mkdir "$scratch/bin"
tar -xjf "$scratch/gvisor.tar.bz2" -C "$scratch/bin"
if [[ "$mode" == docker ]]; then
  sudo cp -R "$scratch/bin/." /usr/local/bin/
  sudo /usr/local/bin/runsc install
  sudo systemctl restart docker
  docker info --format '{{json .Runtimes}}' | grep -q runsc
  exit
fi
docker cp -q "$scratch/bin/." "$2:/usr/local/bin/"
docker exec "$2" chown -R root:root /usr/local/bin
# ci/kind-gvisor.yaml already registered the handler, so containerd needs no restart.
kubectl apply -f - <<'YAML'
apiVersion: node.k8s.io/v1
kind: RuntimeClass
metadata:
  name: gvisor
handler: runsc
YAML
