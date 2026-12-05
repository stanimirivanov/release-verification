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
EXPECTED = [
    "TestBenchmarkScoresSyntheticFreezeOffline",
    MISMATCH,
    "TestBenchmarkReportsIncompleteOfflineScorecardEvidence",
    *(f"{MISMATCH}/{case}" for case in (
        "freeze", "retained_digest", "unsealed_split", "mismatched_split", "archive", "paid_costs",
    )),
]


class SyntheticScorecardCITest(unittest.TestCase):
    def setUp(self):
        work = tempfile.TemporaryDirectory()
        self.addCleanup(work.cleanup)
        self.root = Path(work.name)
        self.scheduler = self.root / "scheduler"

    def check(self, **env):
        return subprocess.run(
            [sys.executable, "-B", SCRIPT, self.scheduler],
            env={**os.environ, **env}, capture_output=True, text=True, check=False,
        )

    def check_test_results(self, events, revision=REVISION, exit_code=0):
        self.scheduler.touch()
        self.scheduler.chmod(0o700)
        go = self.root / "go"
        go.write_text(
            "#!/bin/sh\n"
            'case "$1" in\n'
            'version) printf "%s\n" "$SCHEDULER_BUILD_INFO" ;;\n'
            'test) test "$RV_ARGUS_ORDERED_SCHEDULE" = "$EXPECTED_SCHEDULER" || exit 99; '
            'printf "%s\n" "$GO_TEST_EVENTS"; exit "$GO_TEST_STATUS" ;;\n'
            '*) exit 99 ;;\n'
            'esac\n'
        )
        go.chmod(0o700)
        return self.check(
            PATH=f"{self.root}{os.pathsep}{os.environ['PATH']}",
            EXPECTED_SCHEDULER=str(self.scheduler),
            SCHEDULER_BUILD_INFO=json.dumps({
                "GoVersion": "go1.26.11",
                "Path": "github.com/stanimirivanov/argus/cmd/predictive-ordered-schedule",
                "Settings": [
                    {"Key": "vcs.revision", "Value": revision},
                    {"Key": "vcs.modified", "Value": "false"},
                ],
            }),
            GO_TEST_EVENTS="\n".join(json.dumps(event) for event in events),
            GO_TEST_STATUS=str(exit_code),
        )

    def test_skipped_subtest_fails_even_when_go_test_succeeds(self):
        skipped = f"{MISMATCH}/freeze"
        events = [{"Action": "pass", "Test": test} for test in EXPECTED if test != skipped]
        events.append({"Action": "skip", "Test": skipped})

        result = self.check_test_results(events)

        self.assertNotEqual(result.returncode, 0)
        self.assertIn(f"skipped: {skipped}", result.stderr)

    def test_missing_expected_subtest_fails_even_when_go_test_succeeds(self):
        missing = f"{MISMATCH}/paid_costs"
        events = [{"Action": "pass", "Test": test} for test in EXPECTED if test != missing]

        result = self.check_test_results(events)

        self.assertNotEqual(result.returncode, 0)
        self.assertIn(f"expected tests did not pass: {missing}", result.stderr)

    def test_wrong_scheduler_revision_fails_before_testing(self):
        events = [{"Action": "pass", "Test": test} for test in EXPECTED]

        result = self.check_test_results(events, revision="0" * 40)

        self.assertNotEqual(result.returncode, 0)
        self.assertIn(f"build from Argus {REVISION}", result.stderr)

    def test_go_test_failure_fails_the_check(self):
        events = [{"Action": "pass", "Test": test} for test in EXPECTED]

        result = self.check_test_results(events, exit_code=1)

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("go test exited with status 1", result.stderr)

    def test_missing_scheduler_fails_before_testing(self):
        result = self.check()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("scheduler must be a local executable", result.stderr)


if __name__ == "__main__":
    unittest.main()
