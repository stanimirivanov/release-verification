#!/usr/bin/env -S python3 -B
"""Verify restricted Microcks custody inputs and replay the reviewed native intake."""

import argparse
import base64
import os
from pathlib import Path
import subprocess
import sys

from microcks_ledger_io import VerificationError, digest, document, instant, publish_output, read_file, reference, require, text
from microcks_ledger_verification import PAIR, build_manifest, json_bytes, native_intake, verify_executable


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
        executable = verify_executable(args.rv, approval.get("reviewedIntake"))
        manifest = build_manifest(root, approval["evidenceKind"], closed_at, ledger_bytes, index_bytes)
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
