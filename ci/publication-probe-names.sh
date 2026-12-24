#!/bin/sh
# Frozen expected test names: these axes are independent of Go declarations
# and observed logs. This can also be run without Docker or Go.
set -eu
if [ "$#" -ne 1 ]; then
  echo "usage: sh ci/publication-probe-names.sh NAMES_DIR" >&2
  exit 2
fi
mkdir -p "$1"
cd "$1"
printf "%s\n" "TestPipelineFaultBridge/close-error" "TestPipelineFaultBridge/delegates" > ./bridge
printf "%s\n" "TestPipelineFixtureInputs/reject-authored-mismatch/text" "TestPipelineFixtureInputs/reject-authored-mismatch/w3" "TestPipelineFixtureInputs/valid/text" "TestPipelineFixtureInputs/valid/w3" > ./fixture-inputs
printf "%s\n" "TestPipelineFixture/invalid-candidate/text" "TestPipelineFixture/invalid-candidate/w3" "TestPipelineFixture/repeat/stdout-text" "TestPipelineFixture/repeat/text" "TestPipelineFixture/repeat/w3" "TestPipelineFixture/rerun/create-refuses-existing" "TestPipelineFixture/rerun/replace-same-target" "TestPipelineFixture/rerun/text-in-place" "TestPipelineFixture/rerun/w3-in-place-ja-header" "TestPipelineFixture/stdout/text" "TestPipelineFixture/text/create" "TestPipelineFixture/text/in-place" "TestPipelineFixture/text/replace-absent" "TestPipelineFixture/text/replace-existing" "TestPipelineFixture/w3/create" "TestPipelineFixture/w3/in-place" "TestPipelineFixture/w3/replace-absent" "TestPipelineFixture/w3/replace-existing" > ./fixture
printf "%s\n" "TestPipelineHarnessBoundaries/reject-invalid-observation/missing-stage-write" "TestPipelineHarnessBoundaries/reject-invalid-observation/observe-after-before-commit" "TestPipelineHarnessBoundaries/reject-invalid-observation/publish-before-commit" "TestPipelineHarnessBoundaries/reject-invalid-observation/stdout-boundary-on-file" "TestPipelineHarnessBoundaries/valid/file-replace-existing/text" "TestPipelineHarnessBoundaries/valid/file-replace-existing/w3" "TestPipelineHarnessBoundaries/valid/stdout/text" > ./boundaries
printf "%s\n" "TestPipelineHarnessState/reject-invalid-observation/ambiguous-commit-is-unknown" "TestPipelineHarnessState/reject-invalid-observation/certainty-from-flag" "TestPipelineHarnessState/reject-invalid-observation/d0-wrong-row" "TestPipelineHarnessState/reject-invalid-observation/d1-wrong-row" "TestPipelineHarnessState/reject-invalid-observation/historical-precommit-rows-cannot-prove-rollback" "TestPipelineHarnessState/reject-invalid-observation/record-close-missing-with-prose-basis" "TestPipelineHarnessState/reject-invalid-observation/record-existing-output-hash" "TestPipelineHarnessState/reject-invalid-observation/record-installed-misread" "TestPipelineHarnessState/reject-invalid-observation/record-source-dev" "TestPipelineHarnessState/reject-invalid-observation/record-source-hash" "TestPipelineHarnessState/reject-invalid-observation/record-source-inode" "TestPipelineHarnessState/reject-invalid-observation/record-source-mode" "TestPipelineHarnessState/reject-invalid-observation/record-source-mount" "TestPipelineHarnessState/reject-invalid-observation/record-source-nlink" "TestPipelineHarnessState/reject-invalid-observation/record-source-path" "TestPipelineHarnessState/reject-invalid-observation/record-source-size" "TestPipelineHarnessState/reject-invalid-observation/record-stage-hash" "TestPipelineHarnessState/reject-invalid-observation/record-stage-inode" "TestPipelineHarnessState/reject-invalid-observation/record-stage-mode" "TestPipelineHarnessState/reject-invalid-observation/record-stage-mount" "TestPipelineHarnessState/reject-invalid-observation/record-stage-nlink" "TestPipelineHarnessState/reject-invalid-observation/record-stage-size" "TestPipelineHarnessState/reject-invalid-observation/stage-missing" "TestPipelineHarnessState/valid/file-replace-existing/text" "TestPipelineHarnessState/valid/file-replace-existing/w3" "TestPipelineHarnessState/valid/stdout/text" > ./state
printf "%s\n" "TestPipelineHarnessBarrier" > ./barrier
printf "%s\n" "TestPipelineHarnessGuards/cleanup-rescue" "TestPipelineHarnessGuards/early-return" "TestPipelineHarnessGuards/healthy-positive-control" "TestPipelineHarnessGuards/malformed-input" "TestPipelineHarnessGuards/timeout-explicit-cancel" "TestPipelineHarnessGuards/uninjected" "TestPipelineHarnessGuards/unreached" "TestPipelineHarnessGuards/unreaped" "TestPipelineHarnessGuards/wrong-boundary" > ./guards
printf "%s\n" "TestPipelineHarnessFault/cleanup-rescue" "TestPipelineHarnessFault/normal-counterpart/text" "TestPipelineHarnessFault/normal-counterpart/w3" "TestPipelineHarnessFault/process/cancel/text" "TestPipelineHarnessFault/process/error/text" "TestPipelineHarnessFault/process/error/w3" "TestPipelineHarnessFault/stage-close/text" "TestPipelineHarnessFault/stage-close/w3" > ./fault
printf "%s\n" "TestPipelineHarnessCLI/localize-close-error" "TestPipelineHarnessCLI/localize-diagnostic-writer-error" "TestPipelineHarnessCLI/translate-text-stdout" > ./cli
# Actual nested t.Run parents, not every slash prefix of a leaf.
printf "%s\n" TestPipelineFixtureInputs/valid \
  TestPipelineFixtureInputs/reject-authored-mismatch >> ./fixture-inputs
