"""Exercise the strict synthetic scorecard CI entry point."""

import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


SCRIPT = Path(__file__).with_name("check-synthetic-scorecard.py")
REVISION = "34c87e39e546a3d5a6718b17862bae36c4f33878"
MISMATCH = "TestBenchmarkRejectsMismatchedOfflineScorecardEvidence"
LATE_HISTORY = "TestBenchmarkRejectsLateArgusDecisionHistory"
DECISION_MISMATCH = "TestBenchmarkRejectsMismatchedArgusDecisionPolicy"
OUTPUT_LIMIT = "TestDecisionOutputCopyEnforcesLimit"
RANKING = "TestBenchmarkScoresCalibratedArgusRanking"
BATCH_BUILD = "TestBenchmarkBuildsSyntheticDecisionPolicyBatch"
BATCH_REJECT = "TestBenchmarkRejectsInvalidDecisionPolicyBatch"
BATCH_SUBTESTS = [
    f"{BATCH_REJECT}/{case}" for case in ("empty", "missing", "duplicate", "unrelated", "swapped_history")
]
HOLDOUT_PINS = "TestBenchmarkChecksHoldoutPinsBeforeReadingPrivateIntake"
HOLDOUT_CONFLICTS = "TestBenchmarkRejectsConflictingSyntheticHoldoutEvidence"
HOLDOUT_TESTS = (
    "TestBenchmarkExtractsSyntheticHoldoutEvidence",
    "TestBenchmarkRetainsMissingExtractedHoldoutCosts",
    HOLDOUT_PINS,
    HOLDOUT_CONFLICTS,
)
HOLDOUT_SUBTESTS = [
    *(f"{HOLDOUT_PINS}/{case}" for case in ("altered_freeze", "altered_digest", "unsealed_split", "mismatched_split")),
    *(f"{HOLDOUT_CONFLICTS}/{case}" for case in (
        "owner_intake", "other_intake_split", "swapped_archives", "altered_archive", "swapped_costs", "foreign_cost_source",
    )),
]
FREEZE_PROJECTION_REJECT = "TestBenchmarkRejectsInvalidFreezeProjection"
FREEZE_PROJECTION_TESTS = (
    "TestBenchmarkExtractsSyntheticFreezeProjection",
    "TestBenchmarkConsumesExtractedFreezeProjection",
    FREEZE_PROJECTION_REJECT,
)
FREEZE_PROJECTION_SUBTESTS = [
    f"{FREEZE_PROJECTION_REJECT}/{case}" for case in (
        "owner_intake", "missing_projection", "invalid_projection", "unsealed_projection", "mismatched_split",
        "changed_archive_output", "injected_holdout_archive", "injected_holdout_costs", "relabeled_holdout_costs",
        "projected_enrollment_completion",
    )
]
DECISION_GATE = "TestBenchmarkScorecardAdvancesOnlyWhenComparatorConsumersArePreserved"
FREEZE_CALIBRATION = "TestBenchmarkFreezesCalibratedCapsAndOrdersWithoutHoldoutControls"
FREEZE_PAID_COSTS = f"{FREEZE_CALIBRATION}/scorecard/paid_costs"
FREEZE_CALIBRATION_SUBTESTS = [
    f"{FREEZE_CALIBRATION}/late_calibration_2026-01-05T00:00:00Z",
    f"{FREEZE_CALIBRATION}/late_calibration_2026-01-05T12:00:00Z",
    f"{FREEZE_CALIBRATION}/scorecard",
    FREEZE_PAID_COSTS,
    *(f"{FREEZE_PAID_COSTS}/{case}" for case in (
        "missing_selector", "null_selector", "missing_setup", "null_setup", "zero_selector", "zero_setup",
        "negative_selector", "extra_setup", "malformed_setup", "wrong_worker", "missing_source", "wrong_episode",
    )),
]
FREEZE_INTAKE = "TestBenchmarkFreezesSyntheticIntakeWithPinnedLocalScheduler"
FREEZE_DESTINATION_REJECT = "TestBenchmarkRejectsUnavailableFreezeDestinationBeforeScheduling"
FREEZE_EVIDENCE_REJECT = "TestBenchmarkRejectsUnsealedIntakeEvidenceAndPolicyJoins"
FREEZE_HANDOFF_TESTS = (FREEZE_INTAKE, FREEZE_DESTINATION_REJECT, FREEZE_EVIDENCE_REJECT)
FREEZE_HANDOFF_SUBTESTS = [
    *(f"{FREEZE_DESTINATION_REJECT}/{case}" for case in (
        "occupied_directory", "occupied_symlink", "missing_parent", "regular_file_parent",
    )),
    *(f"{FREEZE_EVIDENCE_REJECT}/{case}" for case in (
        "full_private_intake_result", "duplicate_projection_member", "ambiguous_projection_member",
        "owner_projection", "unsealed_split", "missing_reviewed_policy", "duplicate_reviewed_policy",
        "unrelated_reviewed_policy", "caller-supplied_policy_enrollment", "missing_enrollment_and_policy",
        "changed_enrollment_reference", "holdout_split_completion_time", "holdout_split_exclusions",
        "holdout_enrollment_completion_time", "holdout_enrollment_report", "holdout_enrollment_paid_runtimes",
        "holdout_archive", "holdout_paid_costs",
    )),
]
INTAKE_LEDGER = "TestBenchmarkIntakeBindsEnrollmentToIndependentlyClosedLedger"
INTAKE_BATCH = "TestBenchmarkIntakeRebuildsConsecutiveTwoPairBatch"
INTAKE_TESTS = (
    INTAKE_BATCH,
    INTAKE_LEDGER,
    "TestBenchmarkIntakeExcludesIncompletePaidOverhead",
    "TestBenchmarkIntakeKeepsMissingEnrollmentWithKnownLineage",
    "TestBenchmarkIntakeKeepsLinksThroughPolicyExcludedRevision",
    "TestBenchmarkIntakeKeepsOriginalEnrollmentForSameBuildPair",
    "TestBenchmarkIntakeSeparatesScorecardTelemetryCoverage",
    "TestBenchmarkIntakeProjectsFreezeWithoutHoldoutTimingsOrLabels",
)
INTAKE_LEDGER_SUBTESTS = [
    f"{INTAKE_LEDGER}/{case}" for case in (
        "missing_ledger", "rewritten_source_bytes", "shortened_range", "changed_policy",
        "replaced_revision_in_an_ordinal", "outcome-selected_eligibility", "out-of-order_source",
    )
]
PAID_IMPORT = "TestBenchmarkImportsPaidAttemptAndOverheadEvidence"
PAID_OVERHEAD = "TestBenchmarkSplitUsesImportedFullControlOverhead"
PAID_ATTRIBUTION = "TestBenchmarkCostImportRejectsInvalidAttribution"
PAID_IMPORT_TESTS = (
    PAID_IMPORT,
    PAID_OVERHEAD,
    "TestBenchmarkImportsSharedOwnerReceiptForMeasuredZero",
    "TestBenchmarkCostImportKeepsSharedAggregateAndMissingChargesIncomplete",
    PAID_ATTRIBUTION,
    "TestBenchmarkCostImportRefusesToOverwritePriorCharges",
)
PAID_IMPORT_SUBTESTS = [
    *(f"{PAID_OVERHEAD}/{case}" for case in ("fixture-env", "full-control", "argus")),
    *(f"{PAID_ATTRIBUTION}/{case}" for case in (
        "duplicate_source_line", "multiple_lines_for_one_attempt", "unknown_producer", "unknown_attempt",
        "unknown_environment", "unknown_selector", "mixed_component", "negative_amount", "overflow",
        "foreign_episode", "foreign_workflow", "foreign_worker", "mutable_source",
    )),
]
ARCHIVE_SPLIT_FREEZE_TESTS = (
    "TestArchiveReconcilesWholeLivePopulation",
    "TestSplitKeepsLineageTogetherAndReleasesOnlyEarlierControls",
    "TestBenchmarkFreezeRejectsHoldoutArchive",
)
REHEARSAL = "TestBenchmarkRehearsesSyntheticIntakeToScorecard"
REHEARSAL_SUBTESTS = [
    f"{REHEARSAL}/{case}" for case in ("mismatched_freeze_digest", "mismatched_sealed_split")
]
EXPECTED = [
    "TestBenchmarkScoresSyntheticFreezeOffline",
    MISMATCH,
    "TestBenchmarkReportsIncompleteOfflineScorecardEvidence",
    *(f"{MISMATCH}/{case}" for case in (
        "freeze", "retained_digest", "unsealed_split", "mismatched_split", "archive", "paid_costs",
    )),
    "TestBenchmarkBuildsSyntheticArgusDecisionPolicy",
    LATE_HISTORY,
    f"{LATE_HISTORY}/0s",
    f"{LATE_HISTORY}/1s",
    DECISION_MISMATCH,
    f"{DECISION_MISMATCH}/candidate",
    f"{DECISION_MISMATCH}/manifest",
    "TestBenchmarkRejectsUnsealedArgusDecisionInputs",
    "TestBenchmarkRejectsUnpinnedArgusDecisions",
    OUTPUT_LIMIT,
    RANKING,
    BATCH_BUILD,
    BATCH_REJECT,
    *BATCH_SUBTESTS,
    *HOLDOUT_TESTS,
    *HOLDOUT_SUBTESTS,
    *FREEZE_PROJECTION_TESTS,
    *FREEZE_PROJECTION_SUBTESTS,
    REHEARSAL,
    *REHEARSAL_SUBTESTS,
    DECISION_GATE,
    FREEZE_CALIBRATION,
    *FREEZE_CALIBRATION_SUBTESTS,
    *FREEZE_HANDOFF_TESTS,
    *FREEZE_HANDOFF_SUBTESTS,
    *INTAKE_TESTS,
    *INTAKE_LEDGER_SUBTESTS,
    *PAID_IMPORT_TESTS,
    *PAID_IMPORT_SUBTESTS,
    *ARCHIVE_SPLIT_FREEZE_TESTS,
]


