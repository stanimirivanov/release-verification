#!/usr/bin/env python3
"""Verify restricted Microcks custody inputs and replay the reviewed native intake."""

import argparse
import base64
import ctypes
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
FROZEN_FIELDS = {"pullRequest", "base", "baselineSHA256", "candidateSHA256", "snapshot", "lineage", "eligible"}


class VerificationError(Exception):
    pass


class NumberToken(tuple):
    """Distinguish JSON numbers from booleans and preserve the original numeric spelling."""

    def __new__(cls, token):
        return super().__new__(cls, (token,))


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


def document(data, label, *, number_tokens=False):
    try:
        value = json.loads(data, object_pairs_hook=unique_object, parse_float=NumberToken if number_tokens else Decimal,
                           parse_int=NumberToken if number_tokens else int, parse_constant=invalid_constant)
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
        r"([0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2})(?:\.([0-9]{1,9}))?"
        r"(Z|[+-](?:[01][0-9]|2[0-3]):[0-5][0-9])", value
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
    require(not output.is_relative_to(root) and not os.path.lexists(args.out),
            "output must be a new directory outside the evidence")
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


def matches_provider_revision(original, row):
    return (type(original.get("number")) is int and original["number"] == row["pullRequest"]["number"]
            and provider_revision(original, "base") == row["base"]
            and provider_revision(original, "head") == row["pullRequest"]["head"])


def field_at(value, path, label):
    require(isinstance(path, list) and all(text(key) for key in path), f"{label} requires a JSON field path")
    for key in path:
        require(isinstance(value, dict) and key in value, f"{label} cannot locate its original field")
        value = value[key]
    return value


def observation_time(root, original, original_ref, retained, field, label):
    if field in retained:
        source = retained[field]
        require(isinstance(source, dict) and source.get("event") == original_ref["sha256"],
                f"{label} timestamp record does not identify the original provider bytes")
        timed = evidence_document(root, source, "record", label)
        recorded_at = field_at(timed, source.get("observedAtPath", ["observedAt"]), f"{label} timestamp record")
        observed = instant(recorded_at, f"{label} original timestamp record")
        if "observedAt" in original:
            require(instant(original["observedAt"], f"{label} original observation") == observed,
                    f"{label} timestamp record conflicts with the original provider observation")
        return observed
    return instant(original.get("observedAt"), f"{label} original observation")


def source_field(value, mapping, field, default):
    return field_at(value, mapping.get(field, [default]), f"source export {field}")


def cursor_token(value):
    return text(value) or type(value) is int and value >= 0


def paired_images(root, entry, row, label):
    if entry is None:
        return None
    builds = document(reference(root, entry, f"{label} buildReceipt"), f"{label} buildReceipt")
    images = []
    for side, expected in (("baseline", row["base"]), ("candidate", row["pullRequest"]["head"])):
        build = builds.get(side)
        require(isinstance(build, dict) and build.get("side") == side and build.get("revision") == expected
                and isinstance(build.get("ociManifest"), str) and DIGEST.fullmatch(build["ociManifest"]),
                f"{label} build receipt does not identify the exact pair and images")
        images.append(build["ociManifest"])
    return tuple(images)


