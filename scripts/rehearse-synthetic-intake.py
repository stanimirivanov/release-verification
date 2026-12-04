#!/usr/bin/env -S python3 -B
"""Combine the synthetic Argus and Microcks producer manifests for offline intake."""

import argparse
import json
import os
from pathlib import Path
import subprocess
import sys

from microcks_ledger_io import (
    CONSUMER, PROVIDER, VerificationError, document, invalid_constant, publish_output, read_file, require,
    unique_object,
)
from microcks_ledger_verification import INTAKE_REVISION, OriginalJSON, json_bytes, native_intake, verify_executable


ARGUS = ("stanimirivanov/perfeng-control-plane", "stanimirivanov/argus")
MICROCKS = (PROVIDER, CONSUMER)
REVIEWED_GO_VERSION = "go1.27.4"


def pair_name(pair):
    return " → ".join(pair)


def number_token(token):
    # Raw runner output contributes to the native archive digest, including number spelling.
    return OriginalJSON(token.encode("ascii"))


def producer_input(path, pair):
    label = pair_name(pair)
    data = read_file(path, f"{label} manifest")
    try:
        manifest = json.loads(data, object_pairs_hook=unique_object, parse_int=number_token,
                              parse_float=number_token, parse_constant=invalid_constant)
    except (ValueError, VerificationError):
        raise VerificationError(f"{label} manifest must contain unambiguous JSON") from None
    require(isinstance(manifest, dict) and manifest.get("evidenceKind") == "synthetic",
            f"{label} manifest must declare synthetic evidence")
    require(set(manifest) <= {"evidenceKind", "streams", "independentPairs"},
            f"{label} manifest has unexpected fields")
    streams = manifest.get("streams")
    require(isinstance(streams, list) and len(streams) == 1 and isinstance(streams[0], dict)
            and (streams[0].get("provider"), streams[0].get("consumer")) == pair,
            f"{label} manifest must supply exactly its expected pair stream")
    reviews = manifest.get("independentPairs", [])
    require(isinstance(reviews, list) and len(reviews) <= 1
            and all(isinstance(review, dict) and set(review) == {"pair", "source"}
                    and review["pair"] == label for review in reviews),
            f"{label} manifest must supply independence evidence only for its own pair")
    return streams[0], reviews


def verify_build_revision(executable):
    """Check embedded Go build information without running the binary."""
    label = "reviewed intake executable build metadata"
    try:
        result = subprocess.run(
            ["go", "version", "-m", "-json", executable], check=True, capture_output=True, timeout=30,
            env={**os.environ, "GOENV": "off", "GOTOOLCHAIN": "local", "GOPROXY": "off", "GOSUMDB": "off"},
        )
        build = document(result.stdout, label)
        settings = unique_object((entry["Key"], entry["Value"]) for entry in build["Settings"])
    except (OSError, KeyError, TypeError, VerificationError, subprocess.SubprocessError):
        raise VerificationError(f"unable to read {label} with local {REVIEWED_GO_VERSION}") from None
    require(build.get("Path") == "github.com/stanimirivanov/release-verification/cmd/rv"
            and build.get("GoVersion") == REVIEWED_GO_VERSION
            and settings.get("vcs.revision") == INTAKE_REVISION and settings.get("vcs.modified") == "false",
            f"{label} must identify clean rv revision {INTAKE_REVISION} built with {REVIEWED_GO_VERSION}")


def run_intake(executable, output, manifest):
    status, original, _ = native_intake(executable, output.parent, manifest)
    require(status == 0, "reviewed native intake rejected the synthetic batch")
    return original


def intake_result(data):
    result = document(data, "native intake result")
    require(result.get("evidenceKind") == "synthetic" and result.get("missingStreams") == [],
            "native intake did not retain both synthetic streams")
    require({row["pair"] for row in result["episodes"] if row.get("archive")} ==
            {pair_name(ARGUS), pair_name(MICROCKS)}, "native intake must archive an episode from each producer")
    return result


def billing_gap(executable, output, manifest, complete):
    # Use the native split to select a paid Microcks episode that qualifies for the census.
    holdout = {episode["id"]: group["id"] for group in complete["split"]["groups"] if group["split"] == "holdout"
               for episode in group["episodes"]}
    candidate = next((row for row in complete["episodes"] if row["pair"] == pair_name(MICROCKS)
                      and row.get("id") in holdout and row.get("paidExport")), None)
    require(candidate is not None, "the synthetic Microcks stream needs a paid holdout episode")

    stream = next(stream for stream in manifest["streams"] if stream["provider"] == PROVIDER)
    sequence = number_token(str(candidate["sequence"]))
    revision = next((row for row in stream.get("revisions", []) if row.get("sequence") == sequence), {})
    require("paidExport" in revision, "the synthetic Microcks holdout needs its original paid export")
    del revision["paidExport"]
    variant = json_bytes(manifest, sort_keys=False)
    result_bytes = run_intake(executable, output, variant)
    result = intake_result(result_bytes)

    retained = next((row for row in result["episodes"] if row.get("id") == candidate["id"]), {})
    require(retained.get("enrollmentSHA256") == candidate["enrollmentSHA256"]
            and retained["archive"]["controlComplete"] and not retained["archive"].get("costsComplete")
            and "paid owner export unavailable" in retained["costGaps"],
            "the missing-billing intake must retain the enrollment and record its billing gap")
    group = holdout[candidate["id"]]
    require(any(row["id"] == group and row["split"] == "excluded" for row in result["split"]["groups"]),
            "the missing-billing lineage must be excluded from the holdout census")
    return variant, result_bytes


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("argus", "microcks", "rv", "out"):
        parser.add_argument(f"--{name}", type=Path, required=True)
    parser.add_argument("--rv-sha256", required=True, help="retained SHA-256 reference for the reviewed rv executable")
    args = parser.parse_args()
    os.umask(0o077)
    try:
        require(not os.path.lexists(args.out), "output must be a new directory")
        argus, argus_reviews = producer_input(args.argus, ARGUS)
        microcks, microcks_reviews = producer_input(args.microcks, MICROCKS)
        reviewed = {"revision": INTAKE_REVISION, "sha256": args.rv_sha256}
        executable = verify_executable(args.rv, reviewed)
        verify_build_revision(executable)
        manifest = {
            "evidenceKind": "synthetic",
            "streams": [argus, microcks],
            "independentPairs": argus_reviews + microcks_reviews,
        }
        # Go applies case-insensitive field matches in input order.
        encoded = json_bytes(manifest, sort_keys=False)
        result = run_intake(executable, args.out, encoded)
        repeated = run_intake(executable, args.out, encoded)
        require(result == repeated, "native intake produced different results on replay")
        variant, gap_result = billing_gap(executable, args.out, manifest, intake_result(result))
        publish_output(args.out, (("intake-input.json", encoded), ("intake-result.json", result),
                                  ("intake-rerun.json", repeated), ("missing-billing-input.json", variant),
                                  ("missing-billing-result.json", gap_result)))
    except VerificationError as error:
        print(f"Synthetic intake rehearsal failed: {error}", file=sys.stderr)
        return 1
    except (OSError, RuntimeError, TypeError, ValueError, subprocess.SubprocessError):
        print("Synthetic intake rehearsal failed: unable to read the inputs or publish the output", file=sys.stderr)
        return 1
    print("Synthetic intake rehearsal verified.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
