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
trap 'rm -f -- "$out/primer/fixture-key"' EXIT
provider=stanimirivanov/perfeng-control-plane
target=performance-catalog-pilot
base=35a57a3793703be81f824900c199bdf4bb76e7e9
head=68b46a16f2d890424e837446344b57fb24900533
sha() { sha256sum "$1" | cut -d' ' -f1; }

cd "$out"
export LC_ALL=C TZ=UTC
cp -- "$seed" seed.json
seed_sha=$(sha seed.json)
jq -n --arg system "$(uname -s)" --arg kernel "$(uname -r)" --arg machine "$(uname -m)" \
  --arg locale "$LC_ALL" --arg timezone "$TZ" '
  {system:$system,kernelRelease:$kernel,machine:$machine,locale:$locale,timezone:$timezone,
   providerTransport:"loopback",providerLifecycle:"fresh disposable process per attempt"}' > environment.json
environment_sha=$(sha environment.json)

# Use the independent script to publish registrations and verify the fixture setup.
"$pilot" "$rv" "$runner" "$baseline" "$candidate" "$out/seed.json" 380 "$base" "$head" "$out/primer"
rm primer/fixture-key
request="primer/request-$head.json"
registry=(--store primer/state --provider "$provider" --target "$target")
jq '.pullRequest' "$request" | "$rv" registration discover "${registry[@]}" > snapshot.json
jq -e --arg dir "$out/live" '
  map(.command |= (
    index("--capture") as $i |
    if $i == null then error("pilot route is missing --capture")
    else .[$i + 1] = ($dir + "/" + (.[$i + 1] | split("/") | last))
    end
  ))' "primer/routes-$head.json" > routes.json

# Freeze the enrollment before invoking any of the attempts used for qualification.
jq --slurpfile snapshot snapshot.json --arg at "$(date -u '+%Y-%m-%dT%H:%M:%SZ')" \
  --arg seed "$seed_sha" --arg environment "$environment_sha" '
  . + {
    snapshot:$snapshot[0], lineage:{cohort:"pilot",enrolledAt:$at},
    eligible: (["continuation","single-page","unavailable"] | map({
      registrationIdentity:("argus-pilot/stanimirivanov/argus/"+.),
      required:(. != "single-page"), prerequisites:[],
      seed:("sha256:"+$seed), environment:("sha256:"+$environment),
      scenario:{
        configuration:{scenario:("single-page="+((. == "single-page") | tostring))},
        startingConditions:{fixture:"fresh fixture provider and authorized checkout profile",fixtureSHA256:$seed}
      }
    }))
  }' "$request" > frozen-enrollment.json

mkdir live
for check in continuation single-page unavailable; do
  identity="argus-pilot/stanimirivanov/argus/$check"
  jq -e --arg identity "$identity" --slurpfile enrollment frozen-enrollment.json '
    ($enrollment[0].eligible[] | select(.registrationIdentity == $identity)) as $check |
    . + {registrationIdentity:$check.registrationIdentity,scenario:$check.scenario}
  ' "$request" > "live/$check-request.json"
  attempts=2
  if [[ $check == unavailable ]]; then
    attempts=1
  fi
  for (( run=1; run<=attempts; run++ )); do
    "$rv" live "${registry[@]}" --routes routes.json --evidence live \
      < "live/$check-request.json" > "live/$check-final.json"
  done
  jq -e -s '(.[0].attempts | map(.attemptID)) as $primer |
    all(.[1].attempts[]; .attemptID as $id | ($primer | index($id)) == null)
  ' "primer/$check-$head.json" "live/$check-final.json" >/dev/null
  [[ "live/$check-final.json" -nt frozen-enrollment.json ]]
done

jq --slurpfile continuation live/continuation-final.json --slurpfile single live/single-page-final.json \
  --slurpfile unavailable live/unavailable-final.json '
  . + {observations: ([$continuation[0],$single[0],$unavailable[0]] | map({report:.}))}
' frozen-enrollment.json > enrollment.json
"$rv" benchmark archive < enrollment.json > archive.json
jq '{episodes:[.]}' archive.json | "$rv" benchmark split > split.json
jq --slurpfile split split.json '{episodes:[.],split:$split[0]}' archive.json |
  "$rv" benchmark census > census.json

jq -e --arg seed "$(sha seed.json)" --arg environment "$(sha environment.json)" '
  all(.eligible[]; .seed==("sha256:"+$seed) and .environment==("sha256:"+$environment) and
    .scenario.startingConditions.fixtureSHA256==$seed)
' frozen-enrollment.json >/dev/null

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
  (has("census")|not) and (.groups[0].episodes[0] | has("confirmedBreak") | not)' split.json >/dev/null
jq -e '
  .completeHoldoutGroups==0 and .confirmedHoldoutGroups==0 and
  .completeGroupGap==50 and .confirmedGroupGap==20 and .pairGap==2' census.json >/dev/null
jq '{snapshotRevision:.snapshot.snapshotRevision,controlComplete,costsComplete,exclusions,
  checks:[.checks[] | {registrationIdentity,required,finding,exclusions,attempts:(.report.attempts|length)}]}' archive.json
