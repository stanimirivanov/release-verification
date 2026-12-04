"""Shared source record validation and publication for the offline Microcks ledger tools."""

import ctypes
from datetime import datetime
from decimal import Decimal
import hashlib
import json
import os
from pathlib import Path
import re
import tempfile


PROVIDER = "microcks/microcks"
CONSUMER = "stanimirivanov/release-verification"
REVISION = re.compile(r"(?:[0-9a-f]{40}|[0-9a-f]{64})")
DIGEST = re.compile(r"sha256:[0-9a-f]{64}")


class VerificationError(Exception):
    pass


class NumberToken(tuple):
    """Distinguish JSON numbers from booleans and preserve the original numeric spelling."""

    def __new__(cls, token):
        return super().__new__(cls, (token,))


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


def require_revision_coordinates(pr, base, label):
    require(isinstance(pr, dict) and set(pr) <= {"number", "head", "capability"}
            and type(pr.get("number")) is int and pr["number"] > 0
            and ("capability" not in pr or isinstance(pr["capability"], str)
                 and (not pr["capability"] or re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_.-]*", pr["capability"])))
            and all(isinstance(value, str) and REVISION.fullmatch(value) for value in (pr.get("head"), base)),
            f"{label} requires an exact PR head and base")


def check_coordinates(row, details, previous, closed_at):
    label = f"sequence {row['sequence']}"
    require_revision_coordinates(row.get("pullRequest"), row.get("base"), label)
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


def cursor_token(value):
    return text(value) or type(value) is int and value >= 0


def paired_images(builds, row, label):
    """Validate the decoded receipt against the revision and return its two image digests."""
    images = []
    for side, expected in (("baseline", row["base"]), ("candidate", row["pullRequest"]["head"])):
        build = builds.get(side)
        require(isinstance(build, dict) and build.get("side") == side and build.get("revision") == expected
                and isinstance(build.get("ociManifest"), str) and DIGEST.fullmatch(build["ociManifest"]),
                f"{label} build receipt does not identify the exact pair and images")
        images.append(build["ociManifest"])
    return tuple(images)


def build_identity(row, images):
    """Identify a distinct PR build pair, independently of its delivery and receipt."""
    return row["pullRequest"]["number"], row["base"], row["pullRequest"]["head"], images


def verify_revision_reviews(row, reviews, policy, observed, closed_at, label):
    """Bind decoded eligibility and lineage reviews to the exact source revision."""
    coordinates = {key: row[key] for key in ("sequence", "pullRequest", "base", "event")}
    coordinates["provider"] = PROVIDER
    for field, reviewed in reviews:
        name = {"eligibilityDecision": "eligibility decision", "lineageReview": "lineage review"}[field]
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


def publish_output(output, files, *, validate=None):
    """Stage retained bytes, validate them if requested, and publish at an unused path."""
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
            path = Path(staging) / name
            path.parent.mkdir(parents=True, exist_ok=True)
            with path.open("xb") as file:
                file.write(data)
        if validate is not None:
            validate(Path(staging).resolve())
        require(rename(at_fdcwd, os.fsencode(staging), at_fdcwd, os.fsencode(output), rename_noreplace) == 0,
                "unable to publish the complete output to a new directory")
