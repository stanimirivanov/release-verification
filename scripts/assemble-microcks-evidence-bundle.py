#!/usr/bin/env -S python3 -B
"""Assemble retained, synthetic Microcks evidence into an offline verifier bundle."""

import argparse
import os
from pathlib import Path
import subprocess
import sys

from microcks_ledger_io import (
    VerificationError, document, evidence_document, instant, publish_output, read_file, reference, require, text,
)
from microcks_ledger_verification import build_manifest, json_bytes, native_intake, require_field_spelling, verify_executable


WORKFLOW = {"independenceReview", "workflowReview", "workflow", "workerClass"}
SOURCE_FIELDS = {"version", "firstSequence", "throughSequence", "ciPolicy", "sourceExport",
                 "openingCursor", "closingCursor", "closingEvent", "sourceEvents", "revisions"}
ENROLLMENT_FIELDS = {"frozen", "enrollmentReview", "discovery", "baselineBuildReceipt", "candidateBuildReceipt",
                     "mergeEvidence", "mergedAt", "observedOpenAt", "mergeEvidenceTime", "runnerBuildReceipt",
                     "runnerReview", "runnerBinary", "registrations", "files", "reports", "completion", "paid"}


def retain_references(value, retain, label):
    """Replace reference paths only, reading each original through its declared digest."""
    if isinstance(value, dict):
        if "path" in value or "sha256" in value:
            return retain(value, label)
        return {key: retain_references(item, retain, f"{label} {key}") for key, item in value.items()}
    if isinstance(value, list):
        return [retain_references(item, retain, f"{label}[{number}]") for number, item in enumerate(value)]
    return value


def retain_enrollment(enrolled, retain, label):
    require(isinstance(enrolled, dict) and enrolled.keys() <= ENROLLMENT_FIELDS,
            f"{label} enrollment fields are invalid")
    require(("mergedAt" in enrolled) != ("observedOpenAt" in enrolled)
            and ("mergeEvidenceTime" not in enrolled or "observedOpenAt" in enrolled),
            f"{label} enrollment requires either a merge time or evidence of an open PR")
    registrations = enrolled.get("registrations")
    require(isinstance(registrations, list) and all(isinstance(item, dict)
            and item.keys() == {"document", "signature", "publicationReceipt"} for item in registrations),
            f"{label} registration references are invalid")
    for field, required, optional in (
        ("mergeEvidenceTime", {"record", "event"}, {"observedAtPath"}),
        ("completion", {"record", "at"}, set()),
        ("paid", {"receipt", "export"}, set()),
    ):
        if field in enrolled:
            value = enrolled[field]
            require(isinstance(value, dict) and required <= value.keys() <= required | optional,
                    f"{label} enrollment {field} fields are invalid")
    return retain_references(enrolled, retain, f"{label} enrollment")


def attach_revisions(source_index, revisions, retain):
    indexed = source_index["revisions"]
    require(isinstance(indexed, list) and all(isinstance(row, dict) and type(row.get("sequence")) is int
            and "enrollment" not in row for row in indexed), "source index requires original revision entries")
    by_sequence = {row["sequence"]: row for row in indexed}
    seen = set()
    require(isinstance(revisions, list), "synthetic input requires a revisions array")
    for attachment in revisions:
        require(isinstance(attachment, dict) and type(attachment.get("sequence")) is int
                and (attachment.keys() == {"sequence", "event", "enrollment"}
                     or attachment.keys() == {"sequence", "event", "reason"}),
                "each attachment requires a sequence, original event digest and either enrollment or a gap reason")
        sequence = attachment["sequence"]
        label = f"sequence {sequence}"
        require(sequence in by_sequence, f"{label} attachment does not identify a source revision")
        require(sequence not in seen, f"{label} has duplicate attachments")
        seen.add(sequence)
        row = by_sequence[sequence]
        event = row.get("event")
        require(isinstance(event, dict) and attachment["event"] == event.get("sha256"),
                f"{label} attachment does not match the original event digest")
        require(row.get("eligibility") == "eligible", f"{label} cannot attach evidence to a policy exclusion")
        if "reason" in attachment:
            require(text(attachment["reason"]) and row.get("reason", attachment["reason"]) == attachment["reason"],
                    f"{label} requires a specific reason consistent with the source index")
            row["reason"] = attachment["reason"]
        else:
            require("reason" not in row, f"{label} enrollment conflicts with the original unavailable enrollment reason")
            row["enrollment"] = retain_enrollment(attachment["enrollment"], retain, label)


def collect_files(source, input_root, manifest):
    source_digests = manifest["source"]
    require(isinstance(source_digests, dict) and source_digests.keys() == {"ledgerSHA256", "evidenceIndexSHA256"},
            "synthetic input must pin the exact source ledger and index digests")
    ledger = reference(source, {"path": "closed-ledger.json", "sha256": source_digests["ledgerSHA256"]}, "closed ledger")
    source_index = reference(source, {"path": "evidence-index.json", "sha256": source_digests["evidenceIndexSHA256"]},
                             "source evidence index")
    index = document(source_index, "source evidence index")
    require(index.keys() == SOURCE_FIELDS and type(index["version"]) is int and index["version"] == 1,
            "source evidence index must be the version 1 synthetic export")
    files = {"closed-ledger.json": ledger, "source-evidence-index.json": source_index}

    def retain_source(ref, label, *, export=False):
        data = reference(source, ref, label)
        name = ref["path"]
        expected = "source-export.json" if export else f"source-records/{ref['sha256'].removeprefix('sha256:')}"
        require(name == expected,
                f"{label} must use its synthetic export path")
        files[name] = data
        return ref

    def retain_evidence(ref, label):
        data = reference(input_root, ref, label)
        name = f"evidence-records/{ref['sha256'].removeprefix('sha256:')}"
        files[name] = data
        return {"path": name, "sha256": ref["sha256"]}

    exported = retain_source(index.pop("sourceExport"), "source export", export=True)
    index = retain_references(index, retain_source, "source evidence")
    index["sourceExport"] = exported
    index["sourceEvidenceIndex"] = {"path": "source-evidence-index.json", "sha256": source_digests["evidenceIndexSHA256"]}
    index.update(retain_references({key: manifest[key] for key in WORKFLOW}, retain_evidence, "synthetic evidence"))
    attach_revisions(index, manifest["revisions"], retain_evidence)
    files["evidence-index.json"] = json_bytes(index)
    return files, index


