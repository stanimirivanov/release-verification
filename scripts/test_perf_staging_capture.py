from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import shutil
import tempfile
import unittest
import uuid

from perf_staging_capture import (
    CatalogRecorder, CaptureError, capture, encoded, file_sha256, instant, record, sanitize_page,
)


class SanitizedPageTest(unittest.TestCase):
    def test_retains_snapshot_evidence_and_only_approved_resource_values(self):
        digest = "a" * 64
        approved = [{"kind": "profile", "displayName": "checkout smoke"}]
        page = {
            "schemaVersion": 1,
            "kind": "PerformanceCatalogPage",
            "snapshot": {
                "reference": {
                    "issuer": "https://provider.example/identity",
                    "id": "b" * 32,
                    "revision": "1",
                    "sha256": digest,
                },
                "principal": {"issuer": "https://auth.example/tenant", "id": "argus-service"},
                "producer": {
                    "identity": {"issuer": "https://provider.example/identity", "id": "perfeng-control-plane"},
                    "version": "1.0.0",
                },
                "generatedAt": "2026-12-01T10:00:00.123456Z",
                "validUntil": "2026-12-01T10:01:00.123456Z",
                "complete": True,
                "totalItems": 1,
                "totalPages": 1,
            },
            "page": {"index": 0, "cursor": None, "nextCursor": None},
            "items": [dict(approved[0], internalTrace="synthetic-body-marker")],
            "internalAddress": "10.20.30.40",
        }
        result = sanitize_page(page, approved)
        self.assertEqual(result["items"], approved)
        self.assertNotIn("internalAddress", result)
        self.assertEqual(result["page"], page["page"])
        self.assertEqual(result["snapshot"]["reference"]["id"], "staging-catalog")
        self.assertEqual(result["snapshot"]["reference"]["sha256"], digest)
        for field in ("generatedAt", "validUntil", "totalItems", "totalPages"):
            self.assertEqual(result["snapshot"][field], page["snapshot"][field])
        self.assertIn("internalTrace", page["items"][0])


class RecorderScopeTest(unittest.TestCase):
    def test_only_the_single_read_only_route_can_be_forwarded(self):
        recorder = CatalogRecorder("fixture-token", {})
        route = "/v1/performance-catalog"
        auth = ["Bearer fixture-token"]
        self.assertTrue(recorder.accepts("GET", route, b"", auth))
        denied = (
            ("POST", route, b"", auth),
            ("GET", "/v1/runs", b"", auth),
            ("GET", route + "?diagnostic=fixture-marker", b"", auth),
            ("GET", route, b'{"secret":"fixture-marker"}', auth),
            ("GET", route, b"", []),
            ("GET", route, b"", ["Bearer wrong-token"]),
            ("GET", route, b"", ["Bearer \udc80"]),
            ("GET", route, b"", auth * 2),
        )
        for request in denied:
            with self.subTest(request=request):
                self.assertFalse(recorder.accepts(*request))


INPUTS = ("RV_STAGING_PROVIDER", "RV_STAGING_READER", "RV_STAGING_SEED")
MITMDUMP = shutil.which("mitmdump")


