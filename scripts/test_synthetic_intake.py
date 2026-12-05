"""Exercise the synthetic intake entry point with the retained producer manifests."""

from decimal import Decimal
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


SCRIPT = Path(__file__).with_name("rehearse-synthetic-intake.py")
FIXTURES = SCRIPT.parent / "testdata" / "synthetic-intake"
RV = os.environ.get("RV_INTAKE_CLI")
ARGUS = "stanimirivanov/perfeng-control-plane → stanimirivanov/argus"
MICROCKS = "microcks/microcks → stanimirivanov/release-verification"


def decoded(data):
    return json.loads(data, parse_float=Decimal)


@unittest.skipUnless(RV, "set RV_INTAKE_CLI to the binary built from reviewed PR #61")
class SyntheticIntakeTest(unittest.TestCase):
    def setUp(self):
        work = tempfile.TemporaryDirectory()
        self.addCleanup(work.cleanup)
        self.work = Path(work.name)
        self.argus = FIXTURES / "argus-intake-input.json"
        self.microcks = FIXTURES / "microcks-intake-input.json"
        self.output = self.work / "rehearsal"
        self.pin = "sha256:" + hashlib.sha256(Path(RV).read_bytes()).hexdigest()

    def rehearse(self, executable=RV):
        return subprocess.run(
            [sys.executable, "-B", SCRIPT, "--argus", self.argus, "--microcks", self.microcks,
             "--rv", executable, "--rv-sha256", self.pin, "--out", self.output],
            capture_output=True, text=True, check=False,
        )

    def read(self, name):
        return decoded((self.output / name).read_bytes())

    def individual_intake(self, producer):
        result = subprocess.run([RV, "benchmark", "intake"], input=producer.read_bytes(),
                                capture_output=True, check=True)
        return decoded(result.stdout)

    def test_replays_both_producer_streams_with_their_original_archive_identities(self):
        run = self.rehearse()
        self.assertEqual(run.returncode, 0, run.stderr)

        merged = self.read("intake-input.json")
        argus = decoded(self.argus.read_bytes())
        microcks = decoded(self.microcks.read_bytes())
        self.assertEqual(merged["evidenceKind"], "synthetic")
        self.assertCountEqual(merged["streams"], argus["streams"] + microcks["streams"])
        self.assertEqual(merged["independentPairs"], microcks["independentPairs"])

        result = self.read("intake-result.json")
        self.assertEqual(result["evidenceKind"], "synthetic")
        self.assertEqual(result["missingStreams"], [])
        self.assertEqual((self.output / "intake-result.json").read_bytes(),
                         (self.output / "intake-rerun.json").read_bytes())
        rows = [row for producer in (self.argus, self.microcks)
                for row in self.individual_intake(producer)["episodes"]]
        self.assertCountEqual(result["episodes"], rows)
        self.assertCountEqual([row["pair"] for row in result["episodes"] if row.get("archive")], [ARGUS, MICROCKS])

    def test_preserves_native_archive_identity_for_case_aliases_and_number_tokens(self):
        baseline, = self.individual_intake(self.microcks)["episodes"]
        source = self.microcks.read_bytes()
        original = b'"output": 1234567890.1234567890123456789'
        self.assertIn(original, source)
        aliased = original + b', "Output": {"note": "synthetic alternate delivery", "duration": 1.250e+00}'
        self.microcks = self.work / "microcks-alias.json"
        self.microcks.write_bytes(source.replace(original, aliased, 1))
        standalone, = self.individual_intake(self.microcks)["episodes"]
        self.assertNotEqual(standalone["archiveSHA256"], baseline["archiveSHA256"])

        run = self.rehearse()

        self.assertEqual(run.returncode, 0, run.stderr)
        self.assertIn(b"1.250e+00", (self.output / "intake-input.json").read_bytes())
        merged, = [row for row in self.read("intake-result.json")["episodes"] if row["pair"] == MICROCKS]
        self.assertEqual(merged["archiveSHA256"], standalone["archiveSHA256"])

    def test_missing_microcks_billing_keeps_the_episode_and_reduces_the_holdout_census(self):
        run = self.rehearse()
        self.assertEqual(run.returncode, 0, run.stderr)

        merged = self.read("intake-input.json")
        missing_billing = self.read("missing-billing-input.json")
        stream = next(stream for stream in merged["streams"] if stream["provider"] == "microcks/microcks")
        revision, = stream["revisions"]
        del revision["paidExport"]
        self.assertEqual(missing_billing, merged)

        complete = self.read("intake-result.json")
        incomplete = self.read("missing-billing-result.json")
        self.assertEqual(incomplete["evidenceKind"], "synthetic")
        self.assertEqual(incomplete["streams"], complete["streams"])
        self.assertEqual(incomplete["independentPairs"], complete["independentPairs"])
        self.assertEqual([row for row in incomplete["episodes"] if row["pair"] == ARGUS],
                         [row for row in complete["episodes"] if row["pair"] == ARGUS])

        before, = [row for row in complete["episodes"] if row["pair"] == MICROCKS]
        after, = [row for row in incomplete["episodes"] if row["pair"] == MICROCKS]
        self.assertEqual(after["id"], before["id"])
        self.assertEqual(after["enrollmentSHA256"], before["enrollmentSHA256"])
        self.assertNotEqual(after["archiveSHA256"], before["archiveSHA256"])
        self.assertTrue(after["archive"]["controlComplete"])
        self.assertFalse(after["archive"].get("costsComplete", False))
        self.assertEqual(after["costGaps"], ["paid owner export unavailable"])
        self.assertIn("runner costs incomplete", after["exclusions"])

        expected_groups = [("microcks/microcks#101", "holdout"),
                           ("stanimirivanov/perfeng-control-plane#123", "excluded")]
        self.assertEqual([(group["id"], group["split"]) for group in complete["split"]["groups"]], expected_groups)
        self.assertTrue(complete["split"]["holdoutSealed"])
        self.assertEqual(incomplete["split"]["groups"][0]["id"], expected_groups[0][0])
        self.assertEqual(incomplete["split"]["groups"][0]["split"], "excluded")

        self.assertEqual(complete["census"]["completeHoldoutGroups"], 1)
        self.assertEqual(complete["census"]["confirmedHoldoutGroups"], 1)
        self.assertEqual(complete["census"]["holdoutPairs"], [MICROCKS])
        self.assertEqual(complete["census"]["independentPairs"], complete["independentPairs"])
        self.assertEqual(incomplete["census"]["completeHoldoutGroups"], 0)
        self.assertEqual(incomplete["census"]["confirmedHoldoutGroups"], 0)
        self.assertEqual(incomplete["census"]["independentPairs"], [])

    def test_refuses_wrong_missing_or_owner_streams_and_misplaced_pair_evidence(self):
        for case, message in (
            ("other pair", "expected pair stream"),
            ("missing stream", "expected pair stream"),
            ("owner", "declare synthetic evidence"),
            ("different pair review", "only for its own pair"),
        ):
            with self.subTest(case=case):
                original = json.loads((FIXTURES / "argus-intake-input.json").read_bytes())
                if case == "other pair":
                    original["streams"][0]["consumer"] = "stanimirivanov/release-verification"
                elif case == "missing stream":
                    original["streams"] = []
                elif case == "owner":
                    original["evidenceKind"] = "owner"
                else:
                    original["independentPairs"] = [{"pair": MICROCKS, "source": "sha256:" + "a" * 64}]
                self.argus = self.work / "invalid.json"
                self.argus.write_text(json.dumps(original))

                run = self.rehearse()
                self.assertEqual(run.returncode, 1, run.stderr)
                self.assertIn(message, run.stderr)
                self.assertFalse(self.output.exists())

    def test_refuses_an_executable_with_a_mismatched_pin(self):
        self.pin = "sha256:" + "0" * 64

        run = self.rehearse()
        self.assertEqual(run.returncode, 1, run.stderr)
        self.assertIn("reviewed intake executable digest", run.stderr)
        self.assertFalse(self.output.exists())

    def test_refuses_a_non_reviewed_executable_with_a_matching_pin(self):
        executable = self.work / "unreviewed-rv"
        executable.write_text('#!/bin/sh\n: > "$0.ran"\n')
        executable.chmod(0o700)
        self.pin = "sha256:" + hashlib.sha256(executable.read_bytes()).hexdigest()

        run = self.rehearse(executable)

        self.assertEqual(run.returncode, 1, run.stderr)
        self.assertIn("reviewed intake executable build metadata", run.stderr)
        self.assertFalse(executable.with_suffix(".ran").exists())
        self.assertFalse(self.output.exists())


if __name__ == "__main__":
    if not RV or not Path(RV).is_file() or not os.access(RV, os.X_OK):
        sys.exit("RV_INTAKE_CLI must point to an executable reviewed intake binary")

    result = unittest.main(verbosity=2, exit=False).result
    if result.skipped:
        sys.exit(f"Synthetic intake rehearsal skipped {len(result.skipped)} test(s)")
    if result.testsRun == 0:
        sys.exit("No synthetic intake rehearsal tests ran")
    sys.exit(0 if result.wasSuccessful() else 1)
