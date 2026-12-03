#!/usr/bin/env python3
"""Verify restricted Microcks custody inputs and replay the reviewed native intake."""

import argparse
import base64
from datetime import datetime
from decimal import Decimal
import hashlib
import json
import os
from pathlib import Path
import re
import resource
import subprocess
import sys
import tempfile


PROVIDER = "microcks/microcks"
CONSUMER = "stanimirivanov/release-verification"
PAIR = f"{PROVIDER} → {CONSUMER}"
DIGEST = re.compile(r"sha256:[0-9a-f]{64}")
REVISION = re.compile(r"(?:[0-9a-f]{40}|[0-9a-f]{64})")
INTAKE_REVISION = "bd935720da45b050b95dcba8216e3dc2980edfde"
MAX_INTAKE_OUTPUT = 128 * 1024 * 1024
INTAKE_TIMEOUT = 120


class VerificationError(Exception):
    pass


class OriginalJSON(bytes):
    """JSON validated for framing while retaining original report number tokens."""


def require(condition, message):
    if not condition:
        raise VerificationError(message)


def digest(data):
    return "sha256:" + hashlib.sha256(data).hexdigest()


def read_file(path, label):
    try:
        require(path.is_file(), f"{label} must be a regular file")
        return path.read_bytes()
    except OSError:
        raise VerificationError(f"{label} is unavailable") from None


def unique_object(entries):
    value = {}
    for key, item in entries:
        require(key not in value, "duplicate JSON key")
        value[key] = item
    return value


def invalid_constant(_):
    raise VerificationError("nonfinite JSON value")


def document(data, label):
    try:
        value = json.loads(data, object_pairs_hook=unique_object, parse_float=Decimal, parse_constant=invalid_constant)
    except (ValueError, VerificationError):
        raise VerificationError(f"{label} must contain one unambiguous JSON object") from None
    require(isinstance(value, dict), f"{label} must contain one JSON object")
    return value


def bound_bytes(path, expected, label):
    data = read_file(path, label)
    require(isinstance(expected, str) and DIGEST.fullmatch(expected) and digest(data) == expected,
            f"{label} digest does not match the retained reference")
    return data


def instant(value, label):
    match = isinstance(value, str) and re.fullmatch(
        r"(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})(?:\.(\d{1,9}))?(Z|[+-]\d{2}:\d{2})", value
    )
    require(match, f"{label} must be an RFC 3339 timestamp")
    seconds, fraction, zone = match.groups()
    try:
        return (datetime.fromisoformat(seconds + zone.replace("Z", "+00:00")), (fraction or "").ljust(9, "0"))
    except ValueError:
        raise VerificationError(f"{label} is invalid") from None


def text(value):
    return isinstance(value, str) and bool(value.strip())


def reference(root, entry, label):
    require(isinstance(entry, dict) and set(entry) == {"path", "sha256"} and text(entry["path"]),
            f"{label} requires a restricted path and SHA-256 reference")
    path = Path(entry["path"])
    target = (root / path).resolve()
    require(not path.is_absolute() and ".." not in path.parts and target.is_relative_to(root),
            f"{label} must resolve within the restricted evidence directory")
    return bound_bytes(target, entry["sha256"], label)


def load_custody(args):
    root, approval_path, output = (path.resolve() for path in (args.evidence, args.approval, args.out))
    require(not approval_path.is_relative_to(root), "custodian approval must be retained separately")
    require(not output.is_relative_to(root) and not args.out.exists(), "output must be a new directory outside the evidence")
    approval = document(read_file(approval_path, "custodian approval"), "custodian approval")
    require(approval.get("version") == 1 and approval.get("evidenceKind") in ("owner", "synthetic")
            and approval.get("pair") == PAIR and approval.get("decision") == "approved" and text(approval.get("authority")),
            "custodian approval must identify the authority and evidence kind for this pair")
    closed_at = instant(approval.get("closedAt"), "closure time")
    require(closed_at < instant(approval.get("outcomesReleasedAt"), "outcome release time"),
            "closure must precede release of outcomes to the intake operator")
    ledger_bytes = reference(root, {"path": "closed-ledger.json", "sha256": approval.get("ledgerSHA256")}, "closed ledger")
    index_bytes = reference(root, {"path": "evidence-index.json", "sha256": approval.get("evidenceIndexSHA256")}, "evidence index")
    return root, approval, closed_at, ledger_bytes, index_bytes


def sequence_span(record):
    start, end = record.get("firstSequence"), record.get("throughSequence")
    require(type(start) is int and type(end) is int and 1 <= start <= end + 1,
            "source window requires consecutive sequence bounds")
    return start, end