class SyntheticScorecardCITest(unittest.TestCase):
    def setUp(self):
        work = tempfile.TemporaryDirectory()
        self.addCleanup(work.cleanup)
        self.root = Path(work.name)
        self.scheduler = self.root / "scheduler"
        self.decisions = self.root / "decisions"

    def check(self, **env):
        return subprocess.run(
            [sys.executable, "-B", SCRIPT, self.scheduler, self.decisions],
            env={**os.environ, **env}, capture_output=True, text=True, check=False,
        )

    def check_test_results(self, events, *, scheduler_revision=REVISION, decisions_revision=REVISION,
                           build_decisions=True, exit_code=0):
        binaries = (self.scheduler, self.decisions) if build_decisions else (self.scheduler,)
        for binary in binaries:
            binary.touch()
            binary.chmod(0o700)
        go = self.root / "go"
        go.write_text(
            "#!/bin/sh\n"
            'case "$1" in\n'
            'version) case "$4" in\n'
            '  "$EXPECTED_SCHEDULER") printf "%s\n" "$SCHEDULER_BUILD_INFO" ;;\n'
            '  "$EXPECTED_DECISIONS") printf "%s\n" "$DECISIONS_BUILD_INFO" ;;\n'
            '  *) exit 99 ;;\n'
            '  esac ;;\n'
            'test) test "$RV_ARGUS_ORDERED_SCHEDULE" = "$EXPECTED_SCHEDULER" || exit 99; '
            'test "$RV_ARGUS_PREDICTIVE_DECISIONS" = "$EXPECTED_DECISIONS" || exit 99; '
            'printf "%s\n" "$GO_TEST_EVENTS"; exit "$GO_TEST_STATUS" ;;\n'
            '*) exit 99 ;;\n'
            'esac\n'
        )
        go.chmod(0o700)

        def build_info(command, revision):
            return json.dumps({
                "GoVersion": "go1.26.11",
                "Path": f"github.com/stanimirivanov/argus/cmd/{command}",
                "Settings": [
                    {"Key": "vcs.revision", "Value": revision},
                    {"Key": "vcs.modified", "Value": "false"},
                ],
            })

        return self.check(
            PATH=f"{self.root}{os.pathsep}{os.environ['PATH']}",
            EXPECTED_SCHEDULER=str(self.scheduler),
            EXPECTED_DECISIONS=str(self.decisions),
            SCHEDULER_BUILD_INFO=build_info("predictive-ordered-schedule", scheduler_revision),
            DECISIONS_BUILD_INFO=build_info("predictive-decisions", decisions_revision),
            GO_TEST_EVENTS="\n".join(json.dumps(event) for event in events),
            GO_TEST_STATUS=str(exit_code),
        )

    def test_skipped_result_fails_even_when_go_test_succeeds(self):
        for skipped in (f"{MISMATCH}/freeze", f"{LATE_HISTORY}/0s", RANKING,
                        f"{BATCH_REJECT}/swapped_history", f"{HOLDOUT_PINS}/altered_digest",
                        f"{FREEZE_PROJECTION_REJECT}/injected_holdout_archive", REHEARSAL, *REHEARSAL_SUBTESTS,
                        DECISION_GATE, f"{FREEZE_PAID_COSTS}/missing_selector", FREEZE_INTAKE,
                        f"{FREEZE_DESTINATION_REJECT}/occupied_symlink", f"{FREEZE_EVIDENCE_REJECT}/holdout_paid_costs",
                        INTAKE_BATCH, f"{INTAKE_LEDGER}/missing_ledger",
                        PAID_IMPORT, f"{PAID_ATTRIBUTION}/multiple_lines_for_one_attempt",
                        *ARCHIVE_SPLIT_FREEZE_TESTS):
            with self.subTest(skipped=skipped):
                events = [{"Action": "pass", "Test": test} for test in EXPECTED if test != skipped]
                events.append({"Action": "skip", "Test": skipped})

                result = self.check_test_results(events)

                self.assertNotEqual(result.returncode, 0)
                self.assertIn(f"skipped: {skipped}", result.stderr)

    def test_missing_expected_result_fails_even_when_go_test_succeeds(self):
        for missing in (f"{MISMATCH}/paid_costs", f"{DECISION_MISMATCH}/candidate", OUTPUT_LIMIT, RANKING,
                        BATCH_BUILD, BATCH_REJECT, *BATCH_SUBTESTS, *HOLDOUT_TESTS, *HOLDOUT_SUBTESTS,
                        *FREEZE_PROJECTION_TESTS, *FREEZE_PROJECTION_SUBTESTS, REHEARSAL, *REHEARSAL_SUBTESTS,
                        DECISION_GATE, FREEZE_CALIBRATION, *FREEZE_CALIBRATION_SUBTESTS,
                        *FREEZE_HANDOFF_TESTS, *FREEZE_HANDOFF_SUBTESTS, *INTAKE_TESTS, *INTAKE_LEDGER_SUBTESTS,
                        *PAID_IMPORT_TESTS, *PAID_IMPORT_SUBTESTS, *ARCHIVE_SPLIT_FREEZE_TESTS):
            with self.subTest(missing=missing):
                events = [{"Action": "pass", "Test": test} for test in EXPECTED if test != missing]

                result = self.check_test_results(events)

                self.assertNotEqual(result.returncode, 0)
                self.assertIn(f"expected tests did not pass: {missing}", result.stderr)

    def test_both_pinned_binaries_and_all_results_pass(self):
        events = [{"Action": "pass", "Test": test} for test in EXPECTED]

        result = self.check_test_results(events)

        self.assertEqual(result.returncode, 0, result.stderr)

    def test_wrong_binary_revision_fails_before_testing(self):
        events = [{"Action": "pass", "Test": test} for test in EXPECTED]
        for command, revision in (("predictive-ordered-schedule", "scheduler_revision"),
                                  ("predictive-decisions", "decisions_revision")):
            with self.subTest(command=command):
                result = self.check_test_results(events, **{revision: "0" * 40})

                self.assertNotEqual(result.returncode, 0)
                self.assertIn(f"{command} must be a clean Go 1.26.11 build from Argus {REVISION}", result.stderr)

    def test_go_test_failure_fails_the_check(self):
        events = [{"Action": "pass", "Test": test} for test in EXPECTED]

        result = self.check_test_results(events, exit_code=1)

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("go test exited with status 1", result.stderr)

    def test_missing_scheduler_fails_before_testing(self):
        result = self.check()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("predictive-ordered-schedule must be a local executable", result.stderr)

    def test_missing_decisions_binary_fails_before_testing(self):
        result = self.check_test_results([], build_decisions=False)

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("predictive-decisions must be a local executable", result.stderr)


if __name__ == "__main__":
    unittest.main()
