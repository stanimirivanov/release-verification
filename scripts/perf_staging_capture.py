#!/usr/bin/env python3
"""Capture one approved Perfeng staging traversal with mitmdump."""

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


def sanitize_page(page, approved_items):
    """Keep the observed single-page claim, synthetic values and freshness window."""
    snapshot = page["snapshot"]
    reference = snapshot["reference"]
    if not SNAPSHOT_ID.fullmatch(reference["id"]) or not SHA256.fullmatch(reference["sha256"]):
        raise CaptureError("invalid catalog snapshot identity")
    generated_at, valid_until = snapshot["generatedAt"], snapshot["validUntil"]
    instant(generated_at)
    instant(valid_until)
    if type(snapshot["totalItems"]) is not int or not 1 <= snapshot["totalItems"] <= 100:
        raise CaptureError("invalid single-page catalog count")
    result = approved_fields(page, {
        "schemaVersion": 1,
        "kind": "PerformanceCatalogPage",
        "snapshot": {
            "reference": {"issuer": ISSUER, "id": reference["id"], "revision": "1", "sha256": reference["sha256"]},
            "principal": PRINCIPAL,
            "producer": {"identity": {"issuer": ISSUER, "id": "perfeng-control-plane"}, "version": "1.0.0"},
            "generatedAt": generated_at,
            "validUntil": valid_until,
            "complete": True,
            "totalItems": snapshot["totalItems"],
            "totalPages": 1,
        },
        "page": {"index": 0, "cursor": None, "nextCursor": None},
        "items": approved_items,
    })
    result["snapshot"]["reference"]["id"] = "staging-catalog"
    return result


def har_for(page, started_at):
    body = encoded(page).decode()
    entry = {
        "startedDateTime": started_at, "time": 0,
        "timings": {"send": 0, "wait": 0, "receive": 0}, "cache": {},
        "request": {
            "method": "GET", "url": HAR_URL, "httpVersion": "HTTP/1.1", "headers": [],
            "cookies": [], "queryString": [], "headersSize": -1, "bodySize": 0,
        },
        "response": {
            "status": 200, "statusText": "OK", "httpVersion": "HTTP/1.1",
            "headers": [{"name": "Content-Type", "value": MEDIA_TYPE}], "cookies": [],
            "redirectURL": "", "headersSize": -1, "bodySize": len(body),
            "content": {"size": len(body), "mimeType": MEDIA_TYPE, "text": body},
        },
    }
    return {"log": {"version": "1.2", "creator": {"name": "Release Verification", "version": "1"}, "entries": [entry]}}


class CatalogRecorder:
    def __init__(self, token, boundary):
        self.token = "Bearer " + token
        self.boundary = boundary
        self.selected = None
        self.exchange = None
        self.repeated = False
        self.task = None

    def accepts(self, method, path, body, auth):
        return (method == "GET" and path == ROUTE and body == b"" and len(auth) == 1
                and hmac.compare_digest(auth[0].encode(errors="surrogateescape"), self.token.encode()))

    def request(self, flow):
        request = flow.request
        auth = request.headers.get_all("authorization")
        if not self.accepts(request.method, request.path, request.raw_content, auth):
            flow.response = http.Response.make(403, b"")
            return
        if self.selected is not None:
            self.repeated = True
            flow.response = http.Response.make(409, b"")
            return
        self.selected = flow

    def response(self, flow):
        response = flow.response
        if (self.selected is flow and response.status_code == 200
                and response.headers.get_all("content-type") == [MEDIA_TYPE]
                and not response.headers.get_all("content-encoding")
                and response.raw_content and len(response.raw_content) <= BODY_LIMIT):
            self.exchange = (response.raw_content, flow.request.timestamp_start)

    def running(self):
        self.task = asyncio.create_task(self.run_traversal())

    async def call_reader(self, flag, value=None, payload=None):
        args = [self.boundary["reader"], flag]
        if value is not None:
            args.append(value)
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
        data = json.loads(output)
        if data["observation"]["outcome"] != "passed":
            raise CaptureError("Argus rejected the catalog")
        return data

    async def run_traversal(self):
        status = Path(self.boundary["scratch"]) / "result.json"
        failure = "live traversal is unverified"
        try:
            ((host, port),) = ctx.master.addons.get("proxyserver").listen_addrs()
            if host != "127.0.0.1":
                raise CaptureError("invalid recorder listener")
            live = await self.call_reader("--staging-endpoint", f"http://{host}:{port}{ROUTE}")
            if self.repeated or self.exchange is None:
                raise CaptureError("expected one catalog exchange")
            raw, started = self.exchange
            page = sanitize_page(json.loads(raw), self.boundary["approvedItems"])
            snapshot = page["snapshot"]
            times = live["validationTimes"]
            if len(times) != 2 or not (instant(snapshot["generatedAt"]) <= instant(times[0])
                                      <= instant(times[1]) < instant(snapshot["validUntil"])):
                raise CaptureError("invalid catalog clock evidence")
            failure = "sanitization changed the Argus assertion"
            verified = await self.call_reader("--staging-verify", payload=encoded({
                "response": page, "validationTimes": times,
            }))
            if verified != live:
                raise CaptureError("sanitized observation differs")
            har = har_for(page, datetime.fromtimestamp(started, timezone.utc).isoformat())
            status.write_bytes(encoded({"har": har, "validationTimes": times, "snapshot": {
                "generatedAt": snapshot["generatedAt"], "validUntil": snapshot["validUntil"],
            }}))
        except (CaptureError, OSError, TypeError, ValueError, KeyError, IndexError, AttributeError):
            # Reader and provider messages can include raw evidence. Persist only
            # the fixed stage outcome and discard the exchange with this process.
            status.write_bytes(encoded({"failure": failure}))
        finally:
            self.selected = None
            self.exchange = None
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


