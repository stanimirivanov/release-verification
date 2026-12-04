#!/usr/bin/env -S python3 -B
"""Export an offline, bounded window of synthetic Microcks source records."""

import argparse
import json
import os
from pathlib import Path
import re
import sys

from microcks_ledger_io import (
    CONSUMER, PROVIDER, VerificationError, build_identity, check_coordinates, cursor_token,
    digest, document, instant, paired_images, provider_revision, publish_output, read_file,
    reference, require, require_revision_coordinates, text, verify_revision_reviews,
)


REPOSITORY = re.compile(r"[a-zA-Z0-9][a-zA-Z0-9_.-]*/[a-zA-Z0-9][a-zA-Z0-9_.-]*")


class SourceFiles:
    """Keep the original bytes under deterministic, digest-derived paths."""

    def __init__(self, root):
        self.root = root
        self.files = {}

    def retain(self, ref, label):
        data = reference(self.root, ref, label)
        path = f"source-records/{ref['sha256'].removeprefix('sha256:')}"
        self.files[path] = data
        return {"path": path, "sha256": ref["sha256"]}, data

    def retain_json(self, ref, label):
        retained, data = self.retain(ref, label)
        return retained, document(data, label)

    def write_json(self, path, value):
        data = json.dumps(value, sort_keys=True, separators=(",", ":"), allow_nan=False).encode() + b"\n"
        self.files[path] = data
        return {"path": path, "sha256": digest(data)}


def ordered_events(files, manifest, opening, closing):
    after, through = opening.get("position"), closing.get("position")
    require(type(after) is int and type(through) is int and 0 <= after <= through,
            "opening and closing cursors require ordered source positions")
    entries = manifest.get("events")
    require(isinstance(entries, list), "source input requires an ordered events array")
    events = []
    expected = after + 1
    for entry in entries:
        require(isinstance(entry, dict), f"source position {expected} requires a delivery entry")
        retained, event = files.retain_json(entry.get("event"), f"delivery at expected source position {expected}")
        position = event.get("position")
        require(type(position) is int and after < position <= through,
                f"delivery at expected source position {expected} is outside the cursor window")
        require(position <= expected, f"missing source position {expected} before position {position}")
        require(position == expected, f"source position {position} repeats or is out of order (expected {expected})")
        events.append((entry, retained, event))
        expected += 1
    require(expected == through + 1,
            f"missing source position {expected} at end of deliveries (closing position {through})")
    return events


def revision(files, entry, coordinates, retained, pair, sequence, policy, closed_at, label):
    decision_ref, decision = files.retain_json(entry.get("eligibilityDecision"), f"{label} eligibility decision")
    lineage_ref, lineage = files.retain_json(entry.get("lineageReview"), f"{label} lineage review")
    row = {
        **coordinates, "sequence": sequence, "event": retained["sha256"], "mode": entry.get("mode"),
        "eligibility": decision.get("eligibility"), "linkedPullRequests": lineage.get("linkedPullRequests"),
    }
    indexed = {
        "sequence": sequence, "event": retained, "eligibilityDecision": decision_ref, "lineageReview": lineage_ref,
        "eligibility": row["eligibility"], "linkedPullRequests": row["linkedPullRequests"],
    }
    if row["eligibility"] == "excluded":
        row["reason"] = indexed["reason"] = decision.get("reason")
    if row["eligibility"] == "eligible" and pair is None:
        require("unavailableEnrollmentReason" in entry,
                f"{label} requires unavailableEnrollmentReason without a build receipt")
    if "unavailableEnrollmentReason" in entry:
        reason = entry["unavailableEnrollmentReason"]
        require(row["eligibility"] == "eligible" and text(reason), f"{label} requires a specific eligible enrollment gap")
        indexed["reason"] = reason
    observed = check_coordinates(row, indexed, None, closed_at)
    # Native intake accepts only provider repository coordinates and PR numbers as lineage links.
    require(all(link.keys() == {"provider", "number"} and REPOSITORY.fullmatch(link["provider"])
                for link in row["linkedPullRequests"]),
            f"{label} requires links with only an owner/repo provider and number")
    reviews = (("eligibilityDecision", decision), ("lineageReview", lineage))
    verify_revision_reviews(row, reviews, policy, observed, closed_at, label)
    if pair is not None:
        row["buildReceipt"] = pair["sha256"]
        indexed["buildReceipt"] = pair
    return row, indexed