printf "%s\n" TestPipelineHarnessBoundaries/valid \
  TestPipelineHarnessBoundaries/reject-invalid-observation >> ./boundaries
printf "%s\n" TestPipelineHarnessState/valid \
  TestPipelineHarnessState/reject-invalid-observation >> ./state
# Freeze #69 terminal names from the accepted P/Q axes, never logs.
for lane in contract inference segmented final cli signals; do
  : >"./precommit-$lane"
done
printf "%s\n" TestPipelinePrecommitContract/normal-controls \
  TestPipelinePrecommitContract/precommit-preserved \
  TestPipelinePrecommitContract/reject >> ./precommit-contract
for row in text w3 stdout; do
  printf "%s\n" "TestPipelinePrecommitContract/normal-controls/$row" >> ./precommit-contract
done
for row in create replace-absent replace-existing in-place; do
  printf "%s\n" "TestPipelinePrecommitContract/precommit-preserved/$row" >> ./precommit-contract
done
for row in d0 output-present backup-present source-identity phase cause exit rerun \
  extra-generate early-close unreached wrong-occurrence uninjected stage-order; do
  printf "%s\n" "TestPipelinePrecommitContract/reject/$row" >> ./precommit-contract
done
for backend in cpu cuda; do
  for surface in text-file-replace-existing w3-file-replace-existing text-stdout-none; do
    for row in happy builder-error builder-cancel count-error count-cancel \
      effective-equal effective-plus-one policy-over-limit foreign-request \
      partial-plus-error max-tokens context-limit timeout-finish canceled-finish \
      decode-error invalid-output unknown-finish prompt-count-mismatch deadline \
      cancel-after-stop core-deadline; do
      printf "%s\n" "TestPipelinePrecommitInference/$backend-$surface-$row" >> ./precommit-inference
    done
  done
  for row in builder-error builder-cancel count-error count-cancel effective-plus-one; do
    for prefix in later all-hit-later; do
      printf "%s\n" "TestPipelinePrecommitInference/$backend-w3-file-replace-existing-$prefix-$row" >> ./precommit-inference
    done
  done
  for row in multiunit-first multiunit-middle multiunit-last multiunit-hit-middle; do
    printf "%s\n" "TestPipelinePrecommitInference/$backend-w3-file-replace-existing-$row" >> ./precommit-inference
  done
  for kind in text w3; do
    for mode in create replace-absent inplace; do
      for row in builder-error partial-plus-error; do
        printf "%s\n" "TestPipelinePrecommitInference/$backend-$kind-file-$mode-$row" >> ./precommit-inference
      done
    done
  done
  for surface in file-replace-existing stdout-none; do
    for row in happy all-admission second-partial second-max second-unknown \
      second-decode second-count-mismatch second-cancel second-deadline \
      protected-token-invalid parent-validation-invalid; do
      printf "%s\n" "TestPipelinePrecommitSegmented/$backend-text-$surface-$row" >> ./precommit-segmented
    done
  done
  for mode in create replace-absent inplace; do
    printf "%s\n" "TestPipelinePrecommitSegmented/$backend-text-file-$mode-second-partial" >> ./precommit-segmented
  done
  for kind in text w3; do
    for row in happy create-collision write-zero-error write-prefix-error sync-error \
      close-error cancel-write cancel-sync cancel-close observe-read-error \
      cancel-observe-read cancel-observe-after cancel-compare-after; do
      printf "%s\n" "TestPipelinePrecommitFinal/$backend-$kind-file-replace-existing-$row" >> ./precommit-final
    done
    for mode in create replace-absent inplace; do
      for row in sync-error cancel-compare-after; do
        printf "%s\n" "TestPipelinePrecommitFinal/$backend-$kind-file-$mode-$row" >> ./precommit-final
      done
    done
  done
  for row in happy observe-read-error cancel-observe-read cancel-observe-after; do
    printf "%s\n" "TestPipelinePrecommitFinal/$backend-text-stdout-none-$row" >> ./precommit-final
  done
  for row in missing-empty-id duplicate-id unknown-id foreign-artifact-bytes \
    string-order-only key-order-only key-reassigned foreign-session-manifest foreign-artifact-manifest; do
    printf "%s\n" "TestPipelinePrecommitFinal/$backend-w3-file-replace-existing-$row" >> ./precommit-final
  done
  backend_rows=
  if [ "$backend" = cuda ]; then
    backend_rows="unsupported residency-vram-decline"
  fi
  for surface in text-file-replace-existing text-stdout-none w3-file-replace-existing; do
    for row in happy open-error info-error profile-request-error body-request-error \
      count-error partial-plus-error open-cancel info-cancel profile-request-cancel \
      model-unselected model-missing model-mismatch $backend_rows; do
      for entry in dispatch execute-cause; do
        printf "%s\n" "TestPipelinePrecommitCLI/$backend-$surface-$row-$entry" >> ./precommit-cli
      done
    done
  done
  for surface in text-translate-stdout text-file-replace-existing w3-file-replace-existing; do
    for row in sigint sigterm context-cancel caller-deadline request-deadline; do
      printf "%s\n" "TestPipelinePrecommitSignals/$backend-$surface-$row" >> ./precommit-signals
    done
  done
  for kind in text w3; do
    for mode in create replace-absent in-place; do
      printf "%s\n" "TestPipelinePrecommitSignals/$backend-$kind-file-$mode-sigterm" >> ./precommit-signals
    done
  done
