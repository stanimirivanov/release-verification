#!/usr/bin/env bash
# Qualify the archive with the independently maintained Perfeng catalog and Argus reader.
set -euo pipefail
umask 077
if [[ $# != 7 ]]; then
  echo 'usage: check-benchmark-archive.sh RV ARGUS_PILOT_SCRIPT ARGUS_RUNNER BASELINE CANDIDATE SEED NEW_OUT' >&2
  exit 2
fi
rv=$(realpath "$1")
pilot=$(realpath "$2")
runner=$(realpath "$3")
baseline=$(realpath "$4")
candidate=$(realpath "$5")
seed=$(realpath "$6")
mkdir "$7"
out=$(realpath "$7")
trap 'rm -f -- "$out/fixture-key"' EXIT
provider=stanimirivanov/perfeng-control-plane
target=performance-catalog-pilot
base=35a57a3793703be81f824900c199bdf4bb76e7e9
head=68b46a16f2d890424e837446344b57fb24900533
seed_sha=$(sha256sum "$seed" | cut -d' ' -f1)
enrolled=$(date -u '+%Y-%m-%dT%H:%M:%SZ')
"$pilot" "$rv" "$runner" "$baseline" "$candidate" "$seed" 380 "$base" "$head" "$out"

cd "$out"
# The pilot signer is local to this run. Retain the public signer and signed documents.
rm fixture-key
request="request-$head.json"
registry=(--store state --provider "$provider" --target "$target")
jq '.pullRequest' "$request" | "$rv" registration discover "${registry[@]}" > snapshot.json
for check in continuation single-page unavailable; do
  identity="argus-pilot/stanimirivanov/argus/$check"
  jq --arg identity "$identity" '.registrationIdentity=$identity' "$request" |
    "$rv" live "${registry[@]}" --routes "routes-$head.json" --evidence live > "$check-final.json"
done

jq --slurpfile snapshot snapshot.json \
  --slurpfile continuation continuation-final.json --slurpfile single single-page-final.json \
  --slurpfile unavailable unavailable-final.json --arg at "$enrolled" --arg seed "$seed_sha" '
  . + {
    snapshot:$snapshot[0], lineage:{cohort:"pilot",enrolledAt:$at},
    eligible: (["continuation","single-page","unavailable"] | map({
      registrationIdentity:("argus-pilot/stanimirivanov/argus/"+.),
      required:(. != "single-page"), prerequisites:[],
      seed:$seed, environment:"disposable loopback Perfeng fixture, Linux",
      scenario:{
        configuration:{scenario:("single-page="+((. == "single-page") | tostring))},
        startingConditions:{fixture:"fresh fixture provider and authorized checkout profile",fixtureSHA256:$seed}
      }
    })),
    observations: ([$continuation[0],$single[0],$unavailable[0]] | map({report:.}))
  }' "$request" > enrollment.json
"$rv" benchmark archive < enrollment.json > archive.json
jq '{episodes:[.]}' archive.json | "$rv" benchmark split > split.json

jq -e '
  (.checks | map(.finding)) == ["newly exposed failure","passed","incomplete"] and
  (.checks[0].report.attempts | map(select(.side=="baseline" and .outcome=="passed" and .output.pages==2 and .output.profile=="checkout-smoke")) | length)==2 and
  (.checks[0].report.attempts | map(select(.side=="candidate" and .outcome=="failed" and .output.pages==1 and .output.catalog=="rejected incomplete snapshot")) | length)==2 and
  (.checks[1].report.attempts | length)==4 and
  all(.checks[1].report.attempts[]; .outcome=="passed" and .output.pages==1) and
  .checks[2].report.transportIssue=="registered runner has no configured route" and
  (.controlComplete|not) and (.costsComplete|not)' archive.json >/dev/null
jq -e '
  (.groups | length)==1 and .groups[0].split=="pilot" and
  .census.completeHoldoutGroups==0 and .census.confirmedHoldoutGroups==0 and
  .census.completeGroupGap==50 and .census.confirmedGroupGap==20' split.json >/dev/null
jq '{snapshotRevision:.snapshot.snapshotRevision,controlComplete,costsComplete,exclusions,
  checks:[.checks[] | {registrationIdentity,required,finding,exclusions,attempts:(.report.attempts|length)}]}' archive.json