def source_inventory(files, events, opening, start, policy, closed_at):
    rows, revisions, source = [], [], []
    seen_cursors, by_build = {opening["cursor"]}, {}
    previous = None
    for entry, retained, event in events:
        label = f"source position {event['position']}"
        cursor = event.get("cursor")
        require(cursor_token(cursor) and cursor not in seen_cursors, f"{label} requires a unique source cursor")
        seen_cursors.add(cursor)
        observed_at = event.get("observedAt")
        at = instant(observed_at, f"{label} original observation")
        require((previous is None or previous <= at) and at <= closed_at,
                f"{label} is out of observation order or follows closure")
        previous = at
        if "otherReason" in entry:
            require(set(entry) == {"event", "otherReason"} and text(entry["otherReason"]),
                    f"{label} requires a specific reason and only the original event for an unmaterialized delivery")
            source.append({"event": retained, "kind": "other", "reason": entry["otherReason"]})
            continue
        pr = {"number": event.get("number"), "head": provider_revision(event, "head")}
        if "capability" in event:
            pr["capability"] = event["capability"]
        base = provider_revision(event, "base")
        require_revision_coordinates(pr, base, label)
        coordinates = {"pullRequest": pr, "base": base, "observedAt": observed_at}
        pair, images = None, None
        if "buildReceipt" in entry:
            pair, builds = files.retain_json(entry["buildReceipt"], f"{label} buildReceipt")
            images = paired_images(builds, coordinates, label)
        key = build_identity(coordinates, images)
        if key in by_build:
            require(images is not None, f"{label} repeats a revision without its original paired build receipt")
            require(set(entry) == {"event", "buildReceipt"}, f"{label} repeats a build pair and must supply only retry evidence")
            source.append({"event": retained, "kind": "retry", "sequence": by_build[key], "buildReceipt": pair})
            continue
        require(set(entry) <= {"event", "buildReceipt", "mode", "eligibilityDecision", "lineageReview",
                               "unavailableEnrollmentReason"}, f"{label} uses an unsupported revision field")
        sequence = start + len(rows)
        row, indexed = revision(files, entry, coordinates, retained, pair, sequence, policy, closed_at, label)
        by_build[key] = sequence
        source.append({"event": retained, "kind": "revision", "sequence": sequence})
        rows.append(row)
        revisions.append(indexed)
    return rows, revisions, source


def export_source(files, manifest):
    require(type(manifest.get("version")) is int and manifest["version"] == 1
            and manifest.get("evidenceKind") == "synthetic", "source input requires version 1 synthetic evidence")
    require(set(manifest) == {"version", "evidenceKind", "openingCursor", "closingCursor", "ciPolicy", "events"},
            "source input requires openingCursor, closingCursor, ciPolicy and events")
    opening_ref, opening = files.retain_json(manifest["openingCursor"], "opening cursor")
    closing_ref, closing = files.retain_json(manifest["closingCursor"], "closing cursor")
    events = ordered_events(files, manifest, opening, closing)
    require("cursor" in opening and "cursor" in closing
            and all(value is None or cursor_token(value) for value in (opening["cursor"], closing["cursor"])),
            "opening and closing cursor records require explicit cursor tokens")
    after, through = opening.get("after"), closing.get("through")
    require(type(after) is int and type(through) is int and 0 <= after <= through,
            "opening and closing cursors require ordered ledger ordinals")
    closed_at = instant(closing.get("closedAt"), "source window closure time")
    closing_event = events[-1][1] if events else None
    final_cursor = events[-1][2].get("cursor") if events else opening["cursor"]
    require("event" in closing and closing["event"] == (closing_event["sha256"] if closing_event else None)
            and closing["cursor"] == final_cursor, "closing cursor does not identify the final original source event")
    policy, _ = files.retain(manifest["ciPolicy"], "CI policy")
    rows, revisions, source = source_inventory(files, events, opening, after + 1, policy["sha256"], closed_at)
    require(after + len(rows) == through, "closing ledger ordinal does not match the distinct revisions in the source window")
    export = files.write_json("source-export.json", {
        "provider": PROVIDER, "after": opening["cursor"], "through": closing["cursor"],
        "events": [item["event"]["sha256"] for item in source],
    })
    bounds = {"firstSequence": after + 1, "throughSequence": through}
    files.write_json("closed-ledger.json", {
        **bounds, "provider": PROVIDER, "consumer": CONSUMER, "ciPolicy": policy["sha256"], "revisions": rows,
    })
    files.write_json("evidence-index.json", {
        **bounds, "version": 1, "ciPolicy": policy, "sourceExport": export, "openingCursor": opening_ref,
        "closingCursor": closing_ref, "closingEvent": closing_event, "sourceEvents": source, "revisions": revisions,
    })


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--input", type=Path, required=True)
    parser.add_argument("--out", type=Path, required=True)
    args = parser.parse_args()
    os.umask(0o077)
    try:
        require(not os.path.lexists(args.out), "output must be a new directory")
        source = args.input.resolve()
        manifest = document(read_file(source, "source input"), "source input")
        files = SourceFiles(source.parent)
        export_source(files, manifest)
        publish_output(args.out, files.files.items())
    except VerificationError as error:
        print(f"Microcks synthetic source export failed: {error}", file=sys.stderr)
        return 1
    except (OSError, RuntimeError, TypeError, ValueError):
        print("Microcks synthetic source export failed: unable to read the inputs or publish the output",
              file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
