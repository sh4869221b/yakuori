#!/bin/sh
# Fault injection, offline inference, TM, CLI exit, and recovery gates.
set -e
. ci/publication-probe-common.sh

# Trace the selected CLI pipeline processes and their children.
# Keep this evidence separate from the ordinary pipeline lanes.
mkdir -p /evidence/offline95/observer /evidence/offline95/pipeline
strace --version > /evidence/offline95/environment.txt
python3 -c "import os; print(\"offline pipeline affinity:\", [min(os.sched_getaffinity(0))])" >> /evidence/offline95/environment.txt
printf "%s\n" TestOfflinePipelineMatrix/text-success TestOfflinePipelineMatrix/w3-success \
  TestOfflinePipelineMatrix/model-missing TestOfflinePipelineMatrix/model-mismatch \
  TestOfflinePipelineMatrix/cuda-unsupported TestOfflinePipelineMatrix/generation-error \
  TestOfflinePipelineMatrix/publication-error TestOfflinePipelineMatrix/cancel-recovery \
  TestOfflinePipelineCanaryDetection > /evidence/names/offline95
if YAKUORI_PULL_EVIDENCE=/evidence/offline95/observer \
  YAKUORI_PIPELINE_EVIDENCE=/evidence/offline95/pipeline \
  run_required offline95 /evidence/names/offline95 \
    python3 -c "import os,sys; os.sched_setaffinity(0, {min(os.sched_getaffinity(0))}); os.execvp(sys.argv[1], sys.argv[1:])" \
    go test -count=1 -timeout 15m -tags offlinesmoke,pipelinefaults ./internal/cli -run "^TestOfflinePipelineMatrix$|^TestOfflinePipelineCanaryDetection$" -json; then
  cp /evidence/offline95.log /evidence/offline95/test.jsonl
else
  cp /evidence/offline95.log /evidence/offline95/test.jsonl
  exit 1
fi

printf "%s\n" TestNativeContextTM/exact-reuse TestNativeContextTM/current-conditions \
  TestNativeContextTM/current-conditions/model-bytes TestNativeContextTM/current-conditions/generation-policy \
  TestNativeContextTM/current-conditions/template-renderer TestNativeContextTM/current-conditions/glossary \
  TestNativeContextTM/scope TestNativeContextTM/scope/game TestNativeContextTM/scope/artifact TestNativeContextTM/scope/snapshot \
  TestNativeContextTM/revalidation TestNativeContextTM/segmented TestNativeContextTMPrecommitFailure/generate \
  TestNativeContextTMPrecommitFailure/validate TestNativeContextTMPrecommitFailure/stage TestNativeContextTMRecovery > /evidence/names/native-context-tm
run_required native-context-tm /evidence/names/native-context-tm \
  sh ci/run-test-binary.sh /evidence/test-binaries/localize.test internal/localize 10m "^TestNativeContextTM(PrecommitFailure|Recovery)?$"

printf "%s\n" TestNativeDictionary TestNativeDictionary/exact-and-reference \
  TestNativeDictionary/reimport-and-dictionaryless TestNativeDictionary/scoped-prefer \
  TestNativeDictionary/conflicting-terms TestNativeDictionaryRevalidation \
  TestNativeDictionaryRevalidation/missing-protected-placeholder \
  TestNativeDictionaryRevalidation/missing-dictionary-protect \
  TestNativeDictionaryRevalidation/missing-dictionary-mandatory \
  TestNativeDictionaryRevalidation/changed-profile > /evidence/names/native-dictionary
run_required native-dictionary /evidence/names/native-dictionary \
  sh ci/run-test-binary.sh /evidence/test-binaries/localize.test internal/localize 10m "^TestNativeDictionary(Revalidation)?$"

printf "%s\n" TestGenericJSONContextTM/exact-reuse TestGenericJSONContextTM/unused-context \
  TestGenericJSONContextTM/speaker TestGenericJSONContextTM/scene TestGenericJSONContextTM/source-and-selection-identity \
  TestGenericJSONContextTM/source-and-selection-identity/game-namespace \
  TestGenericJSONContextTM/source-and-selection-identity/artifact-namespace \
  TestGenericJSONContextTM/source-and-selection-identity/format-schema \
  TestGenericJSONContextTM/source-and-selection-identity/selection-version TestGenericJSONContextTM/revalidate-current-unit \
  TestGenericJSONContextTMPrecommitFailure/generate TestGenericJSONContextTMPrecommitFailure/validate \
  TestGenericJSONContextTMPrecommitFailure/stage TestGenericJSONContextTMRecovery > /evidence/names/generic-json-context-tm
run_required generic-json-context-tm /evidence/names/generic-json-context-tm \
  sh ci/run-test-binary.sh /evidence/test-binaries/localize.test internal/localize 10m "^TestGenericJSONContextTM(PrecommitFailure|Recovery)?$"

printf "%s\n" TestPipelineStdoutBoundaries/normal TestPipelineStdoutBoundaries/cancel-before TestPipelineStdoutBoundaries/cancel-after > /evidence/names/stdout-boundaries
printf "%s\n" TestPipelineCLIStdoutExit/normal TestPipelineCLIStdoutExit/short TestPipelineCLIStdoutExit/partial TestPipelineCLIStdoutExit/epipe TestPipelineCLIStdoutExit/diagnostic > /evidence/names/cli-stdout-exit
run_required stdout-boundaries /evidence/names/stdout-boundaries \
  sh ci/run-test-binary.sh /evidence/test-binaries/localize.test internal/localize 10m "^TestPipelineStdoutBoundaries$"
