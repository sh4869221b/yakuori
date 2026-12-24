#!/bin/sh
# Container entry point (normally called by run-publication-probes.sh).
set -e
scope=${1:-all}
case "$scope" in all|faults|filesystems) ;; *) echo "unknown probe scope: $scope" >&2; exit 2 ;; esac
test "$(id -u)" != 0
uname -sr
go version
stat -f -c "host filesystem: %T %t" /evidence
case "$(stat -f -c %t /evidence/tmp)" in
  ef53|9123683e) ;;
  *) echo "qualified lane requires ext4/Btrfs" >&2; exit 1 ;;
esac
test -w /evidence/tmp
test -w "$YAKUORI_PIPELINE_EVIDENCE"
echo "qualified TMPDIR=$(stat -f -c %T /evidence/tmp) GOTMPDIR=/evidence/tmp"

sh ci/publication-probe-names.sh /evidence/names
# Compile once per build-tag set; run every selected test anew.
mkdir -p /evidence/test-binaries
go test -c -tags pipelinefaults -o /evidence/test-binaries/ \
  ./internal/localize ./internal/publication ./internal/cli ./internal/tm

case "$scope" in
  all|faults) sh ci/publication-probe-faults.sh ;;
esac
case "$scope" in
  all|filesystems) sh ci/publication-probe-filesystems.sh ;;
esac