def bind_report_identities(manifest):
    for revision in manifest["streams"][0]["revisions"]:
        frozen = revision.get("enrollment")
        if frozen is None:
            continue
        label = f"sequence {revision['sequence']} final report"
        for observation in frozen["observations"]:
            report = document(observation["report"], label)
            require_field_spelling(report, {"request"}, label)
            req = report.get("request")
            pinned_fields = {"pullRequest", "base", "baselineSHA256", "candidateSHA256", "requestID", "receipt"}
            require_field_spelling(req, pinned_fields, f"{label} request")
            pr = req.get("pullRequest")
            require(isinstance(pr, dict) and type(pr.get("number")) is int
                    and all(pr.get(key) == frozen["pullRequest"][key] for key in ("number", "head"))
                    and all(req.get(key) == frozen[key] for key in ("base", "baselineSHA256", "candidateSHA256")),
                    f"{label} does not match the exact frozen revision and builds")
            receipt = req.get("receipt")
            registration = receipt.get("registration") if isinstance(receipt, dict) else None
            require(isinstance(registration, dict) and text(req.get("requestID")),
                    f"{label} requires a retained request and registration")
            for attempt in report["attempts"]:
                pins = {"side", "providerSHA256", "requestID", "producer", "attemptID",
                        "mode", "consumerRevision", "assertionRevision"}
                require_field_spelling(attempt, pins, f"{label} attempt")
                side = attempt.get("side")
                require(side in ("baseline", "candidate") and attempt.get("providerSHA256") == frozen[f"{side}SHA256"],
                        f"{label} attempt does not match its exact provider build")
                require(attempt.get("requestID") == req["requestID"] and attempt.get("mode") == "live"
                        and text(attempt.get("attemptID")) and text(registration.get("runner"))
                        and attempt.get("producer") == registration["runner"]
                        and all(text(registration.get(key)) and attempt.get(key) == registration[key]
                                for key in ("consumerRevision", "assertionRevision")),
                        f"{label} attempt does not match the retained request and registration")


def validate_bundle(root, files, index, executable):
    closing = evidence_document(root, index, "closingCursor", "source window")
    closed_at = instant(closing.get("closedAt"), "source window closure time")
    native = build_manifest(root, "synthetic", closed_at, files["closed-ledger.json"], files["evidence-index.json"])
    bind_report_identities(native)
    status, output, _ = native_intake(executable, root.parent, json_bytes(native))
    require(status == 0, "native intake rejected the assembled evidence; inspect the original inputs with the reviewed CLI")
    result = document(output, "native intake result")
    require(result.get("evidenceKind") == "synthetic" and isinstance(result.get("episodes"), list),
            "native intake did not retain the synthetic evidence and revision inventory")
    # The reviewed CLI records request mismatches as incomplete archive checks.
    # Preserve genuine observation gaps while rejecting evidence for another request.
    mismatches = {"M2 report request does not match the pinned episode and registration",
                  "M2 report requested a different scenario"}
    for episode in result["episodes"]:
        for check in episode.get("archive", {}).get("checks", []):
            require(mismatches.isdisjoint(check["exclusions"]),
                    f"sequence {episode['sequence']} final report does not match the pinned request or scenario")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("source", "input", "rv", "out"):
        parser.add_argument(f"--{name}", type=Path, required=True)
    args = parser.parse_args()
    os.umask(0o077)
    try:
        source, manifest_path, output = (path.resolve() for path in (args.source, args.input, args.out))
        require(not output.is_relative_to(source) and not os.path.lexists(args.out),
                "output must be a new directory outside the source export")
        manifest = document(read_file(manifest_path, "synthetic evidence input"), "synthetic evidence input")
        require(type(manifest.get("version")) is int and manifest["version"] == 1
                and manifest.get("evidenceKind") == "synthetic", "assembly requires version 1 synthetic evidence")
        require(manifest.keys() == WORKFLOW | {"version", "evidenceKind", "source", "reviewedIntake", "revisions"},
                "synthetic input requires the source and intake pins, workflow fields and revision attachments")
        executable = verify_executable(args.rv, manifest["reviewedIntake"])
        files, index = collect_files(source, manifest_path.parent, manifest)
        publish_output(args.out, files.items(), validate=lambda root: validate_bundle(root, files, index, executable))
    except VerificationError as error:
        print(f"Microcks synthetic evidence assembly failed: {error}", file=sys.stderr)
        return 1
    except (OSError, RuntimeError, TypeError, ValueError, subprocess.SubprocessError):
        print("Microcks synthetic evidence assembly failed: unable to read the inputs or publish the output", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
