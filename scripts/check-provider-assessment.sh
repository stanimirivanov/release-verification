#!/usr/bin/env bash
# Called inside the synthetic signed registry built by check-registered-live.sh.
set -euo pipefail
provider=${1:?pilot provider}
mkfifo finish-runner
jq 'map(if .consumer=="m1/storefront-corrected" then .command=["/bin/cat","finish-runner"] else . end)' routes > assessment-routes
jq 'del(.registrationIdentity)' storefront-original.request > assessment-request
./rv assess --store state --provider "$provider" --target pilot --routes assessment-routes --evidence assessment-evidence < assessment-request |
  while IFS= read -r stage; do
    printf '%s\n' "$stage" >&3
    if jq -e '.summary|contains("1 newly broken · 1 passed · 1 pending")' <<< "$stage" >/dev/null; then
      printf '%s\n' "$stage" > pending-stage
      printf '{"attempts":[]}\n' > finish-runner
    fi
    if jq -e '.summary|contains("1 newly broken · 1 passed · 1 unverified")' <<< "$stage" >/dev/null; then
      printf '%s\n' "$stage" > final-stage
    fi
  done 3> "${RV_ASSESSMENT_STAGES:-stages}"

for stage in pending-stage final-stage; do
  jq -e '. as $s | ([.summary,.detail] | all(contains($s.revision) and contains("m1/storefront-original") and contains("1 newly broken"))) and
    (.detail | contains("retrieves B") and contains("baseline: itemIDs=") and contains("candidate: itemIDs=") and contains("demo") and contains("Consumer revision")) and
    ([.summary,.detail] | all(contains("requestedCursors")|not))' "$stage" >/dev/null
done
jq -e --slurpfile pending pending-stage '
  .revision!=$pending[0].revision and (.summary|contains("1 newly broken · 1 passed · 1 unverified")) and
  (.detail|contains("missing completed live attempt"))' final-stage >/dev/null
echo 'Verified the confirmed break in the pending and terminal provider views.'
