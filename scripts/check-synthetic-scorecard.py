"""Run the synthetic intake-to-scorecard and decision policy checks with reviewed Argus binaries."""

import argparse
import json
import os
from pathlib import Path
import subprocess
import sys


REVIEWED_ARGUS_REVISION = "34c87e39e546a3d5a6718b17862bae36c4f33878"
MISMATCH_TEST = "TestBenchmarkRejectsMismatchedOfflineScorecardEvidence"
LATE_HISTORY_TEST = "TestBenchmarkRejectsLateArgusDecisionHistory"
DECISION_MISMATCH_TEST = "TestBenchmarkRejectsMismatchedArgusDecisionPolicy"
BATCH_REJECT_TEST = "TestBenchmarkRejectsInvalidDecisionPolicyBatch"
HOLDOUT_PINS_TEST = "TestBenchmarkChecksHoldoutPinsBeforeReadingPrivateIntake"
HOLDOUT_CONFLICT_TEST = "TestBenchmarkRejectsConflictingSyntheticHoldoutEvidence"
FREEZE_PROJECTION_REJECT_TEST = "TestBenchmarkRejectsInvalidFreezeProjection"
REHEARSAL_TEST = "TestBenchmarkRehearsesSyntheticIntakeToScorecard"
FREEZE_CALIBRATION_TEST = "TestBenchmarkFreezesCalibratedCapsAndOrdersWithoutHoldoutControls"
FREEZE_DESTINATION_REJECT_TEST = "TestBenchmarkRejectsUnavailableFreezeDestinationBeforeScheduling"
FREEZE_EVIDENCE_REJECT_TEST = "TestBenchmarkRejectsUnsealedIntakeEvidenceAndPolicyJoins"
INTAKE_LEDGER_TEST = "TestBenchmarkIntakeBindsEnrollmentToIndependentlyClosedLedger"
PAID_OVERHEAD_TEST = "TestBenchmarkSplitUsesImportedFullControlOverhead"
PAID_ATTRIBUTION_TEST = "TestBenchmarkCostImportRejectsInvalidAttribution"
TESTS = (
    "TestBenchmarkScoresSyntheticFreezeOffline",
    MISMATCH_TEST,
    "TestBenchmarkReportsIncompleteOfflineScorecardEvidence",
    "TestBenchmarkBuildsSyntheticArgusDecisionPolicy",
    "TestBenchmarkScoresCalibratedArgusRanking",
    LATE_HISTORY_TEST,
    DECISION_MISMATCH_TEST,
    "TestBenchmarkRejectsUnsealedArgusDecisionInputs",
    "TestBenchmarkRejectsUnpinnedArgusDecisions",
    "TestBenchmarkBuildsSyntheticDecisionPolicyBatch",
    BATCH_REJECT_TEST,
    "TestDecisionOutputCopyEnforcesLimit",
    "TestBenchmarkExtractsSyntheticHoldoutEvidence",
    "TestBenchmarkRetainsMissingExtractedHoldoutCosts",
    HOLDOUT_PINS_TEST,
    HOLDOUT_CONFLICT_TEST,
    "TestBenchmarkExtractsSyntheticFreezeProjection",
    "TestBenchmarkConsumesExtractedFreezeProjection",
    FREEZE_PROJECTION_REJECT_TEST,
    REHEARSAL_TEST,
    "TestBenchmarkScorecardAdvancesOnlyWhenComparatorConsumersArePreserved",
    FREEZE_CALIBRATION_TEST,
    "TestBenchmarkFreezesSyntheticIntakeWithPinnedLocalScheduler",
    FREEZE_DESTINATION_REJECT_TEST,
    FREEZE_EVIDENCE_REJECT_TEST,
    "TestBenchmarkIntakeRebuildsConsecutiveTwoPairBatch",
    INTAKE_LEDGER_TEST,
    "TestBenchmarkIntakeExcludesIncompletePaidOverhead",
    "TestBenchmarkIntakeKeepsMissingEnrollmentWithKnownLineage",
    "TestBenchmarkIntakeKeepsLinksThroughPolicyExcludedRevision",
    "TestBenchmarkIntakeKeepsOriginalEnrollmentForSameBuildPair",
    "TestBenchmarkIntakeSeparatesScorecardTelemetryCoverage",
    "TestBenchmarkIntakeProjectsFreezeWithoutHoldoutTimingsOrLabels",
    "TestBenchmarkImportsPaidAttemptAndOverheadEvidence",
    PAID_OVERHEAD_TEST,
    "TestBenchmarkImportsSharedOwnerReceiptForMeasuredZero",
    "TestBenchmarkCostImportKeepsSharedAggregateAndMissingChargesIncomplete",
    PAID_ATTRIBUTION_TEST,
    "TestBenchmarkCostImportRefusesToOverwritePriorCharges",
    "TestArchiveReconcilesWholeLivePopulation",
    "TestSplitKeepsLineageTogetherAndReleasesOnlyEarlierControls",
    "TestBenchmarkFreezeRejectsHoldoutArchive",
)
EXPECTED = set(TESTS) | {
    f"{test}/{case}"
    for test, cases in (
        (MISMATCH_TEST, ("freeze", "retained_digest", "unsealed_split", "mismatched_split", "archive", "paid_costs")),
        (LATE_HISTORY_TEST, ("0s", "1s")),
        (DECISION_MISMATCH_TEST, ("candidate", "manifest")),
        (BATCH_REJECT_TEST, ("empty", "missing", "duplicate", "unrelated", "swapped_history")),
        (HOLDOUT_PINS_TEST, ("altered_freeze", "altered_digest", "unsealed_split", "mismatched_split")),
        (HOLDOUT_CONFLICT_TEST, (
            "owner_intake", "other_intake_split", "swapped_archives", "altered_archive", "swapped_costs", "foreign_cost_source",
        )),
        (FREEZE_PROJECTION_REJECT_TEST, (
            "owner_intake", "missing_projection", "invalid_projection", "unsealed_projection", "mismatched_split",
            "changed_archive_output", "injected_holdout_archive", "injected_holdout_costs", "relabeled_holdout_costs",
            "projected_enrollment_completion",
        )),
        (REHEARSAL_TEST, ("mismatched_freeze_digest", "mismatched_sealed_split")),
        (FREEZE_CALIBRATION_TEST, (
            "late_calibration_2026-01-05T00:00:00Z", "late_calibration_2026-01-05T12:00:00Z",
            "scorecard", "scorecard/paid_costs",
        )),
        (f"{FREEZE_CALIBRATION_TEST}/scorecard/paid_costs", (
            "missing_selector", "null_selector", "missing_setup", "null_setup", "zero_selector", "zero_setup",
            "negative_selector", "extra_setup", "malformed_setup", "wrong_worker", "missing_source", "wrong_episode",
        )),
        (FREEZE_DESTINATION_REJECT_TEST, (
            "occupied_directory", "occupied_symlink", "missing_parent", "regular_file_parent",
        )),
        (FREEZE_EVIDENCE_REJECT_TEST, (
            "full_private_intake_result", "duplicate_projection_member", "ambiguous_projection_member",
            "owner_projection", "unsealed_split", "missing_reviewed_policy", "duplicate_reviewed_policy",
            "unrelated_reviewed_policy", "caller-supplied_policy_enrollment", "missing_enrollment_and_policy",
            "changed_enrollment_reference", "holdout_split_completion_time", "holdout_split_exclusions",
            "holdout_enrollment_completion_time", "holdout_enrollment_report", "holdout_enrollment_paid_runtimes",
            "holdout_archive", "holdout_paid_costs",
        )),
        (INTAKE_LEDGER_TEST, (
            "missing_ledger", "rewritten_source_bytes", "shortened_range", "changed_policy",
            "replaced_revision_in_an_ordinal", "outcome-selected_eligibility", "out-of-order_source",
        )),
        (PAID_OVERHEAD_TEST, ("fixture-env", "full-control", "argus")),
        (PAID_ATTRIBUTION_TEST, (
            "duplicate_source_line", "multiple_lines_for_one_attempt", "unknown_producer", "unknown_attempt",
            "unknown_environment", "unknown_selector", "mixed_component", "negative_amount", "overflow",
            "foreign_episode", "foreign_workflow", "foreign_worker", "mutable_source",
        )),
    )
    for case in cases
}


