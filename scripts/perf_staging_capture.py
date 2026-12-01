#!/usr/bin/env python3
"""Capture approved Perfeng staging traversals with mitmdump."""

import argparse
import asyncio
from contextlib import contextmanager, suppress
from datetime import datetime, timezone
import hashlib
import hmac
import json
import logging
import os
from pathlib import Path
import re
import resource
import secrets
import selectors
import shutil
import signal
import subprocess
import tempfile
from time import monotonic, sleep
from urllib.parse import parse_qsl
import uuid


ROUTE = "/v1/performance-catalog"
HAR_URL = "http://perfeng.example" + ROUTE
MEDIA_TYPE = "application/json"
ISSUER = "https://provider.example/identity"
PRINCIPAL = {"issuer": "https://auth.example/tenant", "id": "argus-service"}
# Perfeng's reviewed, synthetic performance-catalog contract example. A seed
# from the wire would treat sensitive additions as approved catalog values.
SEED_SHA256 = "f07a6d6f1b8a3ba02692acd615f636d0300fcf9fe7f434f4bb12f185bebd1e30"
BODY_LIMIT = 2 << 20
PAGE_SIZE = 100
SNAPSHOT_ID = re.compile(r"[0-9a-f]{32}")
SHA256 = re.compile(r"[0-9a-f]{64}")
TIMESTAMP = re.compile(r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?Z", re.ASCII)
OMIT = object()


class CaptureError(Exception):
    """An operator-safe capture failure with no provider-controlled details."""


def encoded(data):
    return (json.dumps(data, ensure_ascii=True, separators=(",", ":"), allow_nan=False) + "\n").encode()


def approved_fields(actual, allowed):
    """Copy only the observed fields and values present in the approved shape."""
    if type(actual) is not type(allowed):
        return OMIT
    if isinstance(allowed, dict):
        result = {}
        for key, approval in allowed.items():
            if key in actual:
                value = approved_fields(actual[key], approval)
                if value is not OMIT:
                    result[key] = value
        return result
    if isinstance(allowed, list):
        return [
            value for observed, approval in zip(actual, allowed)
            if (value := approved_fields(observed, approval)) is not OMIT
        ]
    return actual if actual == allowed else OMIT


def instant(value):
    if not isinstance(value, str) or not TIMESTAMP.fullmatch(value):
        raise CaptureError("invalid catalog clock evidence")
    fractional = value[19:-1].removeprefix(".")
    return datetime.fromisoformat(value[:19] + "+00:00"), fractional.ljust(9, "0")


def sanitize_page(page, approved_items, *, declared_pages=1, index=0, cursor=None, next_cursor=None,
                  paired_control=False):
    """Keep the original page claim, approved resources and freshness window."""
    snapshot = page["snapshot"]
    reference = snapshot["reference"]
    if not SNAPSHOT_ID.fullmatch(reference["id"]) or not SHA256.fullmatch(reference["sha256"]):
        raise CaptureError("invalid catalog snapshot identity")
    generated_at, valid_until = snapshot["generatedAt"], snapshot["validUntil"]
    instant(generated_at)
    instant(valid_until)
    count = snapshot["totalItems"]
    if declared_pages == 1 and (type(count) is not int or not 1 <= count <= PAGE_SIZE):
        raise CaptureError("invalid single-page catalog count")
    offset = index * PAGE_SIZE
    expected = {
        "schemaVersion": 1,
        "kind": "PerformanceCatalogPage",
        "snapshot": {
            "reference": {"issuer": ISSUER, "id": reference["id"], "revision": "1", "sha256": reference["sha256"]},
            "principal": PRINCIPAL,
            "producer": {"identity": {"issuer": ISSUER, "id": "perfeng-control-plane"}, "version": "1.0.0"},
            "generatedAt": generated_at,
            "validUntil": valid_until,
            "complete": True,
            "totalItems": count if declared_pages == 1 and not paired_control else len(approved_items),
            "totalPages": declared_pages,
        },
        "page": {"index": index, "cursor": cursor, "nextCursor": next_cursor},
        "items": approved_items[offset:offset + PAGE_SIZE],
    }
    result = approved_fields(page, expected)
    if declared_pages > 1 and (result != expected or page["items"] != expected["items"]):
        # A truncated catalog is rejected before Argus checks its digest. The
        # observed resource prefix must therefore match the synthetic seed.
        raise CaptureError("unexpected multi-page catalog evidence")
    if paired_control and (result != expected or len(page["items"]) != len(approved_items)):
        raise CaptureError("unexpected paired control catalog evidence")
    result["snapshot"]["reference"]["id"] = "staging-catalog"
    if cursor is not None:
        result["page"]["cursor"] = f"page-{index}"
    if next_cursor is not None:
        result["page"]["nextCursor"] = f"page-{index + 1}"
    return result


def har_entry(page, started_at):
    body = encoded(page).decode()
    cursor = page["page"]["cursor"]
    return {
        "startedDateTime": started_at, "time": 0,
        "timings": {"send": 0, "wait": 0, "receive": 0}, "cache": {},
        "request": {
            "method": "GET", "url": HAR_URL if cursor is None else f"{HAR_URL}?cursor={cursor}",
            "httpVersion": "HTTP/1.1", "headers": [], "cookies": [],
            "queryString": [] if cursor is None else [{"name": "cursor", "value": cursor}],
            "headersSize": -1, "bodySize": 0,
        },
        "response": {
            "status": 200, "statusText": "OK", "httpVersion": "HTTP/1.1",
            "headers": [{"name": "Content-Type", "value": MEDIA_TYPE}], "cookies": [],
            "redirectURL": "", "headersSize": -1, "bodySize": len(body),
            "content": {"size": len(body), "mimeType": MEDIA_TYPE, "text": body},
        },
    }


def expected_observation(declared_pages, observed_pages):
    if observed_pages < declared_pages:
        return {"outcome": "failed", "output": {"catalog": "rejected incomplete snapshot", "pages": observed_pages}}
    return {"outcome": "passed", "output": {
        "catalog": "accepted complete snapshot", "pages": observed_pages,
        "profile": "checkout-smoke", "approvedBaseline": "approved-baseline",
    }}


class CatalogRecorder:
    def __init__(self, token, boundary):
        self.token = "Bearer " + token
        self.boundary = boundary
        self.declared_pages = boundary.get("declaredPages", 1)
        self.observed_pages = boundary.get("observedPages", 1)
        self.selected = None
        self.exchanges = []
        self.next_cursor = None
        self.seen_cursors = set()
        self.snapshot_id = None
        self.invalid = False
        self.task = None

    def accepts(self, method, path, body, auth):
        if (method != "GET" or body != b"" or len(auth) != 1
                or not hmac.compare_digest(auth[0].encode(errors="surrogateescape"), self.token.encode())):
            return False
        if self.next_cursor is None:
            return path == ROUTE
        route, _, query = path.partition("?")
        if route != ROUTE or "#" in query or re.search(r"%(?![0-9a-fA-F]{2})", query):
            return False
        try:
            return parse_qsl(query, strict_parsing=True, errors="strict", max_num_fields=1) == [
                ("cursor", self.next_cursor),
            ]
        except ValueError:
            return False

    def request(self, flow):
        request = flow.request
        auth = request.headers.get_all("authorization")
        if not self.accepts(request.method, request.path, request.raw_content, auth):
            flow.response = http.Response.make(403, b"")
            return
        if self.invalid or self.selected is not None or len(self.exchanges) >= self.observed_pages:
            self.invalid = True
            flow.response = http.Response.make(409, b"")
            return
        self.selected = flow

    def response(self, flow):
        response = flow.response
        if self.selected is not flow:
            return
        self.selected = None
        if (response.status_code != 200 or response.headers.get_all("content-type") != [MEDIA_TYPE]
                or response.headers.get_all("content-encoding")
                or not response.raw_content or len(response.raw_content) > BODY_LIMIT):
            self.invalid = True
            return
        try:
            index = len(self.exchanges)
            page = json.loads(response.raw_content)
            snapshot_id = page["snapshot"]["reference"]["id"]
            if not SNAPSHOT_ID.fullmatch(snapshot_id) or (index and snapshot_id != self.snapshot_id):
                raise CaptureError("unexpected catalog snapshot")
            self.snapshot_id = snapshot_id
            next_cursor = page["page"]["nextCursor"]
            if (page["page"]["cursor"] != self.next_cursor
                    or (next_cursor is None) != (index + 1 == self.observed_pages)):
                raise CaptureError("unexpected catalog cursor")
            if next_cursor is not None:
                if not isinstance(next_cursor, str) or not 1 <= len(next_cursor) <= 256 or next_cursor in self.seen_cursors:
                    raise CaptureError("invalid or repeated catalog cursor")
                self.seen_cursors.add(next_cursor)
            self.exchanges.append((page, self.next_cursor, next_cursor, flow.request.timestamp_start))
            self.next_cursor = next_cursor
        except (CaptureError, TypeError, ValueError, KeyError, RecursionError):
            self.invalid = True

    def running(self):
        self.task = asyncio.create_task(self.run_traversal())

    async def call_reader(self, flag, value=None, payload=None):
        args = [self.boundary["reader"], flag]
        if value is not None:
            args.append(value)
        if self.declared_pages > 1:
            args.extend(["--staging-pages", str(self.declared_pages)])
        env = child_env(Path(self.boundary["scratch"]))
        if value is not None:
            env["ARGUS_CATALOG_STAGING_TOKEN"] = self.token.removeprefix("Bearer ")
        child = await asyncio.create_subprocess_exec(
            *args, env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
        )
        try:
            output, _ = await asyncio.wait_for(child.communicate(payload), timeout=33)
        except TimeoutError:
            if child.returncode is None:
                child.kill()
            await child.wait()
            raise CaptureError("Argus did not finish") from None
        if child.returncode != 0:
            raise CaptureError("Argus rejected the catalog")
        return json.loads(output)

    async def run_traversal(self):
        status = Path(self.boundary["scratch"]) / "result.json"
        failure = "live traversal is unverified"
        try:
            ((host, port),) = ctx.master.addons.get("proxyserver").listen_addrs()
            if host != "127.0.0.1":
                raise CaptureError("invalid recorder listener")
            live = await self.call_reader("--staging-endpoint", f"http://{host}:{port}{ROUTE}")
            observation = expected_observation(self.declared_pages, self.observed_pages)
            if self.invalid or len(self.exchanges) != self.observed_pages or live["observation"] != observation:
                raise CaptureError("unexpected live catalog result")
            failure = "sanitization changed the Argus assertion"
            pages = [
                sanitize_page(page, self.boundary["approvedItems"], declared_pages=self.declared_pages,
                              index=index, cursor=cursor, next_cursor=next_cursor,
                              paired_control=self.boundary.get("pairedControl", False))
                for index, (page, cursor, next_cursor, _) in enumerate(self.exchanges)
            ]
            snapshot = pages[0]["snapshot"]
            if any(page["snapshot"] != snapshot for page in pages[1:]):
                raise CaptureError("catalog pages disagree on snapshot metadata")
            digest = snapshot["reference"]["sha256"]
            expected_digest = self.boundary.get("expectedCatalogDigest")
            if expected_digest is not None and digest != expected_digest:
                failure = "paired catalog digests differ"
                raise CaptureError(failure)
            failure = "live traversal is unverified"
            times = live["validationTimes"]
            expected_times = 2 if observation["outcome"] == "passed" else 1
            if len(times) != expected_times or not (instant(snapshot["generatedAt"]) <= instant(times[0])
                                                     <= instant(times[-1]) < instant(snapshot["validUntil"])):
                raise CaptureError("invalid catalog clock evidence")
            failure = "sanitization changed the Argus assertion"
            payload = {"validationTimes": times}
            if self.declared_pages == 1:
                payload["response"] = pages[0]
            else:
                payload["exchanges"] = [{"cursor": page["page"]["cursor"] or "", "response": page} for page in pages]
            verified = await self.call_reader("--staging-verify", payload=encoded(payload))
            if verified != live:
                raise CaptureError("sanitized observation differs")
            entries = [
                har_entry(page, datetime.fromtimestamp(exchange[3], timezone.utc).isoformat())
                for page, exchange in zip(pages, self.exchanges)
            ]
            status.write_bytes(encoded({
                "har": {"log": {"version": "1.2", "creator": {"name": "Release Verification", "version": "1"},
                                "entries": entries}},
                "observation": observation, "catalogDigest": digest,
                "validationTimes": times, "snapshot": {
                    "generatedAt": snapshot["generatedAt"], "validUntil": snapshot["validUntil"],
                },
            }))
        except (CaptureError, OSError, TypeError, ValueError, KeyError, IndexError, AttributeError, RecursionError):
            # Reader and provider messages can include raw evidence. Persist only
            # the fixed stage outcome and discard the exchange with this process.
            status.write_bytes(encoded({"failure": failure}))
        finally:
            self.selected = None
            self.exchanges.clear()
            self.snapshot_id = None
            self.next_cursor = None
            self.seen_cursors.clear()
            ctx.master.shutdown()


def child_env(scratch):
    return {"PATH": os.defpath, "LANG": "C.UTF-8", "TMPDIR": str(scratch), "PYTHONDONTWRITEBYTECODE": "1"}


@contextmanager
def bounded_process(args, **kwargs):
    with subprocess.Popen(args, start_new_session=True, stderr=subprocess.DEVNULL, **kwargs) as child:
        try:
            yield child
        finally:
            # The unreaped leader reserves the group ID even if it crashed
            # before its reader exited. Popen reaps it after group cleanup.
            with suppress(ProcessLookupError):
                os.killpg(child.pid, signal.SIGKILL)


def recorder_exited(child, timeout):
    """Check the exit status without reaping the recorder's group leader."""
    deadline = monotonic() + timeout
    while True:
        status = os.waitid(os.P_PID, child.pid, os.WEXITED | os.WNOHANG | os.WNOWAIT)
        if status is not None:
            return status.si_code == os.CLD_EXITED and status.si_status == 0
        remaining = deadline - monotonic()
        if remaining <= 0:
            return False
        sleep(min(remaining, 0.05))


@contextmanager
def provider_seed(seed):
    """Supply the seed in memory without waiting for the provider to read."""
    with os.fdopen(os.memfd_create("perfeng-catalog-seed", os.MFD_CLOEXEC), "w+b") as stream:
        stream.write(seed)
        stream.seek(0)
        yield stream


def provider_endpoint(pipe):
    endpoint = bytearray()
    deadline = monotonic() + 8
    with selectors.DefaultSelector() as ready:
        ready.register(pipe, selectors.EVENT_READ)
        while len(endpoint) < 256 and not endpoint.endswith(b"\n"):
            if not ready.select(max(0, deadline - monotonic())):
                break
            chunk = os.read(pipe.fileno(), 256 - len(endpoint))
            if not chunk:
                break
            endpoint.extend(chunk)
    match = re.fullmatch(rb"(http://127\.0\.0\.1:[1-9][0-9]{0,4})" + ROUTE.encode() + rb"\n", endpoint)
    if match is None:
        raise CaptureError("disposable provider did not start")
    return match[1].decode()


def record(mitmdump, provider, reader, scratch, approved_items, seed, token, marker, *, pages=(1, 1),
           paired_control=False, expected_digest=None):
    env = child_env(scratch)
    declared, observed = pages
    mode = "staging-single" if declared == 1 else "staging-multi"
    provider_env = dict(env, PERFENG_CATALOG_PILOT=mode, PERFENG_CATALOG_STAGING_TOKEN=token,
                        PERFENG_CATALOG_STAGING_MARKER=marker)
    with provider_seed(seed) as source, bounded_process(
        [provider, "-test.run=^TestServeCatalogPilot$"], env=provider_env, cwd=scratch,
        stdin=source, stdout=subprocess.PIPE,
    ) as upstream:
        origin = provider_endpoint(upstream.stdout)
        args = [mitmdump, "--mode", f"reverse:{origin}", "--listen-host", "127.0.0.1", "--listen-port", "0",
                "--quiet", "--set", f"confdir={scratch / 'mitm'}", "--set", "command_history=false",
                "--set", "connection_strategy=lazy", "--set", "body_size_limit=2m",
                "--set", "rawtcp=false", "--set", "websocket=false", "--set", "upstream_cert=false",
                "--set", "http2=false", "--set", "http3=false", "--set", "onboarding=false",
                "--scripts", str(Path(__file__).resolve())]
        boundary = {"scratch": str(scratch), "reader": str(reader), "approvedItems": approved_items,
                    "declaredPages": declared, "observedPages": observed, "pairedControl": paired_control,
                    "expectedCatalogDigest": expected_digest}
        proxy_env = dict(env, RV_CATALOG_CAPTURE_CONTROL=json.dumps(boundary), RV_CATALOG_CAPTURE_TOKEN=token)
        with bounded_process(args, env=proxy_env, cwd=scratch, stdin=subprocess.DEVNULL,
                             stdout=subprocess.DEVNULL) as proxy:
            if not recorder_exited(proxy, timeout=45):
                raise CaptureError("recorder did not finish")
    result = json.loads((scratch / "result.json").read_bytes())
    if result.get("failure") in ("sanitization changed the Argus assertion", "paired catalog digests differ"):
        raise CaptureError(result["failure"])
    if "failure" in result:
        raise CaptureError("live traversal is unverified")
    return result


def file_sha256(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def snapshot_executable(source, target):
    if not os.access(source, os.X_OK):
        raise CaptureError("staging executable is not executable")
    shutil.copyfile(source, target)
    target.chmod(0o500)
    return file_sha256(target)


def load_seed(seed_path):
    with seed_path.open("rb") as stream:
        seed = stream.read(BODY_LIMIT + 1)
    if len(seed) > BODY_LIMIT or hashlib.sha256(seed).hexdigest() != SEED_SHA256:
        raise CaptureError("seed does not match the reviewed synthetic catalog")
    return seed, [item for page in json.loads(seed) for item in page["items"]]


def publish_capture(export, result, provider_sha, reader_sha, *, paired=False, multi=False):
    har = encoded(result["har"])
    metadata = {
        "schemaVersion": 1,
        "scenario": "perfeng-multi-page" if multi else "perfeng-single-page",
        "traversalID": str(uuid.uuid4()),
        "providerBuildSHA256": provider_sha,
        "readerRevision": reader_sha,
        "assertionRevision": reader_sha,
        "harSHA256": hashlib.sha256(har).hexdigest(),
        "snapshot": result["snapshot"],
        "validationTimes": result["validationTimes"],
        "outcome": result["observation"]["outcome"],
    }
    if paired:
        metadata["observation"] = result["observation"]
    export.mkdir(mode=0o700)
    (export / "catalog.har").write_bytes(har)
    (export / "traversal.json").write_bytes(encoded(metadata))


def place_export(export, out):
    if out.exists():
        raise CaptureError("output directory already exists")
    export.rename(out)


def capture(mitmdump, provider, reader, seed_path, out, *, qualification_seed=None, marker=None):
    """Publish the sanitized HAR and traversal after verifying the single-page assertion."""
    seed, approved_items = load_seed(seed_path)
    if out.exists():
        raise CaptureError("output directory already exists")
    token = "rv-catalog-" + secrets.token_hex(24)
    marker = marker or "rv-catalog-marker-" + secrets.token_hex(16)
    with tempfile.TemporaryDirectory(prefix=".staging-capture-", dir=out.parent) as temp:
        scratch = Path(temp)
        binaries = scratch / "binaries"
        binaries.mkdir(mode=0o700)
        provider_copy, reader_copy = binaries / "provider", binaries / "reader"
        provider_sha = snapshot_executable(provider, provider_copy)
        reader_sha = snapshot_executable(reader, reader_copy)
        result = record(mitmdump, provider_copy, reader_copy, scratch, approved_items,
                        qualification_seed or seed, token, marker)
        export = scratch / "export"
        publish_capture(export, result, provider_sha, reader_sha)
        place_export(export, out)


def capture_comparison(mitmdump, baseline, candidate, reader, seed_path, out):
    seed, control_items = load_seed(seed_path)
    if out.exists():
        raise CaptureError("output directory already exists")
    # Perfeng's staging-multi mode prepends two pages of synthetic resources
    # to the same pinned seed used for the controls.
    multi_items = [
        {"kind": "environment", "state": "ACTIVE", "displayName": "filler environment",
         "reference": {"issuer": ISSUER, "id": f"pilot-env-{index}", "revision": "1", "sha256": "a" * 64}}
        for index in range(2 * PAGE_SIZE)
    ] + control_items
    with tempfile.TemporaryDirectory(prefix=".staging-capture-", dir=out.parent) as temp:
        scratch = Path(temp)
        binaries = scratch / "binaries"
        binaries.mkdir(mode=0o700)
        baseline_copy, candidate_copy, reader_copy = (binaries / name for name in ("baseline", "candidate", "reader"))
        baseline_sha = snapshot_executable(baseline, baseline_copy)
        candidate_sha = snapshot_executable(candidate, candidate_copy)
        reader_sha = snapshot_executable(reader, reader_copy)
        if baseline_sha == candidate_sha:
            raise CaptureError("comparison requires distinct Perfeng builds")
        export = scratch / "export"
        export.mkdir(mode=0o700)
        catalog_digests = {}
        for name, provider, provider_sha, declared, observed in (
            ("baseline", baseline_copy, baseline_sha, 3, 3),
            ("candidate", candidate_copy, candidate_sha, 3, 2),
            ("baseline-control", baseline_copy, baseline_sha, 1, 1),
            ("candidate-control", candidate_copy, candidate_sha, 1, 1),
        ):
            traversal = scratch / name
            traversal.mkdir(mode=0o700)
            items = multi_items if declared == 3 else control_items
            token = "rv-catalog-" + secrets.token_hex(24)
            marker = "rv-catalog-marker-" + secrets.token_hex(16)
            try:
                result = record(mitmdump, provider, reader_copy, traversal, items, seed, token, marker,
                                pages=(declared, observed), paired_control=declared == 1,
                                expected_digest=catalog_digests.get(declared))
            except CaptureError as error:
                raise CaptureError(f"{name}: {error}") from None
            digest = result["catalogDigest"]
            if catalog_digests.setdefault(declared, digest) != digest:
                raise CaptureError(f"{name}: paired catalog digests differ")
            publish_capture(export / name, result, provider_sha, reader_sha, paired=True, multi=declared == 3)
        place_export(export, out)


def interrupted(_signal, _frame):
    raise KeyboardInterrupt


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    provider = parser.add_mutually_exclusive_group(required=True)
    provider.add_argument("--provider", type=Path, help="Perfeng staging test binary for one single-page traversal")
    provider.add_argument("--baseline-provider", type=Path, help="Perfeng baseline staging test binary")
    parser.add_argument("--candidate-provider", type=Path, help="Perfeng controlled candidate staging test binary")
    parser.add_argument("--reader", type=Path, required=True, help="Argus catalog pilot binary")
    parser.add_argument("--seed", type=Path, required=True, help="Perfeng's pinned synthetic catalog example")
    parser.add_argument("--out", type=Path, required=True, help="new output directory under an existing parent")
    args = parser.parse_args()
    if (args.baseline_provider is None) != (args.candidate_provider is None):
        parser.error("--baseline-provider and --candidate-provider are required together")
    mitmdump = shutil.which("mitmdump")
    try:
        resource.setrlimit(resource.RLIMIT_CORE, (0, 0))
        signal.signal(signal.SIGTERM, interrupted)
        if mitmdump is None:
            raise CaptureError("mitmdump is required on PATH")
        recorder = str(Path(mitmdump).resolve())
        reader, seed, out = args.reader.resolve(), args.seed.resolve(), args.out.resolve()
        if args.provider is not None:
            capture(recorder, args.provider.resolve(), reader, seed, out)
        else:
            capture_comparison(recorder, args.baseline_provider.resolve(), args.candidate_provider.resolve(),
                               reader, seed, out)
    except CaptureError as error:
        parser.exit(1, f"capture unverified: {error}\n")
    except KeyboardInterrupt:
        parser.exit(130, "capture unverified: interrupted\n")
    except (OSError, ValueError, KeyError, subprocess.SubprocessError):
        parser.exit(1, "capture unverified: recorder or staging process could not complete\n")
    print("captured one verified staging traversal" if args.provider else "captured four verified staging traversals")


if __name__ == "__main__":
    main()
elif "RV_CATALOG_CAPTURE_CONTROL" in os.environ:
    from mitmproxy import ctx, http

    logging.disable(logging.CRITICAL)
    addons = [CatalogRecorder(os.environ["RV_CATALOG_CAPTURE_TOKEN"], json.loads(os.environ["RV_CATALOG_CAPTURE_CONTROL"]))]