def check_coordinates(row, details, previous, closed_at):
    sequence = row["sequence"]
    label = f"sequence {sequence}"
    pr, base = row.get("pullRequest"), row.get("base")
    require(isinstance(pr, dict) and set(pr) <= {"number", "head", "capability"}
            and type(pr.get("number")) is int and pr["number"] > 0
            and ("capability" not in pr or isinstance(pr["capability"], str)
                 and (not pr["capability"] or re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_.-]*", pr["capability"])))
            and all(isinstance(value, str) and REVISION.fullmatch(value) for value in (pr.get("head"), base)),
            f"{label} requires an exact PR head and base")
    observed = instant(row.get("observedAt"), f"{label} observation time")
    require((previous is None or previous <= observed) and observed <= closed_at,
            f"{label} is outside the consecutive observation order or follows closure")
    require(row.get("mode") in ("historical", "prospective")
            and row.get("eligibility") in ("eligible", "excluded")
            and row["eligibility"] == details.get("eligibility"),
            f"{label} requires a matching reviewed policy decision")
    links = row.get("linkedPullRequests", [])
    require(isinstance(links, list) and links == details.get("linkedPullRequests")
            and all(isinstance(link, dict) and text(link.get("provider"))
                    and type(link.get("number")) is int and link["number"] > 0 for link in links),
            f"{label} requires matching reviewed lineage")
    if row["eligibility"] == "excluded":
        require(text(row.get("reason")) and row["reason"] == details.get("reason"),
                f"{label} requires the original policy exclusion reason")
    else:
        require(not row.get("reason"), f"{label} closed ledger cannot record a reason for reviewed eligibility")
    return observed


def evidence_document(root, evidence, field, label):
    label = f"{label} {field}"
    return document(reference(root, evidence.get(field), label), label)


def provider_revision(status, side):
    value = status.get(side)
    return value.get("sha") if isinstance(value, dict) else value


def verify_premerge(root, row, retained, enrolled_at, closed_at, label):
    status = evidence_document(root, retained, "mergeEvidence", label)
    require(status.get("number") == row["pullRequest"]["number"] and provider_revision(status, "base") == row["base"]
            and provider_revision(status, "head") == row["pullRequest"]["head"],
            f"{label} original provider status does not identify the enrolled revision")
    if "mergedAt" in retained:
        merged = instant(retained["mergedAt"], f"{label} merge time")
        original = status.get("mergedAt", status.get("merged_at"))
        require(status.get("state") == "closed" and status.get("merged") is True
                and instant(original, f"{label} original merge time") == merged,
                f"{label} merge time does not match the original provider status")
        require(enrolled_at < merged, f"{label} enrollment must precede the original merge")
    else:
        confirmed = instant(retained.get("observedOpenAt"), f"{label} open observation time")
        require(status.get("state") == "open" and status.get("merged") is False
                and instant(status.get("observedAt"), f"{label} original open observation time") == confirmed,
                f"{label} open observation does not match the original provider status")
        require(enrolled_at <= confirmed <= closed_at, f"{label} requires evidence the PR remained open at enrollment")


def verify_enrollment(root, row, details, retained, observed, closed_at, label):
    require(isinstance(retained, dict) and "buildReceipt" in row,
            f"{label} requires the original paired build receipt for enrollment")
    frozen = evidence_document(root, retained, "frozen", label)
    require(frozen.get("pullRequest") == row["pullRequest"] and frozen.get("base") == row["base"]
            and "observations" not in frozen and "completedAt" not in frozen,
            f"{label} requires the original outcome-free enrollment for the exact revision")
    pair_receipt = evidence_document(root, details, "buildReceipt", label)
    for side, expected in (("baseline", row["base"]), ("candidate", row["pullRequest"]["head"])):
        build = evidence_document(root, retained, f"{side}BuildReceipt", label)
        artifact = frozen.get(f"{side}SHA256")
        require(pair_receipt.get(side) == build and isinstance(artifact, str) and DIGEST.fullmatch("sha256:" + artifact)
                and build.get("side") == side and build.get("revision") == expected
                and build.get("ociManifest") == "sha256:" + artifact,
                f"{label} {side} build does not match the exact frozen revision and image")
    lineage = frozen.get("lineage")
    require(isinstance(lineage, dict) and lineage.get("cohort") == "natural"
            and lineage.get("linkedPullRequests", []) == row.get("linkedPullRequests", []),
            f"{label} frozen enrollment does not match natural lineage")
    enrolled_at = instant(lineage.get("enrolledAt"), f"{label} enrollment time")
    require(observed <= enrolled_at <= closed_at, f"{label} enrollment falls outside the reviewed source window")
    verify_premerge(root, row, retained, enrolled_at, closed_at, label)

    for field in ("enrollmentReview", "runnerBuildReceipt"):
        reference(root, retained.get(field), f"{label} {field}")
    snapshot = evidence_document(root, retained, "discovery", label)
    require(snapshot == frozen.get("snapshot") and snapshot.get("provider") == PROVIDER
            and snapshot.get("pullRequest") == row["pullRequest"],
            f"{label} trusted discovery does not match the original frozen snapshot")
    verify_registration(root, retained, snapshot, label)
    eligible, files = frozen.get("eligible"), retained.get("files")
    require(isinstance(eligible, list) and eligible and isinstance(files, list),
            f"{label} requires the frozen eligibility population and pinned files")
    primary = {item.get(field) for item in eligible if isinstance(item, dict)
               for field in ("seed", "environment") if isinstance(item.get(field), str)}
    indexed = set()
    for entry in files:
        reference(root, entry, f"{label} enrollment file")
        indexed.add(entry["sha256"])
    require(all(isinstance(item, dict) and text(item.get("seed")) and text(item.get("environment")) for item in eligible)
            and primary <= indexed, f"{label} pinned seeds and environments must resolve to retained bytes")
    return frozen


def verify_registration(root, retained, snapshot, label):
    signed = retained.get("registrations")
    require(isinstance(signed, list) and signed, f"{label} requires the protected registrations")
    acknowledged = []
    for entry in signed:
        require(isinstance(entry, dict), f"{label} registration references are invalid")
        reference(root, entry.get("document"), f"{label} registration document")
        reference(root, entry.get("signature"), f"{label} registration signature")
        receipts = evidence_document(root, entry, "publicationReceipt", label)
        revision = entry["document"]["sha256"].removeprefix("sha256:")
        if "changes" in receipts:
            require(receipts.get("publicationRevision") == revision, f"{label} publication does not match the signed document")
            receipts = receipts["changes"]
        else:
            receipts = [receipts]
        require(isinstance(receipts, list) and all(isinstance(item, dict) and item.get("registrationRevision") == revision
                for item in receipts), f"{label} publication receipt does not match the signed document")
        acknowledged.extend(receipts)
    obligations = snapshot.get("obligations")
    require(isinstance(obligations, list) and obligations and all(isinstance(item, dict)
            and {key: value for key, value in item.items() if key != "status"} in acknowledged for item in obligations),
            f"{label} trusted discovery contains an unacknowledged registration")


def attach_controls(root, revision, retained, label):
    reports = retained.get("reports")
    require(isinstance(reports, list), f"{label} requires an index of all retained final reports")
    frozen = revision["enrollment"]
    observations = []
    for report in reports:
        data = reference(root, report, f"{label} final report")
        document(data, f"{label} final report")
        observations.append({"report": OriginalJSON(data)})
    frozen["observations"] = observations
    if "completion" in retained:
        completed = retained["completion"]
        require(isinstance(completed, dict), f"{label} has an invalid completion record")
        reference(root, completed.get("record"), f"{label} completion receipt")
        require(instant(completed.get("at"), f"{label} completion time") >=
                instant(frozen["lineage"]["enrolledAt"], f"{label} enrollment time"),
                f"{label} completion precedes enrollment")
        frozen["completedAt"] = completed["at"]
    if "paid" in retained:
        paid = retained["paid"]
        require(isinstance(paid, dict), f"{label} has an invalid paid record")
        reference(root, paid.get("receipt"), f"{label} original cost receipt")
        export = evidence_document(root, paid, "export", label)
        require(export.get("source") == paid["receipt"]["sha256"],
                f"{label} cost export does not match the original cost receipt")
        revision["paidExport"] = export


def build_manifest(root, approval, closed_at, ledger_bytes, index_bytes):
    ledger, index = document(ledger_bytes, "closed ledger"), document(index_bytes, "evidence index")
    require(set(ledger) == {"provider", "consumer", "ciPolicy", "firstSequence", "throughSequence", "revisions"}
            and ledger.get("provider") == PROVIDER and ledger.get("consumer") == CONSUMER,
            "closed ledger must identify the Microcks pair")
    first, through = sequence_span(ledger)
    require(index.get("version") == 1 and sequence_span(index) == (first, through),
            "evidence index must cover the closed source window")
    rows, decisions = ledger.get("revisions"), index.get("revisions")
    require(isinstance(rows, list) and isinstance(decisions, list) and len(rows) == len(decisions) == through - first + 1,
            "evidence index must account for every source revision")
    for field in ("sourceExport", "ciPolicy", "independenceReview", "workflowReview"):
        reference(root, index.get(field), field)
    require(ledger.get("ciPolicy") == index["ciPolicy"]["sha256"], "closed ledger CI policy does not match the reviewed policy")
    require(text(index.get("workflow")) and text(index.get("workerClass")), "reviewed workflow and worker class are required")
    opening = evidence_document(root, index, "openingCursor", "source window")
    closing = evidence_document(root, index, "closingCursor", "source window")
    require(type(opening.get("after")) is int and opening["after"] == first - 1
            and type(closing.get("through")) is int and closing["through"] == through,
            "approved source cursors do not match the closed sequence bounds")
    if index.get("closingEvent") is not None:
        reference(root, index["closingEvent"], "original closing event")
        require(closing.get("event") == index["closingEvent"]["sha256"],
                "closing cursor does not match the original closing event")
    else:
        require(not rows and closing.get("event") is None, "nonempty window requires the original closing event")

    revisions = []
    controls = []
    observed = None
    for sequence, (row, details) in enumerate(zip(rows, decisions), first):
        require(isinstance(row, dict) and set(row) <= {"sequence", "pullRequest", "base", "observedAt", "event",
                "mode", "eligibility", "buildReceipt", "linkedPullRequests", "reason"} and isinstance(details, dict)
                and type(row.get("sequence")) is int and type(details.get("sequence")) is int
                and row["sequence"] == details["sequence"] == sequence,
                "every revision must have its original consecutive ordinal")
        observed = check_coordinates(row, details, observed, closed_at)
        label = f"sequence {sequence}"
        for field in ("event", "eligibilityDecision", "lineageReview"):
            reference(root, details.get(field), f"{label} {field}")
        require(row.get("event") == details["event"]["sha256"], f"{label} event does not match the closed ledger")
        if "buildReceipt" in row or "buildReceipt" in details:
            reference(root, details.get("buildReceipt"), f"{label} buildReceipt")
            require(row.get("buildReceipt") == details["buildReceipt"]["sha256"],
                    f"{label} build receipt does not match the closed ledger")

        revision = dict(row)
        enrolled = details.get("enrollment")
        if enrolled is not None:
            require(row["eligibility"] == "eligible", f"{label} cannot enroll a policy exclusion")
            frozen = verify_enrollment(root, row, details, enrolled, observed, closed_at, label)
            revision["enrollmentReview"] = enrolled["enrollmentReview"]["sha256"]
            revision["enrollment"] = frozen
            revision.pop("linkedPullRequests", None)
            controls.append((revision, enrolled, label))
        elif row["eligibility"] == "eligible":
            require(text(details.get("reason")), f"{label} requires a specific unavailable enrollment reason")
            revision["reason"] = details["reason"]
        revisions.append(revision)

    # Check every source decision and enrollment before reading restricted controls or metering.
    for revision, retained, label in controls:
        attach_controls(root, revision, retained, label)

    stream = {**ledger, "source": approval["ledgerSHA256"], "sourceLedger": base64.b64encode(ledger_bytes).decode(),
              "workflow": index["workflow"], "workerClass": index["workerClass"], "revisions": revisions}
    return {"evidenceKind": approval["evidenceKind"], "streams": [stream], "independentPairs": [
        {"pair": PAIR, "source": index["independenceReview"]["sha256"]}
    ]}


def encode_json(value):
    # Go retains JSON number tokens carried in native runner output. Embed that
    # validated object as-is so its archive identity matches the original report.
    if isinstance(value, OriginalJSON):
        return value
    if isinstance(value, dict):
        entries = (encode_json(key) + b":" + encode_json(value[key]) for key in sorted(value))
        return b"{" + b",".join(entries) + b"}"
    if isinstance(value, list):
        return b"[" + b",".join(encode_json(item) for item in value) + b"]"
    return json.dumps(value, ensure_ascii=False, allow_nan=False).encode()


def json_bytes(value):
    return encode_json(value) + b"\n"


def verify_executable(path, approval):
    reviewed = approval.get("reviewedIntake")
    require(isinstance(reviewed, dict) and reviewed.get("revision") == INTAKE_REVISION,
            "custodian record must pin the reviewed draft intake revision")
    executable = path.resolve()
    require(executable.is_file() and os.access(executable, os.X_OK), "reviewed intake executable is unavailable")
    with executable.open("rb") as file:
        observed = "sha256:" + hashlib.file_digest(file, "sha256").hexdigest()
    require(observed == reviewed.get("sha256"), "reviewed intake executable digest does not match the retained reference")
    return executable


def limit_intake_output():
    soft_limit, hard_limit = resource.getrlimit(resource.RLIMIT_FSIZE)
    limit = MAX_INTAKE_OUTPUT if soft_limit == resource.RLIM_INFINITY else min(MAX_INTAKE_OUTPUT, soft_limit)
    resource.setrlimit(resource.RLIMIT_FSIZE, (limit, hard_limit))


def native_intake(executable, output_parent, data):
    # The reviewed CLI only reads stdin. Keep even unexpected diagnostics off the terminal.
    with tempfile.TemporaryFile(dir=output_parent) as output, tempfile.TemporaryFile(dir=output_parent) as errors:
        try:
            process = subprocess.run([executable, "benchmark", "intake"], input=data, stdout=output, stderr=errors,
                                     check=False, timeout=INTAKE_TIMEOUT, preexec_fn=limit_intake_output,
                                     env={"LC_ALL": "C", "TZ": "UTC"})
        except subprocess.TimeoutExpired:
            raise VerificationError("native intake exceeded its local replay time limit") from None
        require(output.tell() < MAX_INTAKE_OUTPUT and errors.tell() < MAX_INTAKE_OUTPUT,
                "native intake exceeded its local output limit")
        output.seek(0)
        errors.seek(0)
        return process.returncode, output.read(), errors.read()


def replay(args, executable, approval, manifest, ledger_bytes):
    encoded = json_bytes(manifest)
    status, original, _ = native_intake(executable, args.out.parent, encoded)
    repeated_status, repeated, _ = native_intake(executable, args.out.parent, encoded)
    require(status == repeated_status == 0,
            "native intake failed; inspect the retained inputs with the reviewed CLI in the restricted store")
    require(original == repeated, "native intake produced different results on replay")
    result = document(original, "native intake result")
    require(result.get("evidenceKind") == approval["evidenceKind"] and isinstance(result.get("episodes"), list),
            "native intake did not retain the evidence kind and revision inventory")
    manifest["streams"][0]["sourceLedger"] = base64.b64encode(ledger_bytes + b"\n").decode()
    altered_status, _, rejection = native_intake(executable, args.out.parent, json_bytes(manifest))
    require(altered_status != 0 and b"source ledger bytes must match the retained source digest" in rejection,
            "native intake did not reject the altered ledger against the preserved closure digest")

    complete = any(
        row.get("archive") and row["archive"]["lineage"]["cohort"] == "natural"
        and row["archive"].get("controlComplete") and row["archive"].get("costsComplete")
        and row["archive"].get("completedAt") and not row["exclusions"] and row.get("paidExport")
        for row in result["episodes"]
    )
    proof = {
        "evidenceKind": approval["evidenceKind"],
        "source": approval["ledgerSHA256"],
        "evidenceIndex": approval["evidenceIndexSHA256"],
        "reviewedIntake": approval["reviewedIntake"],
        "intakeResultSHA256": digest(original),
        "reproduced": True,
        "alteredLedgerRejected": True,
        "completeNaturalArchive": complete,
        "ownerStreamReady": approval["evidenceKind"] == "owner" and complete,
    }
    args.out.mkdir(mode=0o700)
    for name, data in (("intake-input.json", encoded), ("intake-result.json", original),
                       ("verification.json", json_bytes(proof))):
        with (args.out / name).open("xb") as file:
            file.write(data)
    print(f"Microcks {approval['evidenceKind']} replay verified. Review readiness in the restricted output.")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("evidence", "approval", "rv", "out"):
        parser.add_argument(f"--{name}", type=Path, required=True)
    args = parser.parse_args()
    os.umask(0o077)
    try:
        root, approval, closed_at, ledger_bytes, index_bytes = load_custody(args)
        executable = verify_executable(args.rv, approval)
        manifest = build_manifest(root, approval, closed_at, ledger_bytes, index_bytes)
        replay(args, executable, approval, manifest, ledger_bytes)
    except VerificationError as error:
        print(f"Microcks source ledger verification failed: {error}", file=sys.stderr)
        return 1
    except (OSError, RuntimeError, ValueError, TypeError, subprocess.SubprocessError):
        print("Microcks source ledger verification failed: unable to access the restricted inputs or output",
              file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
