#!/usr/bin/env bash
# Host entry point for the existing isolated, non-root publication CI lane.
set -euo pipefail
if [ "$#" -lt 1 ] || [ "$#" -gt 2 ]; then
  echo "usage: bash ci/run-publication-probes.sh EVIDENCE_DIR [all|faults|filesystems]" >&2
  exit 2
fi
scope=${2:-all}
case "$scope" in all|faults|filesystems) ;; *) echo "unknown probe scope: $scope" >&2; exit 2 ;; esac
if [ "$(id -u)" -eq 0 ]; then
  echo "publication probes require a non-root host user" >&2
  exit 1
fi
mkdir -p "$1"
evidence=$(cd "$1" && pwd -P)
if [ -n "$(ls -A "$evidence")" ]; then
  echo "evidence directory must be empty: $evidence" >&2
  exit 2
fi
cd "$(dirname "$0")/.."
mkdir -p "$evidence" "$evidence/tmp" \
  "$evidence/cache" "$evidence/gopath/pkg" \
  "$evidence/pipeline-evidence"
findmnt -T "$evidence" -o TARGET,FSTYPE,OPTIONS
findmnt -T "$evidence/tmp" -o TARGET,FSTYPE,OPTIONS
test -w "$evidence/tmp"
image_env=$(docker run --rm --network none yakuori-publication-probe go env -json GOPATH GOCACHE)
image_gopath=$(printf '%s\n' "$image_env" | python3 -c 'import json,sys; print(json.load(sys.stdin)["GOPATH"])')
image_gocache=$(printf '%s\n' "$image_env" | python3 -c 'import json,sys; print(json.load(sys.stdin)["GOCACHE"])')
cache_container=$(docker create yakuori-publication-probe)
trap 'docker rm "$cache_container"' EXIT
docker cp "$cache_container:$image_gopath/pkg/." - | tar -xf - -C "$evidence/gopath/pkg"
docker cp "$cache_container:$image_gocache/." - | tar -xf - -C "$evidence/cache"
docker rm "$cache_container"
trap - EXIT
docker run --rm --init --network none --user "$(id -u):$(id -g)" \
  --tmpfs /tmp:rw,exec,mode=1777 \
  -v "$PWD:/src:ro" -v "$evidence:/evidence" \
  -e GOCACHE=/evidence/cache -e GOPATH=/evidence/gopath \
  -e TMPDIR=/evidence/tmp -e GOTMPDIR=/evidence/tmp \
  -e YAKUORI_PIPELINE_EVIDENCE=/evidence/pipeline-evidence \
  yakuori-publication-probe sh ci/publication-probes.sh "$scope"