done
for row in early-close-negative rescue-negative; do
  printf "%s\n" "TestPipelinePrecommitSignals/$row" >> ./precommit-signals
done
printf "%s\n" TestPipelineUnsupportedFilesystem > ./precommit-refusal

printf "%s\n" TestPipelineProcessRecovery > ./process-recovery
for boundary in generate.before generate.after stage.write.before stage.write.after \
  stage.sync.before stage.sync.after stage.close.before observe.entry.writer-closed \
  observe.after compare-final.after tm-commit.before sql-commit.before sql-commit.after tm-commit.after \
  w3/sql-commit.before w3/sql-commit.after commit-reader-lock publication publication-conflict publication-invalid; do
  printf "%s\n" "TestPipelineProcessRecovery/$boundary" >> ./process-recovery
done
for mode in create replace-absent replace-existing in-place; do
  for boundary in publish-rename.before publish-rename.after; do
    printf "%s\n" "TestPipelineProcessRecovery/publication/$mode/$boundary" >> ./process-recovery
  done
done
for boundary in backup-rename.before backup-rename.after; do
  printf "%s\n" "TestPipelineProcessRecovery/publication/in-place/$boundary" >> ./process-recovery
done
printf "%s\n" TestPipelineProcessRecovery/publication/in-place-same/publish-rename.after >> ./process-recovery
for row in missing-record corrupt-record stage-mismatch; do
  printf "%s\n" "TestPipelineProcessRecovery/publication-invalid/$row" >> ./process-recovery
