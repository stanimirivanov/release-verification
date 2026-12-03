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
        policy = self.record("policy.json", {"synthetic": True})
        self.index = {
            "version": 1,
            "firstSequence": 1,
            "throughSequence": 1,
            "ciPolicy": policy,
            "independenceReview": self.record("independence.json", {"pair": PAIR}),
            "workflowReview": self.record("workflow.json", {"synthetic": True}),
            "workflow": "synthetic/workflow@fixed-revision",
            "workerClass": "synthetic-worker",
            "revisions": [],
        }
        self.ledger = {
            "provider": "microcks/microcks",
            "consumer": "stanimirivanov/release-verification",
            "ciPolicy": policy["sha256"],
            "firstSequence": 1,
            "throughSequence": 1,
            "revisions": [],
        }
        self.events = []
        self.add_revision(101, "a" * 40, "2026-01-01T10:00:00Z", "eligible",
                          "original frozen enrollment unavailable", [])
        self.retain_source()
        self.approve_fixture()

    def record(self, name, value):
        return {"path": name, "sha256": digest(write_json(self.root / name, value))}

    def add_revision(self, number, head, observed, eligibility, reason, links):
        seq = len(self.ledger["revisions"]) + 1
        row = {
            "sequence": seq, "pullRequest": {"number": number, "head": head}, "base": "b" * 40,
            "observedAt": observed, "mode": "historical", "eligibility": eligibility, "linkedPullRequests": links,
        }
        event = {"cursor": f"delivery-{seq}", "number": number, "head": head, "base": row["base"],
                 "observedAt": observed}
        original = self.add_event(event, "revision", seq)
        row["event"] = original["sha256"]
        if eligibility == "excluded":
            row["reason"] = reason
        self.ledger["revisions"].append(row)
        self.index["revisions"].append({
            "sequence": seq, "event": original, "eligibility": eligibility, "linkedPullRequests": links, "reason": reason,
        })
        self.ledger["throughSequence"] = self.index["throughSequence"] = seq
        self.review_revision(seq)

    def add_event(self, event, kind, sequence=None, **extra):
        reference = self.record(f"event-{event['cursor']}.json", event)
        self.events.append((event, {"kind": kind, "event": reference, **extra}))
        if sequence is not None:
            self.events[-1][1]["sequence"] = sequence
        return reference

    def retain_source(self):
        through = self.ledger["throughSequence"]
        closing_event, closing_entry = self.events[-1]
        opening_cursor = "delivery-before-window"
        closing_cursor = closing_event["cursor"]
        self.index["sourceEvents"] = [entry for _, entry in self.events]
        self.index["openingCursor"] = self.record("opening.json", {"after": 0, "cursor": opening_cursor})
        self.index["closingEvent"] = closing_entry["event"]
        self.index["closingCursor"] = self.record("closing.json", {
            "through": through, "cursor": closing_cursor, "event": closing_entry["event"]["sha256"],
        })
        self.index["sourceExport"] = self.record("export.json", {
            "provider": self.ledger["provider"], "after": opening_cursor, "through": closing_cursor,
            "events": [event for event, _ in self.events],
        })

    def review_revision(self, sequence):
        row = self.ledger["revisions"][sequence - 1]
        entry = self.index["revisions"][sequence - 1]
        coordinate = {key: row[key] for key in ("sequence", "pullRequest", "base", "event")}
        review = {**coordinate, "provider": self.ledger["provider"], "reviewedAt": row["observedAt"]}
        entry["eligibilityDecision"] = self.record(f"decision-{sequence}.json", {
            **review, "ciPolicy": self.ledger["ciPolicy"], "eligibility": row["eligibility"],
            **({"reason": row["reason"]} if "reason" in row else {}),
        })
        entry["lineageReview"] = self.record(f"lineage-{sequence}.json", {
            **review, "linkedPullRequests": row["linkedPullRequests"],
        })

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
    def test_source_export_must_include_original_revision(self):
        source = json.loads((self.bundle.root / "export.json").read_bytes())
        source["events"].clear()
        self.bundle.index["sourceExport"] = self.bundle.record("export.json", source)
        self.bundle.index["sourceEvents"] = []
        self.bundle.approve_fixture()

        result = self.bundle.verify(RV)

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("source export", result.stderr)
        self.assertFalse(self.bundle.output.exists())

    @unittest.skipUnless(RV, "set RV_INTAKE_CLI to the binary built from reviewed draft PR #61")
    def test_eligibility_decision_must_name_the_exact_source_revision(self):
        entry = self.bundle.index["revisions"][0]
        entry["eligibilityDecision"] = self.bundle.record("another-decision.json", {"eligibility": "eligible"})
        self.bundle.approve_fixture()

        result = self.bundle.verify(RV)

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("eligibility decision", result.stderr)
        self.assertFalse(self.bundle.output.exists())

    @unittest.skipUnless(RV, "set RV_INTAKE_CLI to the binary built from reviewed draft PR #61")
    def test_closure_requires_an_ascii_rfc3339_zone_with_valid_minutes(self):
        approval = json.loads(self.bundle.owner.read_bytes())
        approval["closedAt"] = "2026-01-01T12:00:00+00:60"
        write_json(self.bundle.owner, approval)

        result = self.bundle.verify(RV)

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("RFC 3339 timestamp", result.stderr)
        self.assertFalse(self.bundle.output.exists())

    @unittest.skipUnless(RV, "set RV_INTAKE_CLI to the binary built from reviewed draft PR #61")
    def test_output_is_invisible_if_writing_the_proof_fails(self):
        inject_write_failure = """
import pathlib, runpy, sys
original = pathlib.Path.open
def fail_proof_write(self, mode="r", *args, **kwargs):
    if mode == "xb" and self.name == "verification.json":
        raise OSError("fixture: failed to write the verification proof")
    return original(self, mode, *args, **kwargs)
pathlib.Path.open = fail_proof_write
sys.argv = sys.argv[1:]
runpy.run_path(sys.argv[0], run_name="__main__")
"""
        result = subprocess.run(
            [sys.executable, "-c", inject_write_failure, SCRIPT, "--evidence", self.bundle.root,
             "--approval", self.bundle.owner, "--rv", RV, "--out", self.bundle.output],
            capture_output=True, text=True, check=False,
        )

        self.assertNotEqual(result.returncode, 0)
        self.assertFalse(self.bundle.output.exists())
        self.assertEqual(list(self.work.glob(".microcks-intake-*")), [])

    @unittest.skipUnless(RV, "set RV_INTAKE_CLI to the binary built from reviewed draft PR #61")
    def test_output_does_not_replace_a_directory_claimed_during_replay(self):
        inject_competing_directory = """
import pathlib, runpy, sys
original = pathlib.Path.open
def claim_destination(self, mode="r", *args, **kwargs):
    if mode == "xb" and self.name == "verification.json":
        pathlib.Path(sys.argv[-1]).mkdir()
    return original(self, mode, *args, **kwargs)
pathlib.Path.open = claim_destination
sys.argv = sys.argv[1:]
runpy.run_path(sys.argv[0], run_name="__main__")
"""
        result = subprocess.run(
            [sys.executable, "-c", inject_competing_directory, SCRIPT, "--evidence", self.bundle.root,
             "--approval", self.bundle.owner, "--rv", RV, "--out", self.bundle.output],
            capture_output=True, text=True, check=False,
        )

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("unable to publish the complete output", result.stderr)
        self.assertEqual(list(self.bundle.output.iterdir()), [])
        self.assertEqual(list(self.work.glob(".microcks-intake-*")), [])

    @unittest.skipUnless(RV, "set RV_INTAKE_CLI to the binary built from reviewed draft PR #61")
    def test_export_mapping_and_timestamp_record_bind_native_provider_bytes(self):
        bundle = self.bundle
        self.complete_fixture()
        raw, entry = bundle.events[0]
        delivery = {"id": raw["cursor"], "pull_request": {
            "number": raw["number"], "base": {"sha": raw["base"]}, "head": {"sha": raw["head"]},
        }}
        event = bundle.record("delivery.json", delivery)
        bundle.ledger["revisions"][0]["event"] = event["sha256"]
        bundle.index["revisions"][0]["event"] = event
        bundle.review_revision(1)
        entry["event"] = event
        entry["eventTime"] = {
            "event": event["sha256"],
            "record": bundle.record("original-delivery-time.json", {"event": {"deliveredAt": raw["observedAt"]}}),
            "observedAtPath": ["event", "deliveredAt"],
        }
        bundle.index["sourceExport"] = bundle.record("original-provider-export.json", {
            "repository": bundle.ledger["provider"],
            "window": {"from": "delivery-before-window", "until": raw["cursor"]},
            "page": {"deliveries": [delivery]},
        })
        bundle.index["sourceMapping"] = {"provider": ["repository"], "opening": ["window", "from"],
                                         "closing": ["window", "until"], "events": ["page", "deliveries"],
                                         "cursor": ["id"], "revision": ["pull_request"]}
        bundle.index["closingEvent"] = event
        bundle.index["closingCursor"] = bundle.record("closing.json", {
            "through": 1, "cursor": raw["cursor"], "event": event["sha256"],
        })
        enrollment = bundle.index["revisions"][0]["enrollment"]
        del enrollment["mergedAt"]
        enrollment["observedOpenAt"] = "2026-01-01T10:02:00Z"
        enrollment["mergeEvidence"] = bundle.record("upstream-before-setup.json", {
            "number": raw["number"], "state": "open", "draft": False, "merged": False,
            "base": raw["base"], "head": raw["head"], "source": bundle.ledger["provider"],
        })
        enrollment["mergeEvidenceTime"] = {
            "event": enrollment["mergeEvidence"]["sha256"],
            "record": bundle.record("original-job-timestamp.json", {"checkedAt": enrollment["observedOpenAt"]}),
            "observedAtPath": ["checkedAt"],
        }
        bundle.approve_fixture()

        result = bundle.verify(RV)

        self.assertEqual(result.returncode, 0, result.stderr)
        proof = json.loads((bundle.output / "verification.json").read_bytes())
        self.assertTrue(proof["completeNaturalArchive"])

    @unittest.skipUnless(RV, "set RV_INTAKE_CLI to the binary built from reviewed draft PR #61")
    def test_last_distinct_revision_cannot_replace_the_closing_retry(self):
        self.complete_fixture()
        self.add_other_revisions()
        previous, entry = self.bundle.events[-2]
        self.bundle.index["closingEvent"] = entry["event"]
        self.bundle.index["closingCursor"] = self.bundle.record("closing.json", {
            "through": 3, "cursor": previous["cursor"], "event": entry["event"]["sha256"],
        })
        self.bundle.approve_fixture()

        result = self.bundle.verify(RV)

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("source export does not match the approved opening and closing cursors", result.stderr)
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

    def complete_fixture(self, *, changed_signed_document=False, unacknowledged_signed_change=False):
        bundle = self.bundle
        raw = bundle.ledger["revisions"][0]
        record = bundle.index["revisions"][0]
        producer = "fixture-worker"
        target = "catalog"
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
        runner_bytes = runner.read_bytes()
        runner_pin = digest(runner_bytes)
        registration = {
            "id": "continuation", "owner": "fixture-owner", "consumer": bundle.ledger["consumer"],
            "consumerRevision": runner_pin.removeprefix("sha256:"), "assertion": "retrieves seeded record",
            "assertionRevision": runner_pin.removeprefix("sha256:"), "runner": producer, "provider": bundle.ledger["provider"],
            "target": target, "disclosure": {"audience": ["fixture-reviewers"], "fields": ["outcome"]},
        }
        signed = {"changes": [
            {"registration": registration, "predecessor": "e" * 64},
        ]} if unacknowledged_signed_change else registration
        if changed_signed_document:
            signed = {**registration, "consumerRevision": "f" * 64}
        registration_ref = bundle.record("registration.json", signed)
        revision = registration_ref["sha256"].removeprefix("sha256:")
        receipt = {"registrationRevision": revision, "registration": registration}
        publication = {"publicationRevision": revision, "changes": [receipt]} if unacknowledged_signed_change else receipt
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
        bundle.review_revision(1)
        report_path = bundle.root / "final-report.json"
        report_bytes = (json.dumps(live).replace('"synthetic-control-payload"', "1234567890.1234567890123456789", 1) + "\n").encode()
        report_path.write_bytes(report_bytes)
        # Keep the original jq-style enrollment and final report on the same JSON number tokens.
        completion = (json.dumps({**frozen, "completedAt": completed})[:-1].encode()
                      + b', "observations":[{"report":' + report_bytes + b'}]}\n')
        (bundle.root / "enrollment.json").write_bytes(completion)
        frozen_ref = bundle.record("frozen-enrollment.json", frozen)
        runner_build = b"synthetic fixture build metadata\n"
        (bundle.root / "runner-build.txt").write_bytes(runner_build)
        (bundle.root / runner.name).write_bytes(runner_bytes)
        record["enrollment"] = {
            "frozen": frozen_ref,
            "baselineBuildReceipt": build["baseline"], "candidateBuildReceipt": build["candidate"],
            "registrations": [{
                "document": registration_ref,
                "signature": bundle.record("signature.json", {"synthetic": True}),
                "publicationReceipt": bundle.record("publication.json", publication),
            }],
            "discovery": bundle.record("discovery.json", snapshot),
            "runnerBuildReceipt": {"path": "runner-build.txt", "sha256": digest(runner_build)},
            "runnerBinary": {"path": runner.name, "sha256": runner_pin},
            "runnerReview": bundle.record("runner-review.json", {
                "runner": producer, "runnerSHA256": runner_pin, "buildReceipt": digest(runner_build),
                "frozenSHA256": frozen_ref["sha256"],
            }),
            "enrollmentReview": bundle.record("enrollment-review.json", {
                "approvedSHA256": frozen_ref["sha256"].removeprefix("sha256:"),
            }),
            "mergeEvidence": bundle.record("merge-event.json", {
                "number": raw["pullRequest"]["number"], "base": raw["base"], "head": raw["pullRequest"]["head"],
                "state": "closed", "merged": True, "mergedAt": "2026-01-01T10:30:00Z",
            }),
            "mergedAt": "2026-01-01T10:30:00Z",
            "files": [seed, environment],
            "reports": [{"path": report_path.name, "sha256": digest(report_bytes)}],
            "completion": {"record": {"path": "enrollment.json", "sha256": digest(completion)}, "at": completed},
            "paid": {"receipt": original_cost, "export": bundle.record("paid-export.json", {
                "episode": episode, "workflow": bundle.index["workflow"], "workerClass": bundle.index["workerClass"],
                "source": original_cost["sha256"], "records": costs,
            })},
        }
        return {"episode": episode}

    def add_other_revisions(self):
        bundle = self.bundle
        bundle.add_revision(103, "2" * 40, "2026-01-01T10:02:00Z", "eligible",
                            "original frozen enrollment unavailable", [])
        bundle.add_revision(104, "3" * 40, "2026-01-01T10:03:00Z", "excluded",
                            "target branch outside the reviewed policy", [{"provider": "microcks/microcks", "number": 44}])
        bundle.add_event({"cursor": "retry", "number": 101, "head": "a" * 40, "base": "b" * 40,
                          "observedAt": "2026-01-01T10:04:00Z"},
                         "retry", 1, buildReceipt=bundle.index["revisions"][0]["buildReceipt"])
        bundle.retain_source()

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
    def test_protected_registration_fields_and_transitions_must_match_receipt(self):
        for changed in ("changed_signed_document", "unacknowledged_signed_change"):
            with self.subTest(changed=changed), tempfile.TemporaryDirectory() as work:
                self.work = Path(work)
                self.bundle = EvidenceBundle(self.work)
                self.complete_fixture(**{changed: True})
                self.bundle.approve_fixture()

                result = self.bundle.verify(RV)

                self.assertNotEqual(result.returncode, 0)
                self.assertIn("publication receipt does not match the signed document", result.stderr)
                self.assertFalse(self.bundle.output.exists())

    @unittest.skipUnless(RV, "set RV_INTAKE_CLI to the binary built from reviewed draft PR #61")
    def test_frozen_bytes_must_match_original_enrollment_approval(self):
        self.complete_fixture()
        enrollment = self.bundle.index["revisions"][0]["enrollment"]
        enrollment["enrollmentReview"] = self.bundle.record("different-approval.json", {"approvedSHA256": "a" * 64})
        self.bundle.approve_fixture()

        result = self.bundle.verify(RV)

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("enrollment approval does not match the frozen bytes", result.stderr)
        self.assertFalse(self.bundle.output.exists())

    @unittest.skipUnless(RV, "set RV_INTAKE_CLI to the binary built from reviewed draft PR #61")
    def test_runner_build_evidence_must_match_the_frozen_registration_pins(self):
        self.complete_fixture()
        enrollment = self.bundle.index["revisions"][0]["enrollment"]
        enrollment["runnerBuildReceipt"] = self.bundle.record("different-runner-build.json", {"synthetic": True})
        self.bundle.approve_fixture()

        result = self.bundle.verify(RV)

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("runner review does not match the original build receipt", result.stderr)
        self.assertFalse(self.bundle.output.exists())

    @unittest.skipUnless(RV, "set RV_INTAKE_CLI to the binary built from reviewed draft PR #61")
    def test_index_completion_must_match_original_enrollment(self):
        self.complete_fixture()
        enrollment = self.bundle.index["revisions"][0]["enrollment"]
        enrollment["completion"]["at"] = "2026-01-01T11:15:00Z"
        self.bundle.approve_fixture()

        result = self.bundle.verify(RV)

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("completion time does not match the original enrollment", result.stderr)
        self.assertFalse(self.bundle.output.exists())

    @unittest.skipUnless(RV, "set RV_INTAKE_CLI to the binary built from reviewed draft PR #61")
    def test_frozen_enrollment_cannot_supply_a_native_completion_alias(self):
        self.complete_fixture()
        enrollment = self.bundle.index["revisions"][0]["enrollment"]
        ref = enrollment["frozen"]
        frozen = json.loads((self.bundle.root / ref["path"]).read_bytes())
        frozen["CompletedAt"] = enrollment.pop("completion")["at"]
        enrollment["frozen"] = self.bundle.record(ref["path"], frozen)
        self.bundle.approve_fixture()

        result = self.bundle.verify(RV)

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("outcome-free enrollment", result.stderr)
        self.assertFalse(self.bundle.output.exists())

    @unittest.skipUnless(RV, "set RV_INTAKE_CLI to the binary built from reviewed draft PR #61")
    def test_report_cannot_supply_a_native_outcome_alias(self):
        self.complete_fixture()
        enrollment = self.bundle.index["revisions"][0]["enrollment"]
        for ref in (enrollment["reports"][0], enrollment["completion"]["record"]):
            file = self.bundle.root / ref["path"]
            data = file.read_bytes().replace(b'"outcome":', b'"Outcome":', 1)
            file.write_bytes(data)
            ref["sha256"] = digest(data)
        self.bundle.approve_fixture()

        result = self.bundle.verify(RV)

        self.assertNotEqual(result.returncode, 0)
        self.assertIn("final report attempt uses an invalid field name", result.stderr)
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


if __name__ == "__main__":
    if not RV or not Path(RV).is_file() or not os.access(RV, os.X_OK):
        sys.exit("RV_INTAKE_CLI must point to an executable reviewed intake binary")

    suite = unittest.defaultTestLoader.loadTestsFromTestCase(MicrocksSourceLedgerTest)
    result = unittest.TextTestRunner(verbosity=2).run(suite)
    if result.skipped:
        sys.exit(f"Synthetic Microcks ledger suite skipped {len(result.skipped)} test(s)")
    if result.testsRun == 0:
        sys.exit("No synthetic Microcks ledger tests ran")
    sys.exit(0 if result.wasSuccessful() else 1)
