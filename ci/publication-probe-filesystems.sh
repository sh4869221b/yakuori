#!/bin/sh
# Concurrent access, filesystem safety and separate-mount/unsupported-FS gates.
set -e
. ci/publication-probe-common.sh

run_required concurrent-process /evidence/names/concurrent-process \
  sh ci/run-test-binary.sh /evidence/test-binaries/localize.test internal/localize 15m "^TestPipelineConcurrentProcess$"
run_required filesystem-safety /evidence/names/filesystem-safety \
  sh ci/run-test-binary.sh /evidence/test-binaries/localize.test internal/localize 15m "^TestPipelineFilesystem$"
run_required no-clobber /evidence/names/no-clobber \
  sh ci/run-test-binary.sh /evidence/test-binaries/localize.test internal/localize 15m "^TestPipelineNoClobber$"

test "$(stat -f -c %T /tmp)" = tmpfs
echo "unsupported-filesystem lane: TMPDIR=/tmp GOTMPDIR=/tmp filesystem=tmpfs"
TMPDIR=/tmp GOTMPDIR=/tmp run_required precommit-refusal /evidence/names/precommit-refusal \
  sh ci/run-test-binary.sh /evidence/test-binaries/localize.test internal/localize 180s "^TestPipelineUnsupportedFilesystem$"
if TMPDIR=/tmp GOTMPDIR=/tmp \
  YAKUORI_PIPELINE_EVIDENCE="$YAKUORI_PIPELINE_EVIDENCE/unsupported-positive" \
  go test -count=1 -timeout 180s -tags pipelinefaults \
  ./internal/localize -run "^TestPipelinePublicationFailures$/^publish-rename-error$/^text$/^create$" -v \
  > /evidence/precommit-expected-red.log 2>&1; then
  cat /evidence/precommit-expected-red.log
  echo "qualified positive unexpectedly passed on tmpfs" >&2
  exit 1
else
  expected_red_exit=$?
fi
cat /evidence/precommit-expected-red.log
grep -Fq "error=localize prepare failed unsupported_filesystem=true" /evidence/precommit-expected-red.log
if grep -Eq "^[[:space:]]*--- (PASS|SKIP)" /evidence/precommit-expected-red.log; then
  echo "tmpfs positive reported PASS or SKIP" >&2
  exit 1
fi
echo "pipeline expected RED: exit=$expected_red_exit; typed prepare refusal; later fault stages not-run; not a fault PASS"
find "$YAKUORI_PIPELINE_EVIDENCE" -type f -printf "%p %s bytes\n" | sort

go test -c -o /evidence/publication.test ./research/publication
mkdir -p /tmp/publication-cwd /evidence/publication-cwd
(cd /tmp/publication-cwd && TMPDIR=/evidence GOTMPDIR=/evidence \
  /evidence/publication.test -test.count=1 -test.v)
(cd /evidence/publication-cwd && TMPDIR=/tmp GOTMPDIR=/tmp \
  /evidence/publication.test -test.count=1 -test.v)
TMPDIR=/evidence go test -count=1 -v ./internal/publication ./internal/artifact ./internal/cli
TMPDIR=/tmp GOTMPDIR=/tmp go test -count=1 -v ./internal/publication -run "^TestUnsupportedFilesystem$"
test -z "$(gofmt -l research/publication)"
go vet ./research/publication
go vet ./internal/publication
GOOS=linux GOARCH=arm64 go test -c -o /evidence/publication-arm64.test ./research/publication
GOOS=linux GOARCH=arm64 go test -c -o /evidence/product-publication-arm64.test ./internal/publication