done
printf "%s\n" TestPipelineCLIProcessRecovery \
  TestPipelineCLIProcessRecovery/before-commit TestPipelineCLIProcessRecovery/before-write \
  TestPipelineCLIProcessRecovery/partial-write > ./cli-process-recovery

# #70 expectations are literal axes, independent of Go declarations
# and observed logs. Include real parents as well as every leaf.
printf "%s\n" TestPipelineCommitPublicationState/valid \
  TestPipelineCommitPublicationState/valid/postwait \
  TestPipelineCommitPublicationState/reject \
  TestPipelineCommitPublicationState/reject/strict-record-decode \
  > ./commit-state
for field in duplicate missing unknown case-folded null trailing truncated; do
  printf "%s\n" "TestPipelineCommitPublicationState/reject/strict-record-decode/$field" >> ./commit-state
done
for row in prepared restored source-backed-up external-source published published-stale; do
  modes="create replace-absent replace-existing in-place"
  case "$row" in
    restored|source-backed-up|external-source) modes=in-place ;;
  esac
  for kind in text w3; do
    for mode in $modes; do
      printf "%s\n" "TestPipelineCommitPublicationState/valid/$row/$kind/$mode" >> ./commit-state
    done
    printf "%s\n" "TestPipelineCommitPublicationState/valid/postwait/$row/$kind" >> ./commit-state
    for field in healthy stale-file stale-rows stale-record stale-installed; do
      printf "%s\n" "TestPipelineCommitPublicationState/valid/postwait/$row/$kind/$field" >> ./commit-state
    done
    prefix="TestPipelineCommitPublicationState/reject/$row/$kind"
    printf "%s\n" "$prefix" >> ./commit-state
    for field in missing-record stale-decoded-record installed-bit missing-close \
      missing-close-fd missing-install-completion missing-phase-close missing-phase-install \
      wrong-physical-target trimmed-target record-schema record-run-id record-mode \
      record-phase record-operation record-output-path record-output-basename \
      record-existing-absent same-bytes-different-inode prose-only-incomplete; do
      printf "%s\n" "$prefix/$field" >> ./commit-state
    done
    for role in source stage existing-output source-parent output-parent; do
      for field in dev inode mount identity-size mode nlink; do
        printf "%s\n" "$prefix/record-$role-$field" >> ./commit-state
      done
    done
    for role in source stage existing-output; do
      for field in path basename size hash; do
        printf "%s\n" "$prefix/record-$role-$field" >> ./commit-state
      done
    done
    case "$row" in
      restored|source-backed-up|external-source)
        printf "%s\n" "$prefix/record-backup-path" "$prefix/record-backup-basename" >> ./commit-state ;;
    esac
    for field in schema source profile text; do
      printf "%s\n" "$prefix/sentinel-$field" >> ./commit-state
    done
  done
done
printf "%s\n" TestPipelineTMCommitHooksCore \
  TestPipelineTMCommitHooksCore/before-cancel \
  TestPipelineTMCommitHooksCore/after-cancel > ./tm-core