def record(mitmdump, provider, reader, scratch, approved_items, seed, token, marker):
    env = child_env(scratch)
    provider_env = dict(env, PERFENG_CATALOG_PILOT="staging-single", PERFENG_CATALOG_STAGING_TOKEN=token,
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
        boundary = {"scratch": str(scratch), "reader": str(reader), "approvedItems": approved_items}
        proxy_env = dict(env, RV_CATALOG_CAPTURE_CONTROL=json.dumps(boundary), RV_CATALOG_CAPTURE_TOKEN=token)
        with bounded_process(args, env=proxy_env, cwd=scratch, stdin=subprocess.DEVNULL,
                             stdout=subprocess.DEVNULL) as proxy:
            if not recorder_exited(proxy, timeout=45):
                raise CaptureError("recorder did not finish")
    result = json.loads((scratch / "result.json").read_bytes())
    if result.get("failure") == "sanitization changed the Argus assertion":
        raise CaptureError("sanitization changed the Argus assertion")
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


def capture(mitmdump, provider, reader, seed_path, out, *, qualification_seed=None, marker=None):
    """Publish the sanitized HAR and traversal together after the paired assertion."""
    with seed_path.open("rb") as stream:
        seed = stream.read(BODY_LIMIT + 1)
    if len(seed) > BODY_LIMIT or hashlib.sha256(seed).hexdigest() != SEED_SHA256:
        raise CaptureError("seed does not match the reviewed synthetic catalog")
    if out.exists():
        raise CaptureError("output directory already exists")
    approved_items = [item for page in json.loads(seed) for item in page["items"]]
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
        har = encoded(result["har"])
        metadata = {
            "schemaVersion": 1,
            "scenario": "perfeng-single-page",
            "traversalID": str(uuid.uuid4()),
            "providerBuildSHA256": provider_sha,
            "readerRevision": reader_sha,
            "assertionRevision": reader_sha,
            "harSHA256": hashlib.sha256(har).hexdigest(),
            "snapshot": result["snapshot"],
            "validationTimes": result["validationTimes"],
            "outcome": "passed",
        }
        export = scratch / "export"
        export.mkdir(mode=0o700)
        (export / "catalog.har").write_bytes(har)
        (export / "traversal.json").write_bytes(encoded(metadata))
        if out.exists():
            raise CaptureError("output directory already exists")
        export.rename(out)


def interrupted(_signal, _frame):
    raise KeyboardInterrupt


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--provider", type=Path, required=True, help="Perfeng staging test binary")
    parser.add_argument("--reader", type=Path, required=True, help="Argus catalog pilot binary")
    parser.add_argument("--seed", type=Path, required=True, help="Perfeng's pinned synthetic catalog example")
    parser.add_argument("--out", type=Path, required=True, help="new output directory under an existing parent")
    args = parser.parse_args()
    mitmdump = shutil.which("mitmdump")
    try:
        resource.setrlimit(resource.RLIMIT_CORE, (0, 0))
        signal.signal(signal.SIGTERM, interrupted)
        if mitmdump is None:
            raise CaptureError("mitmdump is required on PATH")
        capture(str(Path(mitmdump).resolve()), args.provider.resolve(), args.reader.resolve(),
                args.seed.resolve(), args.out.resolve())
    except CaptureError as error:
        parser.exit(1, f"capture unverified: {error}\n")
    except KeyboardInterrupt:
        parser.exit(130, "capture unverified: interrupted\n")
    except (OSError, ValueError, KeyError, subprocess.SubprocessError):
        parser.exit(1, "capture unverified: recorder or staging process could not complete\n")
    print("captured one verified staging traversal")


if __name__ == "__main__":
    main()
elif "RV_CATALOG_CAPTURE_CONTROL" in os.environ:
    from mitmproxy import ctx, http

    logging.disable(logging.CRITICAL)
    addons = [CatalogRecorder(os.environ["RV_CATALOG_CAPTURE_TOKEN"], json.loads(os.environ["RV_CATALOG_CAPTURE_CONTROL"]))]
