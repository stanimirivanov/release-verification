"""Run the synthetic intake-to-scorecard fixture with the reviewed Argus scheduler."""

import argparse
import json
import os
from pathlib import Path
import subprocess
import sys


REVIEWED_ARGUS_REVISION = "34c87e39e546a3d5a6718b17862bae36c4f33878"
MISMATCH_TEST = "TestBenchmarkRejectsMismatchedOfflineScorecardEvidence"
TESTS = (
    "TestBenchmarkScoresSyntheticFreezeOffline",
    MISMATCH_TEST,
    "TestBenchmarkReportsIncompleteOfflineScorecardEvidence",
)
EXPECTED = set(TESTS) | {
    f"{MISMATCH_TEST}/{case}" for case in (
        "freeze", "retained_digest", "unsealed_split", "mismatched_split", "archive", "paid_costs",
    )
}


def verify_scheduler(scheduler):
    if not scheduler.is_file() or not os.access(scheduler, os.X_OK):
        raise ValueError("scheduler must be a local executable")
    info = json.loads(subprocess.check_output(["go", "version", "-m", "-json", scheduler]))
    settings = {setting["Key"]: setting["Value"] for setting in info.get("Settings", [])}
    if (info.get("Path") != "github.com/stanimirivanov/argus/cmd/predictive-ordered-schedule"
            or info.get("GoVersion") != "go1.26.11"
            or settings.get("vcs.revision") != REVIEWED_ARGUS_REVISION
            or settings.get("vcs.modified") != "false"):
        raise ValueError(f"scheduler must be a clean Go 1.26.11 build from Argus {REVIEWED_ARGUS_REVISION}")


def run_tests(scheduler):
    passed, skipped = set(), set()
    selection = "^(" + "|".join(TESTS) + ")$"
    with subprocess.Popen(
        ["go", "test", "-json", "-count=1", "-run", selection, "./internal/benchmark"],
        env={**os.environ, "RV_ARGUS_ORDERED_SCHEDULE": str(scheduler)},
        stdout=subprocess.PIPE, text=True,
    ) as run:
        for line in run.stdout:
            event = json.loads(line)
            if output := event.get("Output"):
                print(output, end="", flush=True)
            if event["Action"] == "skip":
                skipped.add(event.get("Test", event.get("Package", "unknown")))
            if event["Action"] == "pass" and "Test" in event:
                passed.add(event["Test"])
    if skipped:
        raise ValueError("skipped: " + ", ".join(sorted(skipped)))
    if run.returncode:
        raise ValueError(f"go test exited with status {run.returncode}")
    if missing := EXPECTED - passed:
        raise ValueError("expected tests did not pass: " + ", ".join(sorted(missing)))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("scheduler", type=Path)
    scheduler = parser.parse_args().scheduler.resolve()
    try:
        verify_scheduler(scheduler)
        run_tests(scheduler)
    except (OSError, subprocess.SubprocessError, ValueError) as err:
        sys.exit(f"{parser.prog}: {err}")


if __name__ == "__main__":
    main()