: > ./tm-transactions
for row in success writer-deadline reader-commit-deadline row-abort row-rollback \
  rollback-cleanup conflict-miss conflict-valid-changed conflict-valid-removed \
  conflict-invalid-changed conflict-invalid-removed; do
  prefix="TestPipelineTMTransactionFailures/$row"
  printf "%s\n" "$prefix" >> ./tm-transactions
  for kind in text w3; do
    printf "%s\n" "$prefix/$kind" >> ./tm-transactions
    for mode in create replace-absent replace-existing in-place; do
      printf "%s\n" "$prefix/$kind/$mode" >> ./tm-transactions
    done
  done
done
: > ./tm-cancellation
for row in after-stage before-sql-commit after-sql-commit publish-entry; do
  prefix="TestPipelineTMCommitCancellation/$row"
  printf "%s\n" "$prefix" >> ./tm-cancellation
  for kind in text w3; do
    printf "%s\n" "$prefix/$kind" >> ./tm-cancellation
    for mode in create replace-absent replace-existing in-place; do
      printf "%s\n" "$prefix/$kind/$mode" >> ./tm-cancellation
    done
  done
done
: > ./publication-failures
for row in healthy \
  prepared-write-error prepared-write-cancel-before prepared-write-cancel-after prepared-write-short-write \
  prepared-sync-error prepared-sync-cancel-before prepared-sync-cancel-after \
  prepared-close-error prepared-close-cancel-before prepared-close-cancel-after \
  prepared-install-rename-error prepared-install-rename-cancel-before prepared-install-rename-cancel-after \
  prepared-directory-sync-error prepared-directory-sync-cancel-before prepared-directory-sync-cancel-after \
  source-backed-up-write-error source-backed-up-write-cancel-before source-backed-up-write-cancel-after source-backed-up-write-short-write \
  source-backed-up-sync-error source-backed-up-sync-cancel-before source-backed-up-sync-cancel-after \
  source-backed-up-close-error source-backed-up-close-cancel-before source-backed-up-close-cancel-after \
  source-backed-up-install-rename-error source-backed-up-install-rename-cancel-before source-backed-up-install-rename-cancel-after \
  source-backed-up-directory-sync-error source-backed-up-directory-sync-cancel-before source-backed-up-directory-sync-cancel-after \
  published-write-error published-write-cancel-before published-write-cancel-after published-write-short-write \
  published-sync-error published-sync-cancel-before published-sync-cancel-after \
  published-close-error published-close-cancel-before published-close-cancel-after \
  published-install-rename-error published-install-rename-cancel-before published-install-rename-cancel-after \
  published-directory-sync-error published-directory-sync-cancel-before published-directory-sync-cancel-after \
  backup-collision backup-rename-error publish-rename-error cancel-before-backup cancel-after-backup \
  cancel-before-publish cancel-after-publish restore-success restore-rename-error restore-external-file run-close-error; do
  modes="create replace-absent replace-existing in-place"
  case "$row" in
    source-backed-up-*|backup-collision|backup-rename-error|cancel-before-backup|cancel-after-backup|restore-*)
      modes=in-place ;;
  esac
  prefix="TestPipelinePublicationFailures/$row"
  printf "%s\n" "$prefix" >> ./publication-failures
  for kind in text w3; do
    printf "%s\n" "$prefix/$kind" >> ./publication-failures
    for mode in $modes; do
      printf "%s\n" "$prefix/$kind/$mode" >> ./publication-failures
    done
  done
done
: > ./cli-publication-exit
for row in normal commit-failure postcommit-prepublish published-close-error published-diagnostic-error published-store-close-error published-store-diagnostic-error; do
  prefix="TestPipelineCLIPublicationExit/$row"
  printf "%s\n" "$prefix" >> ./cli-publication-exit
  for kind in text w3; do
    case "$row/$kind" in published-store-*/w3) continue ;; esac
    printf "%s\n" "$prefix/$kind" >> ./cli-publication-exit
    for mode in create replace-absent replace-existing in-place; do
      printf "%s\n" "$prefix/$kind/$mode" >> ./cli-publication-exit
    done
  done