run_required cli-stdout-exit /evidence/names/cli-stdout-exit \
  sh ci/run-test-binary.sh /evidence/test-binaries/cli.test internal/cli 10m "^TestPipelineCLIStdoutExit$"
run_required bridge /evidence/names/bridge \
  sh ci/run-test-binary.sh /evidence/test-binaries/publication.test internal/publication 10m "^TestPipelineFaultBridge$"
run_required fixture-inputs /evidence/names/fixture-inputs \
  sh ci/run-test-binary.sh /evidence/test-binaries/localize.test internal/localize 10m "^TestPipelineFixtureInputs$"
run_required fixture /evidence/names/fixture \
  sh ci/run-test-binary.sh /evidence/test-binaries/localize.test internal/localize 10m "^TestPipelineFixture$"
run_required boundaries /evidence/names/boundaries \
  sh ci/run-test-binary.sh /evidence/test-binaries/localize.test internal/localize 10m "^TestPipelineHarnessBoundaries$"
run_required state /evidence/names/state \
  sh ci/run-test-binary.sh /evidence/test-binaries/localize.test internal/localize 10m "^TestPipelineHarnessState$"
run_required barrier /evidence/names/barrier \
  sh ci/run-test-binary.sh /evidence/test-binaries/localize.test internal/localize 10m "^TestPipelineHarnessBarrier$"
run_required guards /evidence/names/guards \
  sh ci/run-test-binary.sh /evidence/test-binaries/localize.test internal/localize 10m "^TestPipelineHarnessGuards$"
run_required fault /evidence/names/fault \
  sh ci/run-test-binary.sh /evidence/test-binaries/localize.test internal/localize 10m "^TestPipelineHarnessFault$"
run_required cli /evidence/names/cli \
  sh ci/run-test-binary.sh /evidence/test-binaries/cli.test internal/cli 10m "^TestPipelineHarnessCLI$"
# Each new root is required separately; the signal child is not a lane.
run_required precommit-contract /evidence/names/precommit-contract \
  sh ci/run-test-binary.sh /evidence/test-binaries/localize.test internal/localize 10m "^TestPipelinePrecommitContract$"
run_required precommit-inference /evidence/names/precommit-inference \
  sh ci/run-test-binary.sh /evidence/test-binaries/localize.test internal/localize 10m "^TestPipelinePrecommitInference$"
run_required precommit-segmented /evidence/names/precommit-segmented \
  sh ci/run-test-binary.sh /evidence/test-binaries/localize.test internal/localize 10m "^TestPipelinePrecommitSegmented$"
run_required precommit-final /evidence/names/precommit-final \
  sh ci/run-test-binary.sh /evidence/test-binaries/localize.test internal/localize 10m "^TestPipelinePrecommitFinal$"
run_required precommit-cli /evidence/names/precommit-cli \
  sh ci/run-test-binary.sh /evidence/test-binaries/cli.test internal/cli 10m "^TestPipelinePrecommitCLI$"
YAKUORI_SIGNAL_STATE=/evidence/pipeline-evidence/precommit-signals-state.json \
  run_required precommit-signals /evidence/names/precommit-signals \
  sh ci/run-test-binary.sh /evidence/test-binaries/cli.test internal/cli 10m "^TestPipelinePrecommitSignals$"

run_required process-recovery /evidence/names/process-recovery \
  sh ci/run-test-binary.sh /evidence/test-binaries/localize.test internal/localize 15m "^TestPipelineProcessRecovery$"
run_required cli-process-recovery /evidence/names/cli-process-recovery \
  sh ci/run-test-binary.sh /evidence/test-binaries/cli.test internal/cli 15m "^TestPipelineCLIProcessRecovery$"

run_required commit-state /evidence/names/commit-state \
  sh ci/run-test-binary.sh /evidence/test-binaries/localize.test internal/localize 10m "^TestPipelineCommitPublicationState$"
run_required tm-core /evidence/names/tm-core \
  sh ci/run-test-binary.sh /evidence/test-binaries/tm.test internal/tm 10m "^TestPipelineTMCommitHooksCore$"
run_required tm-transactions /evidence/names/tm-transactions \
  sh ci/run-test-binary.sh /evidence/test-binaries/localize.test internal/localize 10m "^TestPipelineTMTransactionFailures$"
run_required tm-cancellation /evidence/names/tm-cancellation \
  sh ci/run-test-binary.sh /evidence/test-binaries/localize.test internal/localize 10m "^TestPipelineTMCommitCancellation$"
run_required publication-failures /evidence/names/publication-failures \
  sh ci/run-test-binary.sh /evidence/test-binaries/localize.test internal/localize 15m "^TestPipelinePublicationFailures$"
run_required cli-publication-exit /evidence/names/cli-publication-exit \
  sh ci/run-test-binary.sh /evidence/test-binaries/cli.test internal/cli 15m "^TestPipelineCLIPublicationExit$"
run_required failure-rerun /evidence/names/failure-rerun \
  sh ci/run-test-binary.sh /evidence/test-binaries/localize.test internal/localize 15m "^TestPipelineFailureRerunAndTMRevalidation$"
