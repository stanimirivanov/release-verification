#!/usr/bin/env bash
set -euo pipefail
out=${1:?supply an output directory}
mkdir -p "$out"
# Keep an incomplete verdict even if the artifact cannot be fetched.
echo '{"status":"incomplete","stage":"artifact retrieval"}' > "$out/shared-regression.json"
# Retry read-only artifact requests on transient server errors. Start each
# attempt with a fresh file so a partial response cannot contaminate the next.
fetch_artifact() {
  local endpoint=$1 destination=$2 attempt error
  shift 2
  for attempt in 1 2 3 4; do
    if error=$(gh api "$endpoint" "$@" 2>&1 > "$destination"); then
      return 0
    fi
    printf '%s\n' "$error" >&2
    if [[ $attempt == 4 || ! $error =~ HTTP[[:space:]]+(500|502|503|504)([^0-9]|$) ]]; then
      return 1
    fi
    sleep "$((1 << (attempt - 1)))"
  done
}

# Start at a commit-pinned web detail or at the filtered detail artifact from
# the trusted provider workflow. The legacy M1 input tuple is still accepted.
artifact_name=catalog-provider-evidence
commit_rx='^[a-f0-9]{40}$'
sha_rx='^[a-f0-9]{64}$'
repo_rx='^[A-Za-z0-9][A-Za-z0-9_.-]*/[A-Za-z0-9][A-Za-z0-9_.-]*$'
id_rx='^[1-9][0-9]*$'
artifact_repo=$GITHUB_REPOSITORY
fetch_zip() {
  local repo=$1 run=$2 artifact=$3 name=$4 destination=$5
  local api="repos/$repo/actions/artifacts/$artifact"
  fetch_artifact "$api" "$out/artifact-metadata.json"
  jq -e --arg run "$run" --arg name "$name" \
    '.name == $name and (.expired | not) and (.workflow_run.id | tostring) == $run' "$out/artifact-metadata.json" >/dev/null
  fetch_artifact "$api/zip" "$destination"
}

if [[ -n ${ASSESSMENT_DETAIL:-} || -n ${ASSESSMENT_ARTIFACT_ID:-} ]]; then
  ref="$out/pagination-replay.json"
  if [[ -n ${ASSESSMENT_DETAIL:-} ]]; then
    [[ -z ${ASSESSMENT_ARTIFACT_ID:-} ]]
    [[ $ASSESSMENT_DETAIL =~ ^https://github[.]com/([^/]+/[^/]+)/blob/([a-f0-9]{40})/assessment[.]md$ ]]
    repo=${BASH_REMATCH[1]} commit=${BASH_REMATCH[2]}
    [[ $repo =~ $repo_rx ]]
    fetch_artifact "repos/$repo/contents/pagination-replay.json?ref=$commit" "$ref" -H 'Accept: application/vnd.github.raw+json'
  else
    [[ $PRODUCER_RUN =~ $id_rx && $ASSESSMENT_ARTIFACT_ID =~ $id_rx ]]
    fetch_zip "$GITHUB_REPOSITORY" "$PRODUCER_RUN" "$ASSESSMENT_ARTIFACT_ID" catalog-pagination-assessment "$out/assessment.zip"
    unzip -p "$out/assessment.zip" pagination-replay.json > "$ref"
  fi
  IFS=$'\t' read -r artifact_repo PRODUCER_RUN ARTIFACT_ID SHA256 case_sha runner assessment live_finding < <(
    jq -er --arg repo "$repo_rx" --arg id "$id_rx" --arg sha "$sha_rx" --arg commit "$commit_rx" '
      select((.repository|test($repo)) and ([.producerRun,.artifactID]|all(test($id)))
      and ([.bundleSHA256,.caseSHA256,.assessmentRevision]|all(test($sha))) and (.runnerRevision|test($commit))
      and .liveFinding=="newly exposed failure") |
      [.repository,.producerRun,.artifactID,.bundleSHA256,.caseSHA256,.runnerRevision,.assessmentRevision,.liveFinding]|@tsv' "$ref")
  artifact_name=catalog-pagination-replay
  export RV_ASSESSMENT_REVISION="$assessment" RV_LIVE_FINDING="$live_finding"
  jq -n --arg revision "$assessment" --arg finding "$live_finding" \
    '{status:"incomplete",stage:"artifact retrieval",assessmentRevision:$revision,liveFinding:$finding,replayAgreement:"unavailable",providerConformance:"not evaluated"}' > "$out/shared-regression.json"
  [[ $(git rev-parse HEAD) == "$runner" ]] || { echo "checkout the pinned replay runner $runner" >&2; exit 1; }
fi

[[ $PRODUCER_RUN =~ $id_rx && $ARTIFACT_ID =~ $id_rx && $SHA256 =~ $sha_rx ]]
fetch_zip "$artifact_repo" "$PRODUCER_RUN" "$ARTIFACT_ID" "$artifact_name" "$out/download.zip"
# Extract only the two known members required for offline replay.
for file in pagination-case.json "$SHA256.tar.gz"; do
  unzip -p "$out/download.zip" "run-3/$file" > "$out/$file"
done
if [[ -n ${case_sha:-} ]] && ! printf '%s  %s\n' "$case_sha" "$out/pagination-case.json" | sha256sum --check --status; then
  echo 'incomplete: published case digest mismatch' >&2
  exit 1
fi
env -u GH_TOKEN -u GITHUB_TOKEN go run ./cmd/rv replay --bundle "$out/$SHA256.tar.gz" --sha256 "$SHA256" --out "$out"