@unittest.skipUnless(MITMDUMP and all(os.environ.get(key) for key in INPUTS), "requires real staging binaries and mitmdump")
class StagingQualificationTest(unittest.TestCase):
    def setUp(self):
        self.provider, self.reader, self.seed = (Path(os.environ[key]).resolve() for key in INPUTS)
        self.marker = "fixture-transport-marker.synthetic.internal"
        self.temp = self.enterContext(tempfile.TemporaryDirectory())
        self.out = Path(self.temp) / "capture"

    def assert_clean(self, directory, *markers):
        for file in directory.rglob("*"):
            if file.is_file():
                data = file.read_bytes()
                for marker in markers:
                    self.assertNotIn(marker.encode(), data, file.name)

    def test_real_capture_exports_only_one_bound_sanitized_exchange(self):
        before = datetime.now(timezone.utc)
        capture(MITMDUMP, self.provider, self.reader, self.seed, self.out, marker=self.marker)
        after = datetime.now(timezone.utc)
        self.assertEqual({file.name for file in self.out.iterdir()}, {"catalog.har", "traversal.json"})
        self.assert_clean(self.out, self.marker, "127.0.0.1", "Authorization", "Set-Cookie", "traceparent", "rv-catalog-")
        har = (self.out / "catalog.har").read_bytes()
        entries = json.loads(har)["log"]["entries"]
        self.assertEqual(len(entries), 1)
        request, response = entries[0]["request"], entries[0]["response"]
        self.assertEqual(request["url"], "http://perfeng.example/v1/performance-catalog")
        self.assertEqual(request["method"], "GET")
        self.assertEqual(request["headers"], [])
        self.assertEqual(request["queryString"], [])
        self.assertEqual(request["cookies"], [])
        self.assertEqual(response["status"], 200)
        self.assertEqual(response["headers"], [{"name": "Content-Type", "value": "application/json"}])
        self.assertEqual(response["cookies"], [])
        page = json.loads(response["content"]["text"])
        self.assertEqual(page["page"], {"index": 0, "cursor": None, "nextCursor": None})
        self.assertEqual(page["snapshot"]["totalPages"], 1)
        self.assertEqual(page["snapshot"]["totalItems"], 8)
        self.assertEqual(page["snapshot"]["reference"]["sha256"], "3ecd2efb63d415a9ee83d0caba5f005139fcc64920583fbe44421a7e1db19295")
        profile = next(item for item in page["items"] if item["reference"]["id"] == "checkout-smoke")
        baseline = next(item for item in page["items"] if item["reference"]["id"] == "approved-baseline")
        self.assertEqual(profile["selections"][0]["baseline"], baseline["reference"])

        meta = json.loads((self.out / "traversal.json").read_bytes())
        self.assertEqual(str(uuid.UUID(meta["traversalID"])), meta["traversalID"])
        self.assertEqual(meta["outcome"], "passed")
        self.assertEqual(meta["harSHA256"], hashlib.sha256(har).hexdigest())
        self.assertEqual(meta["providerBuildSHA256"], file_sha256(self.provider))
        self.assertEqual(meta["readerRevision"], file_sha256(self.reader))
        self.assertEqual(meta["assertionRevision"], meta["readerRevision"])
        for name in ("generatedAt", "validUntil"):
            self.assertEqual(meta["snapshot"][name], page["snapshot"][name])
        generated, expiry = (instant(meta["snapshot"][name]) for name in ("generatedAt", "validUntil"))
        validation, freshness = map(instant, meta["validationTimes"])
        self.assertLessEqual(instant(before.isoformat().replace("+00:00", "Z")), generated)
        self.assertLessEqual(generated, validation)
        self.assertLessEqual(validation, freshness)
        self.assertLess(freshness, expiry)
        self.assertLessEqual(freshness, instant(after.isoformat().replace("+00:00", "Z")))

    def test_recorder_working_files_exclude_wire_values(self):
        scratch = Path(self.temp)
        seed = self.seed.read_bytes()
        items = [item for page in json.loads(seed) for item in page["items"]]
        token = "fixture-recorder-private-bearer"
        record(MITMDUMP, self.provider, self.reader, scratch, items, seed, token, self.marker)
        self.assertEqual({file.name for file in scratch.iterdir() if file.is_file()}, {"result.json"})
        self.assert_clean(scratch, self.marker, token, "127.0.0.1", "Authorization", "Set-Cookie", "traceparent")

    def test_rejects_live_pass_when_redaction_breaks_the_catalog_digest(self):
        # The real provider includes this contract-valid display name in the
        # catalog digest. The real live Argus assertion still accepts it.
        synthetic_unapproved = "fixture-body-marker-at-10.20.30.40"
        staged_seed = json.loads(self.seed.read_bytes())
        staged_seed[0]["items"][0]["displayName"] = synthetic_unapproved
        with self.assertRaisesRegex(CaptureError, "sanitization changed the Argus assertion"):
            capture(MITMDUMP, self.provider, self.reader, self.seed, self.out,
                    qualification_seed=encoded(staged_seed), marker=self.marker)
        self.assertFalse(self.out.exists())
        self.assertEqual(list(Path(self.temp).iterdir()), [])


if __name__ == "__main__":
    unittest.main()