done
: > ./failure-rerun
for row in D0-unprepared D1-unrecorded D1-prepared Restored SourceBackedUp \
  Published-recorded Published-stale-record missing-record corrupt-record identity-mismatch \
  source-backed-up-conflict create-existing invalid-candidate w3-in-place-ja-header; do
  modes="create replace-absent replace-existing in-place"
  kinds="text w3"
  case "$row" in
    Restored|SourceBackedUp|source-backed-up-conflict) modes=in-place ;;
    create-existing) modes=create ;;
    w3-in-place-ja-header) modes=in-place; kinds=w3 ;;
  esac
  prefix="TestPipelineFailureRerunAndTMRevalidation/$row"
  printf "%s\n" "$prefix" >> ./failure-rerun
  for kind in $kinds; do
    printf "%s\n" "$prefix/$kind" >> ./failure-rerun
    for mode in $modes; do
      printf "%s\n" "$prefix/$kind/$mode" >> ./failure-rerun
    done
  done
done

: > ./concurrent-process
printf "%s\n" TestPipelineConcurrentProcess/partial-acquisition >> ./concurrent-process
for kind in text w3; do
  printf "%s\n" "TestPipelineConcurrentProcess/partial-acquisition/$kind" >> ./concurrent-process
  for contention in same-tm shared-parent opposite-parents; do
    for action in release error cancel sigint sigterm sigkill; do
      printf "%s\n" "TestPipelineConcurrentProcess/$kind/$contention/$action" >> ./concurrent-process
    done
  done
done

: > ./filesystem-safety
printf "%s\n" TestPipelineFilesystem/source-across-mount TestPipelineFilesystem/path-refusals \
  TestPipelineFilesystem/drift TestPipelineFilesystem/unvalidated-stage TestPipelineFilesystem/physical-errno >> ./filesystem-safety
for kind in text w3; do
  printf "%s\n" "TestPipelineFilesystem/unvalidated-stage/$kind" >> ./filesystem-safety
  for mode in create replace-absent replace-existing; do
    printf "%s\n" "TestPipelineFilesystem/source-across-mount/$kind/$mode" >> ./filesystem-safety
  done
  for row in source-symlink output-symlink dangling-source dangling-output source-component output-component \
    source-dotdot output-dotdot source-hardlink output-hardlink same-path dot-alias in-place-different \
    in-place-symlink directory-source directory-output fifo-source fifo-output existing-create; do
    printf "%s\n" "TestPipelineFilesystem/path-refusals/$kind/$row" >> ./filesystem-safety
  done
  for spelling in exact dot; do
    printf "%s\n" "TestPipelineFilesystem/path-refusals/$kind/explicit-same-path/$spelling" >> ./filesystem-safety
  done
  for mode in create replace-absent replace-existing in-place; do
    for row in publish-eacces publish-exdev; do
      printf "%s\n" "TestPipelineFilesystem/physical-errno/$kind/$mode/$row" >> ./filesystem-safety
    done
    if [ "$mode" = in-place ]; then
      for row in backup-eacces restore-eacces; do
        printf "%s\n" "TestPipelineFilesystem/physical-errno/$kind/$mode/$row" >> ./filesystem-safety
      done
    fi
    rows="source-bytes source-inode source-link source-mode source-symlink source-absent stage-bytes stage-inode stage-link stage-mode parent-inode parent-mode run-inode run-mode dotdot-component"
    if [ "$mode" != in-place ]; then
      rows="$rows source-parent-inode source-parent-mode output-parent-inode output-parent-mode"
    fi
    if [ "$mode" = replace-existing ]; then
      rows="$rows output-bytes output-inode output-link output-mode output-alias"
    elif [ "$mode" != in-place ]; then
      rows="$rows output-arrival"
    fi
    for row in $rows; do
      printf "%s\n" "TestPipelineFilesystem/drift/$kind/$mode/$row" >> ./filesystem-safety
    done
  done
done

: > ./no-clobber
for kind in text w3; do
  for row in create-arrival replace-absent-arrival in-place-publish-arrival after-backup-error \
    after-backup-cancel restore-arrival backup-existing backup-generated; do
    printf "%s\n" "TestPipelineNoClobber/$kind/$row" >> ./no-clobber
  done
done
