#!/usr/bin/env bash
# Consumer CI supplies its own trusted executable and a published detail permalink.
set -euo pipefail
detail=${1:?assessment.md permalink}
runner=${2:?approved executable}
out=${3:?output directory}
rv=${4:?release verification executable}
mkdir -p "$out"
printf '%s\n' '{"status":"incomplete","replayAgreement":"unavailable","providerConformance":"not evaluated"}' > "$out/replay.json"
[[ $detail =~ ^https://github[.]com/([A-Za-z0-9][A-Za-z0-9_.-]*/[A-Za-z0-9][A-Za-z0-9_.-]*)/blob/([a-f0-9]{40})/assessment[.]md$ ]]
repo=${BASH_REMATCH[1]} commit=${BASH_REMATCH[2]}
gh api "repos/$repo/contents/replay-case-reference.json?ref=$commit" -H 'Accept: application/vnd.github.raw+json' > "$out/reference.json"
jq -e 'select(.liveFinding=="newly exposed failure" and (.assessmentRevision|test("^[a-f0-9]{64}$"))) |
  {status:"incomplete",replayAgreement:"unavailable",providerConformance:"not evaluated",assessmentRevision,liveFinding}' \
  "$out/reference.json" > "$out/pending.json"
mv "$out/pending.json" "$out/replay.json"
IFS=$'\t' read -r repo commit < <(jq -er '
  select((.repository|test("^[A-Za-z0-9][A-Za-z0-9_.-]*/[A-Za-z0-9][A-Za-z0-9_.-]*$")) and
    (.commit|test("^[a-f0-9]{40}$"))) | [.repository,.commit] | @tsv' "$out/reference.json")
gh api "repos/$repo/contents/replay-case.json?ref=$commit" -H 'Accept: application/vnd.github.raw+json' > "$out/replay-case.json"
env -u GH_TOKEN -u GITHUB_TOKEN "$rv" replay-case --reference "$out/reference.json" \
  --bundle "$out/replay-case.json" --runner "$runner" --out "$out/replay.json"
