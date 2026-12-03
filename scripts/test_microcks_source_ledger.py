import hashlib
import json
import os
from pathlib import Path
import stat
import subprocess
import sys
import tempfile
import unittest


SCRIPT = Path(__file__).with_name("verify-microcks-source-ledger.py")
PAIR = "microcks/microcks → stanimirivanov/release-verification"
RV = os.environ.get("RV_INTAKE_CLI")
INTAKE_REVISION = "bd935720da45b050b95dcba8216e3dc2980edfde"


def digest(data):
    return "sha256:" + hashlib.sha256(data).hexdigest()


def write_json(path, value):
    data = (json.dumps(value, indent=2) + "\n").encode()
    path.write_bytes(data)
    return data


class EvidenceBundle:
    def __init__(self, work):
        self.root = work / "evidence"
        self.root.mkdir()
        self.owner = work / "custodian" / "approval.json"
        self.owner.parent.mkdir()
        self.output = work / "verified"
        event = self.record("event.json", {"originalSyntheticEvent": 1})
        policy = self.record("policy.json", {"synthetic": True})
        self.index = {
            "version": 1,
            "sourceExport": self.record("export.json", {"originalSyntheticEvents": [1]}),
            "openingCursor": self.record("opening.json", {"after": 0}),
            "closingCursor": self.record("closing.json", {"through": 1, "event": event["sha256"]}),
            "firstSequence": 1,
            "throughSequence": 1,
            "closingEvent": event,
            "ciPolicy": policy,
            "independenceReview": self.record("independence.json", {"pair": PAIR}),
            "workflowReview": self.record("workflow.json", {"synthetic": True}),
            "workflow": "synthetic/workflow@fixed-revision",
            "workerClass": "synthetic-worker",
            "revisions": [{
                "sequence": 1,
                "event": event,
                "eligibilityDecision": self.record("decision.json", {"eligible": True}),
                "lineageReview": self.record("lineage.json", {"known": []}),
                "eligibility": "eligible",
                "linkedPullRequests": [],
                "reason": "original frozen enrollment unavailable",
            }],
        }
        self.ledger = {
            "provider": "microcks/microcks",
            "consumer": "stanimirivanov/release-verification",
            "ciPolicy": policy["sha256"],
            "firstSequence": 1,
            "throughSequence": 1,
            "revisions": [{
                "sequence": 1,
                "pullRequest": {"number": 101, "head": "a" * 40},
                "base": "b" * 40,
                "observedAt": "2026-01-01T10:00:00Z",
                "event": event["sha256"],
                "mode": "historical",
                "eligibility": "eligible",
            }],
        }
        self.approve_fixture()

    def record(self, name, value):
        return {"path": name, "sha256": digest(write_json(self.root / name, value))}

    def approve_fixture(self):
        write_json(self.owner, {
            "version": 1,
            "evidenceKind": "synthetic",
            "pair": PAIR,
            "authority": "synthetic custodian",
            "decision": "approved",
            "closedAt": "2026-01-01T12:00:00Z",
            "outcomesReleasedAt": "2026-01-01T13:00:00Z",
            "reviewedIntake": {"revision": INTAKE_REVISION,
                               "sha256": digest(Path(RV or sys.executable).read_bytes())},
            "ledgerSHA256": digest(write_json(self.root / "closed-ledger.json", self.ledger)),
            "evidenceIndexSHA256": digest(write_json(self.root / "evidence-index.json", self.index)),
        })

    def verify(self, executable):
        return subprocess.run(
            [sys.executable, SCRIPT, "--evidence", self.root, "--approval", self.owner,
             "--rv", executable, "--out", self.output],
            capture_output=True, text=True, check=False,
        )