def verify_source_window(root, index, first, through, revisions, closed_at):
    source = evidence_document(root, index, "sourceExport", "original")
    opening = evidence_document(root, index, "openingCursor", "source window")
    closing = evidence_document(root, index, "closingCursor", "source window")
    mapping = index.get("sourceMapping", {})
    require(isinstance(mapping, dict) and set(mapping) <= {"provider", "opening", "closing", "events", "cursor",
                                                         "revision"}, "source export mapping is invalid")
    entries = index.get("sourceEvents")
    originals = source_field(source, mapping, "events", "events")
    require(isinstance(entries, list) and isinstance(originals, list) and len(entries) == len(originals),
            "source export must account for every original event in order")
    require(source_field(source, mapping, "provider", "provider") == PROVIDER,
            "source export must identify the Microcks provider")
    require(type(opening.get("after")) is int and opening["after"] == first - 1
            and type(closing.get("through")) is int and closing["through"] == through
            and "cursor" in opening and "cursor" in closing
            and (opening["cursor"] is None or cursor_token(opening["cursor"]))
            and (closing["cursor"] is None or cursor_token(closing["cursor"]))
            and source_field(source, mapping, "opening", "after") == opening["cursor"]
            and source_field(source, mapping, "closing", "through") == closing["cursor"],
            "source export does not match the approved opening and closing cursors")
    ordinal = first
    seen = {opening["cursor"]}
    pairs = {}
    seen_pairs = set()
    observed = None
    for exported, entry in zip(originals, entries):
        require(isinstance(entry, dict), "source window requires an index of original events")
        original = evidence_document(root, entry, "event", "source window")
        require(exported == original or exported == entry["event"]["sha256"],
                "source export order or event identities do not match the retained source events")
        cursor = source_field(original, mapping, "cursor", "cursor")
        require(cursor_token(cursor) and cursor not in seen, "source export repeats an original event cursor")
        seen.add(cursor)
        at = observation_time(root, original, entry["event"], entry, "eventTime", "source event")
        require((observed is None or observed <= at) and at <= closed_at,
                "source export events are out of observation order or follow ledger closure")
        observed = at
        kind = entry.get("kind")
        if kind == "other":
            require("sequence" not in entry and "buildReceipt" not in entry and text(entry.get("reason")),
                    "an unmaterialized source event requires its reviewed reason and no revision or retry")
            continue
        sequence = entry.get("sequence")
        require(kind in ("revision", "retry") and type(sequence) is int and first <= sequence <= through,
                "every revision or retry in the source export needs a closed ledger ordinal")
        row, details = revisions[sequence - first]
        status = source_field(original, mapping, "revision", "pull_request") if "revision" in mapping else original
        require(isinstance(status, dict) and matches_provider_revision(status, row),
                f"sequence {sequence} source event does not match the exact PR revision")
        if kind == "revision":
            require(sequence == ordinal and row.get("event") == entry["event"]["sha256"] == details["event"]["sha256"]
                    and instant(row.get("observedAt"), f"sequence {sequence} observation time") == at
                    and "buildReceipt" not in entry,
                    "source export revision order, time or event does not match the closed ledger")
            images = paired_images(root, details.get("buildReceipt"), row, f"sequence {sequence}")
            key = (row["pullRequest"]["number"], row["base"], row["pullRequest"]["head"], images)
            require(key not in seen_pairs, "the same source revision and build pair must remain one ledger row")
            seen_pairs.add(key)
            pairs[sequence] = images
            ordinal += 1
        else:
            require(sequence < ordinal and pairs[sequence] is not None
                    and paired_images(root, entry.get("buildReceipt"), row, "source retry") == pairs[sequence],
                    "source retry must preserve an earlier materialized build pair")
    require(ordinal == through + 1, "source export omits a closed ledger revision")
    if entries:
        closing_event = index.get("closingEvent")
        require(isinstance(closing_event, dict) and closing_event.get("sha256") == entries[-1]["event"]["sha256"]
                and closing.get("event") == closing_event["sha256"] and closing["cursor"] == cursor,
                "closing cursor must identify the final original source event")
        reference(root, closing_event, "original closing event")
    else:
        require(index.get("closingEvent") is None and closing.get("event") is None
                and closing["cursor"] == opening["cursor"], "empty source export requires matching cursors")


def verify_revision_reviews(root, row, details, policy, observed, closed_at, label):
    coordinates = {key: row[key] for key in ("sequence", "pullRequest", "base", "event")}
    coordinates["provider"] = PROVIDER
    for field, name in (("eligibilityDecision", "eligibility decision"), ("lineageReview", "lineage review")):
        reviewed = evidence_document(root, details, field, label)
        require(type(reviewed.get("sequence")) is int and all(reviewed.get(key) == value for key, value in coordinates.items()),
                f"{label} {name} does not match the exact source revision")
        dated = instant(reviewed.get("reviewedAt"), f"{label} {name} time")
        require(observed <= dated <= closed_at, f"{label} {name} falls outside source observation and closure")
        if field == "eligibilityDecision":
            require(reviewed.get("ciPolicy") == policy and reviewed.get("eligibility") == row["eligibility"]
                    and reviewed.get("reason") == row.get("reason"),
                    f"{label} eligibility decision does not match the retained policy and decision")
        else:
            require(reviewed.get("linkedPullRequests") == row.get("linkedPullRequests", []),
                    f"{label} lineage review does not match the known linked PRs")


def verify_premerge(root, row, retained, enrolled_at, closed_at, label):
    status = evidence_document(root, retained, "mergeEvidence", label)
    require(matches_provider_revision(status, row),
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
                and observation_time(root, status, retained["mergeEvidence"], retained, "mergeEvidenceTime", label) == confirmed,
                f"{label} open observation does not match the original provider status")
        require(enrolled_at <= confirmed <= closed_at, f"{label} requires evidence the PR remained open at enrollment")


