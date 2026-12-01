#!/usr/bin/env bash
# Consumer CI supplies an approved artifact and a separate trusted signer policy.
set -euo pipefail

if [[ $# != 5 ]]; then
  echo 'usage: consumer-staging.sh ARTIFACT_DIR BUNDLE_SHA256 ALLOWED_SIGNERS REPORT RV' >&2
  exit 2
fi
artifact=$1
expected_sha=$2
signers=$3
report=$4
rv=$5

write_incomplete() {
  printf '{"status":"incomplete","stage":"%s"}\n' "$1" > "$report"
}

write_incomplete "artifact preparation"
if [[ ! $expected_sha =~ ^[0-9a-f]{64}$ ]]; then
  echo 'Expected a lowercase bundle SHA-256' >&2
  exit 1
fi

for name in bundle.json review.json perfeng.sig argus.sig argus-catalog; do
  if [[ ! -f "$artifact/$name" || -L "$artifact/$name" ]]; then
    echo "Missing regular artifact file $name" >&2
    exit 1
  fi
done

env -u GH_TOKEN -u GITHUB_TOKEN "$rv" replay-approved-staging \
  --bundle "$artifact/bundle.json" --sha256 "$expected_sha" \
  --review "$artifact/review.json" --perfeng-signature "$artifact/perfeng.sig" \
  --argus-signature "$artifact/argus.sig" --signers "$signers" \
  --runner "$artifact/argus-catalog" --out "$report"

if ! jq -e --arg sha "$expected_sha" '
  .status == "verified" and .bundleSHA256 == $sha and
  (.approval | type) == "object" and .liveFinding == "newly exposed failure" and
  (.cases | keys) == ["baseline", "baseline-control", "candidate", "candidate-control"] and
  ([.cases[] | select(.status != "verified" or .replayAgreement != "agreed")] | length) == 0 and
  .cases.baseline.observation.outcome == "passed" and
  .cases.candidate.observation.outcome == "failed" and
  .cases.candidate.observation.output.catalog == "rejected incomplete snapshot" and
  .cases["baseline-control"].observation.outcome == "passed" and
  .cases["candidate-control"].observation.outcome == "passed"
' "$report" >/dev/null; then
  write_incomplete "consumer result verification"
  exit 1
fi
