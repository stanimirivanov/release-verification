#!/usr/bin/env bash
set -euo pipefail
if [[ $# != 2 || ! $1 =~ ^[0-9a-f]{40}$ || ! $2 =~ ^[0-9a-f]{64}$ ]]; then
  echo 'Expected a full registration commit and document SHA-256' >&2
  exit 2
fi
revision=$1
digest=$2
if [[ $(git cat-file -t "$revision" 2>/dev/null) != commit ]] || ! git merge-base --is-ancestor "$revision" HEAD; then
  echo 'The registration commit must be in the publisher checkout history' >&2
  exit 1
fi
document=$(mktemp)
trap 'rm -f -- "$document"' EXIT
git show "$revision:benchmark/microcks-registration.json" > "$document"
if [[ $(sha256sum "$document" | cut -d ' ' -f 1) != "$digest" ]]; then
  echo 'The registration document does not match the reviewed SHA-256' >&2
  exit 1
fi
if ! iconv -f UTF-8 -t UTF-8 "$document" >/dev/null 2>&1; then
  echo 'The registration document must be valid UTF-8 for the signed envelope' >&2
  exit 1
fi
jq -se 'length == 1 and (.[0] | type == "object" and
  ((keys - ["owner", "consumer", "id", "consumerRevision", "assertion", "assertionRevision",
    "runner", "provider", "target", "disclosure"]) | length == 0) and
  .owner == "stanimirivanov" and .consumer == "stanimirivanov/release-verification" and
  .id == "openapi-pagination" and .runner == "microcks-conformance-ci" and
  .provider == "microcks/microcks" and .target == "microcks-native-pagination")' "$document" >/dev/null
cat -- "$document"
