import hashlib
import json
import os
from pathlib import Path
import shutil
import signal
import subprocess
import sys
import tempfile
from time import monotonic, sleep
import unittest
import uuid

from perf_staging_capture import file_sha256


INPUTS = ("RV_STAGING_PROVIDER", "RV_STAGING_CANDIDATE", "RV_STAGING_READER", "RV_STAGING_SEED")
CAPTURE = Path(__file__).with_name("perf_staging_capture.py")


@unittest.skipUnless(shutil.which("mitmdump") and all(os.environ.get(key) for key in INPUTS),
                     "requires paired staging binaries and mitmdump")
class StagingComparisonTest(unittest.TestCase):
    def setUp(self):
        self.baseline, self.candidate, self.reader, self.seed = (Path(os.environ[key]).resolve() for key in INPUTS)
        self.scratch = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.output = self.scratch / "capture"

    def command(self, candidate=None):
        return [
            sys.executable, "-B", CAPTURE, "--baseline-provider", self.baseline,
            "--candidate-provider", candidate or self.candidate, "--reader", self.reader, "--seed", self.seed,
            "--out", self.output,
        ]

    def test_paired_capture_keeps_three_page_claim_and_single_page_controls(self):
        result = subprocess.run(self.command(), capture_output=True, timeout=180, text=True)
        self.assertEqual(result.returncode, 0, result.stderr)
        expectations = {
            "baseline": (self.baseline, 3, 3, 208, "passed"),
            "candidate": (self.candidate, 2, 3, 208, "failed"),
            "baseline-control": (self.baseline, 1, 1, 8, "passed"),
            "candidate-control": (self.candidate, 1, 1, 8, "passed"),
        }
        self.assertEqual({entry.name for entry in self.output.iterdir()}, set(expectations))
        observations = {}
        snapshots = {}
        traversal_ids = set()
        for variant, (provider, observed, declared, count, outcome) in expectations.items():
            with self.subTest(variant=variant):
                capture = self.output / variant
                self.assertEqual({file.name for file in capture.iterdir()}, {"catalog.har", "traversal.json"})
                har = (capture / "catalog.har").read_bytes()
                meta = json.loads((capture / "traversal.json").read_bytes())
                traversal_ids.add(uuid.UUID(meta["traversalID"]))
                self.assertEqual(meta["providerBuildSHA256"], file_sha256(provider))
                self.assertEqual(meta["readerRevision"], file_sha256(self.reader))
                self.assertEqual(meta["assertionRevision"], meta["readerRevision"])
                self.assertEqual(meta["harSHA256"], hashlib.sha256(har).hexdigest())
                self.assertEqual(meta["outcome"], outcome)
                self.assertEqual(len(meta["validationTimes"]), 1 if outcome == "failed" else 2)
                self.assertEqual(meta["observation"]["outcome"], outcome)
                observations[variant] = meta["observation"]["output"]
                self.assertEqual(observations[variant]["pages"], observed)

                entries = json.loads(har)["log"]["entries"]
                self.assertEqual(len(entries), observed)
                pages = []
                for index, entry in enumerate(entries):
                    cursor = f"page-{index}" if index else None
                    next_cursor = f"page-{index + 1}" if index + 1 < observed else None
                    url = "http://perfeng.example/v1/performance-catalog"
                    if cursor is not None:
                        url += f"?cursor={cursor}"
                    self.assertEqual(entry["request"]["url"], url)
                    self.assertEqual(entry["request"]["queryString"],
                                     [{"name": "cursor", "value": cursor}] if cursor else [])
                    self.assertEqual(entry["request"]["headers"], [])
                    self.assertEqual(entry["response"]["headers"], [{"name": "Content-Type", "value": "application/json"}])
                    page = json.loads(entry["response"]["content"]["text"])
                    self.assertEqual(page["page"], {"index": index, "cursor": cursor, "nextCursor": next_cursor})
                    self.assertEqual(page["snapshot"]["totalPages"], declared)
                    self.assertEqual(page["snapshot"]["totalItems"], count)
                    self.assertEqual(page["snapshot"]["reference"]["id"], "staging-catalog")
                    self.assertEqual(meta["snapshot"]["generatedAt"], page["snapshot"]["generatedAt"])
                    self.assertEqual(meta["snapshot"]["validUntil"], page["snapshot"]["validUntil"])
                    if declared == 3 and index < 2:
                        self.assertEqual([item["reference"]["id"] for item in page["items"]],
                                         [f"pilot-env-{i}" for i in range(index * 100, (index + 1) * 100)])
                    pages.append(page)
                snapshots[variant] = pages[0]["snapshot"]["reference"]["sha256"]
                self.assertTrue(all(page["snapshot"] == pages[0]["snapshot"] for page in pages))
                for marker in (b"127.0.0.1", b"Authorization", b"Set-Cookie", b"traceparent", b"rv-catalog-"):
                    self.assertNotIn(marker, har)
                if outcome == "passed":
                    profile = next(item for item in pages[-1]["items"] if item["reference"]["id"] == "checkout-smoke")
                    approved = next(item for item in pages[-1]["items"] if item["reference"]["id"] == "approved-baseline")
                    self.assertEqual(profile["selections"][0]["baseline"], approved["reference"])
        self.assertEqual(len(traversal_ids), 4)
        self.assertEqual(snapshots["baseline"], snapshots["candidate"])
        self.assertEqual(snapshots["baseline-control"], snapshots["candidate-control"])
        self.assertEqual(observations["candidate"], {"catalog": "rejected incomplete snapshot", "pages": 2})

    def test_interrupted_candidate_leaves_no_verified_comparison(self):
        started = self.scratch / "candidate-started"
        candidate = self.scratch / "interrupted-candidate"
        candidate.write_text(
            f"#!{sys.executable}\n"
            "import os, signal\n"
            "from pathlib import Path\n"
            f"Path({str(started)!r}).write_text(str(os.getpid()))\n"
            "signal.pause()\n"
        )
        candidate.chmod(0o700)
        with subprocess.Popen(self.command(candidate), stdout=subprocess.PIPE,
                              stderr=subprocess.PIPE, text=True) as process:
            try:
                deadline = monotonic() + 15
                while not started.exists() and process.poll() is None and monotonic() < deadline:
                    sleep(0.02)
                self.assertTrue(started.exists(), "candidate did not start after the real baseline traversal")
                process.send_signal(signal.SIGTERM)
                stdout, stderr = process.communicate(timeout=5)
            finally:
                if process.poll() is None:
                    process.terminate()
                    process.communicate(timeout=5)
        self.assertEqual(process.returncode, 130, stderr)
        self.assertEqual(stdout, "")
        self.assertEqual(stderr, "capture unverified: interrupted\n")
        self.assertFalse(self.output.exists())
        self.assertEqual({entry.name for entry in self.scratch.iterdir()}, {candidate.name, started.name})
        with self.assertRaises(ProcessLookupError):
            os.kill(int(started.read_text()), 0)


if __name__ == "__main__":
    unittest.main()