def verify_enrollment(root, row, details, retained, observed, closed_at, label):
    require(isinstance(retained, dict) and "buildReceipt" in row,
            f"{label} requires the original paired build receipt for enrollment")
    frozen = evidence_document(root, retained, "frozen", label)
    require(frozen.get("pullRequest") == row["pullRequest"] and frozen.get("base") == row["base"]
            and set(frozen) == FROZEN_FIELDS,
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

    review = evidence_document(root, retained, "enrollmentReview", label)
    approved = review.get("approvedSHA256")
    frozen_pin = retained["frozen"]["sha256"]
    require(approved in (frozen_pin, frozen_pin.removeprefix("sha256:")),
            f"{label} original enrollment approval does not match the frozen bytes")
    snapshot = evidence_document(root, retained, "discovery", label)
    require(snapshot == frozen.get("snapshot") and snapshot.get("provider") == PROVIDER
            and snapshot.get("pullRequest") == row["pullRequest"],
            f"{label} trusted discovery does not match the original frozen snapshot")
    registrations = verify_registration(root, retained, snapshot, label)
    verify_runner(root, retained, registrations, label)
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


def signed_receipt(change, revision, label):
    require(isinstance(change, dict) and set(change) <= {"registration", "originalOwner", "retire", "predecessor"}
            and isinstance(change.get("registration"), dict)
            and ("retire" not in change or type(change["retire"]) is bool)
            and all(isinstance(change.get(field, ""), str) for field in ("originalOwner", "predecessor")),
            f"{label} signed publication change is invalid")
    registration = dict(change["registration"])
    if registration.get("capability") == "":
        del registration["capability"]  # The native receipt omits the optional empty capability.
    receipt = {"registration": registration, "registrationRevision": revision}
    for source, target in (("originalOwner", "originalOwner"), ("retire", "retired"), ("predecessor", "predecessor")):
        if change.get(source):
            receipt[target] = change[source]
    return receipt


def verify_registration(root, retained, snapshot, label):
    signed = retained.get("registrations")
    require(isinstance(signed, list) and signed, f"{label} requires the protected registrations")
    acknowledged = []
    for entry in signed:
        require(isinstance(entry, dict), f"{label} registration references are invalid")
        original = evidence_document(root, entry, "document", label)
        reference(root, entry.get("signature"), f"{label} registration signature")
        receipt = evidence_document(root, entry, "publicationReceipt", label)
        revision = entry["document"]["sha256"].removeprefix("sha256:")
        if "changes" in original:
            changes = original["changes"]
            require(set(original) == {"changes"} and isinstance(changes, list) and changes,
                    f"{label} signed publication must contain changes")
            receipts = [signed_receipt(change, revision, label) for change in changes]
            expected = {"publicationRevision": revision, "changes": receipts}
        else:
            expected = signed_receipt({"registration": original}, revision, label)
            receipts = [expected]
        require(receipt == expected, f"{label} publication receipt does not match the signed document")
        acknowledged.extend(receipts)
    obligations = snapshot.get("obligations")
    require(isinstance(obligations, list) and obligations and all(isinstance(item, dict)
            and item.get("status") == "unverified" and not item.get("retired")
            and {key: value for key, value in item.items() if key != "status"} in acknowledged for item in obligations),
            f"{label} trusted discovery contains an unacknowledged registration")
    return [item["registration"] for item in obligations]


def verify_runner(root, retained, registrations, label):
    reference(root, retained.get("runnerBuildReceipt"), f"{label} original runner build receipt")
    review = evidence_document(root, retained, "runnerReview", label)
    require(review.get("buildReceipt") == retained["runnerBuildReceipt"]["sha256"]
            and review.get("frozenSHA256") == retained["frozen"]["sha256"],
            f"{label} runner review does not match the original build receipt and frozen bytes")
    binary = review.get("runnerSHA256")
    require(isinstance(binary, str) and DIGEST.fullmatch(binary) and text(review.get("runner"))
            and all(item.get("runner") == review["runner"]
                    and item.get("consumerRevision") == item.get("assertionRevision") == binary.removeprefix("sha256:")
                    for item in registrations),
            f"{label} runner review does not match the registration route and binary pins")
    if "runnerBinary" in retained:
        reference(root, retained["runnerBinary"], f"{label} retained runner binary")
        require(retained["runnerBinary"]["sha256"] == binary, f"{label} retained runner binary does not match the approved pin")


def require_field_spelling(obj, fields, label):
    folded = {field.casefold() for field in fields}
    require(isinstance(obj, dict) and all(key in fields or key.casefold() not in folded for key in obj),
            f"{label} uses an invalid field name")


def attach_controls(root, revision, retained, label):
    reports = retained.get("reports")
    require(isinstance(reports, list), f"{label} requires an index of all retained final reports")
    frozen = revision["enrollment"]
    parsed = []
    observations = []
    for report in reports:
        data = reference(root, report, f"{label} final report")
        original = document(data, f"{label} final report", number_tokens=True)
        require_field_spelling(original, {"attempts"}, f"{label} final report")
        attempts = original.get("attempts")
        require(isinstance(attempts, list), f"{label} final report requires original attempts")
        for attempt in attempts:
            require_field_spelling(attempt, {"outcome"}, f"{label} final report attempt")
        parsed.append({"report": original})
        observations.append({"report": OriginalJSON(data)})
    if "completion" in retained:
        completed = retained["completion"]
        require(isinstance(completed, dict), f"{label} has an invalid completion record")
        raw = reference(root, completed.get("record"), f"{label} original completed enrollment")
        final = document(raw, f"{label} original completed enrollment", number_tokens=True)
        require(set(final) == FROZEN_FIELDS | {"observations", "completedAt"},
                f"{label} original completed enrollment requires exact fields")
        finished_at = instant(final["completedAt"], f"{label} original completion time")
        require(instant(completed.get("at"), f"{label} indexed completion time") == finished_at,
                f"{label} completion time does not match the original enrollment")
        require(finished_at >= instant(frozen["lineage"]["enrolledAt"], f"{label} enrollment time"),
                f"{label} completion precedes enrollment")
        frozen_bytes = reference(root, retained.get("frozen"), f"{label} frozen")
        original_frozen = document(frozen_bytes, f"{label} frozen", number_tokens=True)
        require(all(final[key] == original_frozen[key] for key in FROZEN_FIELDS) and final["observations"] == parsed,
                f"{label} original completed enrollment does not match the frozen enrollment and final reports")
        frozen["completedAt"] = final["completedAt"]
    frozen["observations"] = observations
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
    for field in ("ciPolicy", "independenceReview", "workflowReview"):
        reference(root, index.get(field), field)
    require(ledger.get("ciPolicy") == index["ciPolicy"]["sha256"], "closed ledger CI policy does not match the reviewed policy")
    require(text(index.get("workflow")) and text(index.get("workerClass")), "reviewed workflow and worker class are required")
    revisions = []
    controls = []
    observed = None
    revision_evidence = list(zip(rows, decisions))
    for sequence, (row, details) in enumerate(revision_evidence, first):
        require(isinstance(row, dict) and set(row) <= {"sequence", "pullRequest", "base", "observedAt", "event",
                "mode", "eligibility", "buildReceipt", "linkedPullRequests", "reason"} and isinstance(details, dict)
                and type(row.get("sequence")) is int and type(details.get("sequence")) is int
                and row["sequence"] == details["sequence"] == sequence,
                "every revision must have its original consecutive ordinal")
        observed = check_coordinates(row, details, observed, closed_at)
        label = f"sequence {sequence}"
        reference(root, details.get("event"), f"{label} event")
        require(row.get("event") == details["event"]["sha256"], f"{label} event does not match the closed ledger")
        if "buildReceipt" in row or "buildReceipt" in details:
            reference(root, details.get("buildReceipt"), f"{label} buildReceipt")
            require(row.get("buildReceipt") == details["buildReceipt"]["sha256"],
                    f"{label} build receipt does not match the closed ledger")
        verify_revision_reviews(root, row, details, ledger["ciPolicy"], observed, closed_at, label)
    verify_source_window(root, index, first, through, revision_evidence, closed_at)
    for row, details in revision_evidence:
        label = f"sequence {row['sequence']}"
        observed = instant(row["observedAt"], f"{label} observation time")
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


def publish_output(output, files):
    # Linux renameat2 makes the finished directory visible atomically and refuses any existing destination.
    try:
        rename = ctypes.CDLL(None, use_errno=True).renameat2
    except AttributeError:
        raise VerificationError("output publication requires Linux renameat2") from None
    rename.argtypes = [ctypes.c_int, ctypes.c_char_p, ctypes.c_int, ctypes.c_char_p, ctypes.c_uint]
    rename.restype = ctypes.c_int
    at_fdcwd, rename_noreplace = -100, 1
    with tempfile.TemporaryDirectory(dir=output.parent, prefix=".microcks-intake-") as staging:
        for name, data in files:
            with (Path(staging) / name).open("xb") as file:
                file.write(data)
        require(rename(at_fdcwd, os.fsencode(staging), at_fdcwd, os.fsencode(output), rename_noreplace) == 0,
                "unable to publish the complete output to a new directory")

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
    publish_output(args.out, (("intake-input.json", encoded), ("intake-result.json", original),
                              ("verification.json", json_bytes(proof))))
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