def verify_argus_binary(binary, command):
    if not binary.is_file() or not os.access(binary, os.X_OK):
        raise ValueError(f"{command} must be a local executable")
    info = json.loads(subprocess.check_output(["go", "version", "-m", "-json", binary]))
    settings = {setting["Key"]: setting["Value"] for setting in info.get("Settings", [])}
    if (info.get("Path") != f"github.com/stanimirivanov/argus/cmd/{command}"
            or info.get("GoVersion") != "go1.26.11"
            or settings.get("vcs.revision") != REVIEWED_ARGUS_REVISION
            or settings.get("vcs.modified") != "false"):
        raise ValueError(f"{command} must be a clean Go 1.26.11 build from Argus {REVIEWED_ARGUS_REVISION}")


def run_tests(scheduler, decisions):
    passed, skipped = set(), set()
    selection = "^(" + "|".join(TESTS) + ")$"
    with subprocess.Popen(
        ["go", "test", "-json", "-count=1", "-run", selection, "./internal/benchmark"],
        env={**os.environ, "RV_ARGUS_ORDERED_SCHEDULE": str(scheduler),
             "RV_ARGUS_PREDICTIVE_DECISIONS": str(decisions)},
        stdout=subprocess.PIPE, text=True,
    ) as run:
        for line in run.stdout:
            event = json.loads(line)
            if output := event.get("Output"):
                print(output, end="", flush=True)
            if event["Action"] == "skip":
                skipped.add(event.get("Test", event.get("Package", "unknown")))
            if event["Action"] == "pass" and "Test" in event:
                passed.add(event["Test"])
    if skipped:
        raise ValueError("skipped: " + ", ".join(sorted(skipped)))
    if run.returncode:
        raise ValueError(f"go test exited with status {run.returncode}")
    if missing := EXPECTED - passed:
        raise ValueError("expected tests did not pass: " + ", ".join(sorted(missing)))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("scheduler", type=Path)
    parser.add_argument("decisions", type=Path)
    args = parser.parse_args()
    try:
        scheduler, decisions = args.scheduler.resolve(), args.decisions.resolve()
        verify_argus_binary(scheduler, "predictive-ordered-schedule")
        verify_argus_binary(decisions, "predictive-decisions")
        run_tests(scheduler, decisions)
    except (OSError, subprocess.SubprocessError, ValueError) as err:
        sys.exit(f"{parser.prog}: {err}")


if __name__ == "__main__":
    main()