class MicrocksSourceLedgerTest(unittest.TestCase):
    def setUp(self):
        work = tempfile.TemporaryDirectory()
        self.addCleanup(work.cleanup)
        self.work = Path(work.name)
        self.bundle = EvidenceBundle(self.work)

    def test_altered_ledger_is_rejected_against_independently_retained_digest(self):
        self.bundle.ledger["revisions"][0]["pullRequest"]["number"] = 102
        write_json(self.bundle.root / "closed-ledger.json", self.bundle.ledger)

        result = self.bundle.verify(sys.executable)

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("closed ledger digest", result.stderr)
        self.assertFalse(self.bundle.output.exists())

    @unittest.skipUnless(RV, "set RV_INTAKE_CLI to the binary built from reviewed draft PR #61")
    def test_incomplete_revision_replays_and_keeps_reason(self):
        result = self.bundle.verify(RV)

        self.assertEqual(result.returncode, 0, result.stderr)
        output = self.bundle.output
        self.assertEqual(stat.S_IMODE(output.stat().st_mode), 0o700)
        self.assertEqual(stat.S_IMODE((output / "intake-result.json").stat().st_mode), 0o600)
        report = json.loads((output / "intake-result.json").read_bytes())
        self.assertEqual(report["evidenceKind"], "synthetic")
        self.assertEqual(report["episodes"][0]["exclusions"], ["original frozen enrollment unavailable"])
        self.assertEqual(report["missingStreams"], ["stanimirivanov/perfeng-control-plane → stanimirivanov/argus"])
        proof = json.loads((output / "verification.json").read_bytes())
        self.assertTrue(proof["reproduced"])
        self.assertTrue(proof["alteredLedgerRejected"])
        self.assertFalse(proof["completeNaturalArchive"])

    @unittest.skipUnless(RV, "set RV_INTAKE_CLI to the binary built from reviewed draft PR #61")
    def test_complete_archive_replays_from_independently_reviewed_originals(self):
        revision = self.complete_fixture()
        self.add_other_revisions()
        self.bundle.approve_fixture()

        result = self.bundle.verify(RV)

        self.assertEqual(result.returncode, 0, result.stderr)
        output = self.bundle.output
        proof = json.loads((output / "verification.json").read_bytes())
        self.assertTrue(proof["completeNaturalArchive"])
        self.assertFalse(proof["ownerStreamReady"])
        self.assertTrue(proof["reproduced"])
        self.assertTrue(proof["alteredLedgerRejected"])
        report = json.loads((output / "intake-result.json").read_bytes())
        episode, missing, excluded = report["episodes"]
        self.assertEqual(episode["id"], revision["episode"])
        self.assertRegex(episode["archiveSHA256"], r"^[0-9a-f]{64}$")
        self.assertEqual(episode["archive"]["lineage"]["linkedPullRequests"],
                         [{"provider": "microcks/microcks", "number": 99}])
        self.assertEqual(episode["costGaps"], [])
        self.assertEqual(len(episode["archive"]["checks"][0]["report"]["attempts"]), 3)
        self.assertIn("original frozen enrollment unavailable", missing["exclusions"])
        self.assertEqual(excluded["exclusions"], ["target branch outside the reviewed policy"])
        self.assertNotIn("synthetic-control-payload", result.stdout + result.stderr)
        self.assertIn(b"1234567890.1234567890123456789", (output / "intake-result.json").read_bytes())

    def complete_fixture(self):
        bundle = self.bundle
        raw = bundle.ledger["revisions"][0]
        record = bundle.index["revisions"][0]
        producer = "fixture-worker"
        target = "catalog"
        registration = {
            "id": "continuation", "owner": "fixture-owner", "consumer": bundle.ledger["consumer"],
            "consumerRevision": "9" * 64, "assertion": "retrieves seeded record",
            "assertionRevision": "9" * 64, "runner": producer, "provider": bundle.ledger["provider"],
            "target": target, "disclosure": {"audience": ["fixture-reviewers"], "fields": ["outcome"]},
        }
        registration_ref = bundle.record("registration.json", registration)
        receipt = {"registrationRevision": registration_ref["sha256"].removeprefix("sha256:"), "registration": registration}
        store = self.work / "registry"
        store.mkdir()
        write_json(store / "index.json", {"version": 2, "publications": [[receipt]]})
        registry = ["--store", store, "--provider", bundle.ledger["provider"], "--target", target]
        snapshot = self.native(["registration", "discover", *registry], raw["pullRequest"])
        identity = f"fixture-owner/{bundle.ledger['consumer']}/continuation"
        scenario = {"configuration": {"locale": "C"}, "startingConditions": {"seed": "fixture"}}
        seed = bundle.record("seed.json", {"synthetic": "seed"})
        environment = bundle.record("environment.json", {"synthetic": "environment"})
        links = [{"provider": "microcks/microcks", "number": 99}]
        frozen = {
            "pullRequest": raw["pullRequest"], "base": raw["base"], "baselineSHA256": "c" * 64,
            "candidateSHA256": "d" * 64, "snapshot": snapshot,
            "lineage": {"cohort": "natural", "enrolledAt": "2026-01-01T10:01:00Z", "linkedPullRequests": links},
            "eligible": [{
                "registrationIdentity": identity, "required": True, "criticality": "critical",
                "prerequisites": [], "seed": seed["sha256"], "environment": environment["sha256"], "scenario": scenario,
            }],
        }
        runner = self.work / "fixture-runner.py"
        runner.write_text("""import json, sys
request = json.load(sys.stdin)
registration = request["receipt"]["registration"]
attempts = []
for name, side, outcome in [("before", "baseline", "passed"), ("after", "candidate", "failed"),
                            ("retry", "candidate", "failed")]:
    attempts.append({"attemptID": name, "side": side, "outcome": outcome, "mode": "live",
                     "producer": registration["runner"], "requestID": request["requestID"],
                     "providerSHA256": request[side + "SHA256"], "consumerRevision": registration["consumerRevision"],
                     "assertionRevision": registration["assertionRevision"], "output": "synthetic-control-payload",
                     **request["scenario"]})
json.dump({"attempts": attempts}, sys.stdout)
""")
        routes = self.work / "routes.json"
        write_json(routes, [{
            "owner": registration["owner"], "consumer": registration["consumer"], "runner": producer,
            "command": [sys.executable, str(runner)],
        }])
        request = {key: frozen[key] for key in ("pullRequest", "base", "baselineSHA256", "candidateSHA256")}
        live = self.native(["live", *registry, "--routes", routes, "--evidence", self.work / "live"],
                           {**request, "registrationIdentity": identity, "scenario": scenario})
        completed = "2026-01-01T11:00:00Z"
        archive = self.native(["benchmark", "archive"],
                              {**frozen, "completedAt": completed, "observations": [{"report": live}]})
        split = self.native(["benchmark", "split"], {"episodes": [archive]})
        episode = split["groups"][0]["episodes"][0]["id"]
        original_cost = bundle.record("cost-receipt.json", {"syntheticBillingRecord": True})
        costs = [{"kind": "attempt", "recordID": attempt, "producer": producer,
                  "attemptID": attempt, "paidMilliseconds": 10} for attempt in ("before", "after", "retry")]
        costs.append({"kind": "setup", "recordID": "setup", "environment": environment["sha256"], "paidMilliseconds": 0})
        costs.extend({"kind": "selector", "recordID": selector, "selector": selector, "paidMilliseconds": 0}
                     for selector in ("declared-dependency", "shape-sampling", "recent-failure", "argus", "full-control"))
        build = {}
        for side, source_revision in (("baseline", raw["base"]), ("candidate", raw["pullRequest"]["head"])):
            build[side] = bundle.record(f"{side}.json", {
                "side": side, "revision": source_revision, "ociManifest": "sha256:" + frozen[f"{side}SHA256"],
            })
        pair_receipt = bundle.record("build-receipt.json", {
            side: json.loads((bundle.root / entry["path"]).read_bytes()) for side, entry in build.items()
        })
        raw.update({"buildReceipt": pair_receipt["sha256"], "linkedPullRequests": links})
        record.pop("reason")
        record.update({"buildReceipt": pair_receipt, "linkedPullRequests": links})
        report_path = bundle.root / "final-report.json"
        report_bytes = (json.dumps(live).replace('"synthetic-control-payload"', "1234567890.1234567890123456789", 1) + "\n").encode()
        report_path.write_bytes(report_bytes)
        record["enrollment"] = {
            "frozen": bundle.record("frozen-enrollment.json", frozen),
            "baselineBuildReceipt": build["baseline"], "candidateBuildReceipt": build["candidate"],
            "registrations": [{
                "document": registration_ref,
                "signature": bundle.record("signature.json", {"synthetic": True}),
                "publicationReceipt": bundle.record("publication.json", receipt),
            }],
            "discovery": bundle.record("discovery.json", snapshot),
            "runnerBuildReceipt": bundle.record("runner-build.json", {"synthetic": True}),
            "enrollmentReview": bundle.record("enrollment-review.json", {"synthetic": True}),
            "mergeEvidence": bundle.record("merge-event.json", {
                "number": raw["pullRequest"]["number"], "base": raw["base"], "head": raw["pullRequest"]["head"],
                "state": "closed", "merged": True, "mergedAt": "2026-01-01T10:30:00Z",
            }),
            "mergedAt": "2026-01-01T10:30:00Z",
            "files": [seed, environment],
            "reports": [{"path": report_path.name, "sha256": digest(report_bytes)}],
            "completion": {"record": bundle.record("completion.json", {"synthetic": True}), "at": completed},
            "paid": {"receipt": original_cost, "export": bundle.record("paid-export.json", {
                "episode": episode, "workflow": bundle.index["workflow"], "workerClass": bundle.index["workerClass"],
                "source": original_cost["sha256"], "records": costs,
            })},
        }
        return {"episode": episode}

    def add_other_revisions(self):
        bundle = self.bundle
        for seq, kind, reason in ((2, "eligible", "original frozen enrollment unavailable"),
                                  (3, "excluded", "target branch outside the reviewed policy")):
            event = bundle.record(f"event-{seq}.json", {"originalSyntheticEvent": seq})
            linked = [{"provider": "microcks/microcks", "number": 44}] if seq == 3 else []
            row = {
                "sequence": seq, "pullRequest": {"number": 101 + seq, "head": str(seq) * 40}, "base": "b" * 40,
                "observedAt": f"2026-01-01T10:0{seq}:00Z", "event": event["sha256"],
                "mode": "historical", "eligibility": kind, "linkedPullRequests": linked,
            }
            if kind == "excluded":
                row["reason"] = reason
            bundle.ledger["revisions"].append(row)
            bundle.index["revisions"].append({
                "sequence": seq, "event": event,
                "eligibilityDecision": bundle.record(f"decision-{seq}.json", {"eligibility": kind}),
                "lineageReview": bundle.record(f"lineage-{seq}.json", {"known": linked}),
                "eligibility": kind, "linkedPullRequests": linked, "reason": reason,
            })
        bundle.ledger["throughSequence"] = bundle.index["throughSequence"] = 3
        closing = bundle.record("closing-event.json", {"originalSyntheticEvent": "same-build retry"})
        bundle.index["closingEvent"] = closing
        bundle.index["closingCursor"] = bundle.record("closing.json", {"through": 3, "event": closing["sha256"]})
        bundle.index["sourceExport"] = bundle.record("export.json", {"originalSyntheticEvents": [1, 2, 3]})

    def native(self, command, input_doc):
        result = subprocess.run([RV, *command], input=json.dumps(input_doc), capture_output=True, text=True, check=False)
        self.assertEqual(result.returncode, 0, result.stderr)
        return json.loads(result.stdout)

    def test_custodian_record_from_inside_the_bundle_is_rejected(self):
        self.bundle.owner = self.bundle.owner.rename(self.bundle.root / "approval.json")
        result = self.bundle.verify(sys.executable)

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("retained separately", result.stderr)
        self.assertFalse(self.bundle.output.exists())

    @unittest.skipUnless(RV, "set RV_INTAKE_CLI to the binary built from reviewed draft PR #61")
    def test_late_enrollment_blocks_before_reading_any_control_report(self):
        self.complete_fixture()
        enrollment = self.bundle.index["revisions"][0]["enrollment"]
        enrollment["mergedAt"] = "2026-01-01T10:01:00Z"
        file = enrollment["mergeEvidence"]["path"]
        merge = json.loads((self.bundle.root / file).read_bytes())
        merge["mergedAt"] = enrollment["mergedAt"]
        enrollment["mergeEvidence"] = self.bundle.record(file, merge)
        (self.bundle.root / enrollment["reports"][0]["path"]).unlink()
        self.bundle.approve_fixture()

        result = self.bundle.verify(RV)

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("enrollment must precede the original merge", result.stderr)
        self.assertFalse(self.bundle.output.exists())

    @unittest.skipUnless(RV, "set RV_INTAKE_CLI to the binary built from reviewed draft PR #61")
    def test_cost_export_must_name_original_receipt(self):
        self.complete_fixture()
        paid = self.bundle.index["revisions"][0]["enrollment"]["paid"]
        paid["receipt"] = self.bundle.record("wrong-receipt.json", {"synthetic": "another run"})
        self.bundle.approve_fixture()

        result = self.bundle.verify(RV)

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("cost export does not match the original cost receipt", result.stderr)
        self.assertFalse(self.bundle.output.exists())

    @unittest.skipUnless(RV, "set RV_INTAKE_CLI to the binary built from reviewed draft PR #61")
    def test_another_executable_fails_the_independent_intake_pin(self):
        result = self.bundle.verify(sys.executable)

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("reviewed intake executable digest", result.stderr)
        self.assertFalse(self.bundle.output.exists())

    @unittest.skipUnless(RV, "set RV_INTAKE_CLI to the binary built from reviewed draft PR #61")
    def test_merge_claim_must_agree_with_original_provider_status(self):
        self.complete_fixture()
        self.bundle.index["revisions"][0]["enrollment"]["mergedAt"] = "2026-01-01T11:00:00Z"
        self.bundle.approve_fixture()

        result = self.bundle.verify(RV)

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("merge time does not match the original provider status", result.stderr)
        self.assertFalse(self.bundle.output.exists())
