#!/usr/bin/env bash
# Exercise signed publication, scoped runner routing and all six live M1 cells.
set -euo pipefail
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
build=(go build -trimpath -buildvcs=false)
"${build[@]}" -o "$work/rv" ./cmd/rv
"${build[@]}" -o "$work/runner" ./cmd/pagination-live-runner
for side in baseline candidate; do
  "${build[@]}" -ldflags "-X main.variant=$side" -o "$work/$side" ./cmd/catalog
done
clients=(storefront-original catalog-export storefront-corrected)
for client in "${clients[@]}"; do
  "${build[@]}" -ldflags "-X main.variant=$client" -o "$work/$client" ./cmd/catalog-client
done
assess_check="$PWD/scripts/check-provider-assessment.sh"
history_check="$PWD/scripts/check-assessment-history.sh"
published_check="$PWD/scripts/check-published-pagination.sh"
cd "$work"
provider=${RV_PILOT_PROVIDER:-m1/catalog}
sha() { sha256sum "$1" | cut -d' ' -f1; }
ssh-keygen -q -t ed25519 -N '' -f key
echo '[]' > routes
for client in "${clients[@]}"; do
  printf 'demo/m1/%s %s\n' "$client" "$(cat key.pub)" >> signers
  jq -n --arg provider "$provider" --arg c "m1/$client" --arg rev "$(sha "$client")" --arg a "$(sha runner)" '{
    owner:"demo",consumer:$c,consumerRevision:$rev,id:"listing",assertion:"retrieves B",assertionRevision:$a,
    runner:"listing-ci",provider:$provider,target:"pilot",disclosure:{audience:[("github:"+$provider)],fields:["outcome","consumer","owner","revisions","assertion","output.itemIDs"]}}' > registration.json
  if [[ $client == storefront-original && -n ${RV_PAGINATION_FIXTURE:-} ]]; then
    jq '.disclosure.fields += ["replay"]' registration.json > next
    mv next registration.json
  fi
  ssh-keygen -q -Y sign -n rv-registration-v1 -f key < registration.json > sig
  jq -n --rawfile document registration.json --rawfile signature sig '{document:$document,signature:$signature}' |
    ./rv registration publish --store state --signers signers >/dev/null
  jq --arg c "$client" --arg d "$work" '. + [{owner:"demo",consumer:("m1/"+$c),runner:"listing-ci",
    command:[($d+"/runner"),"-producer","listing-ci","-consumer",($d+"/"+$c),"-baseline",($d+"/baseline"),"-candidate",($d+"/candidate")]}]' routes > next
  mv next routes
done
base=$(git hash-object --stdin <<< "synthetic baseline source")
head=$(git hash-object --stdin <<< "synthetic candidate source")
base=${RV_PILOT_BASE:-$base}
head=${RV_PILOT_HEAD:-$head}
run=(./rv live --store state --provider "$provider" --target pilot --routes routes)
for client in "${clients[@]}"; do
  jq -n --argjson pr "${RV_PILOT_PR:-20}" --arg key "demo/m1/$client/listing" --arg b "$base" --arg h "$head" --arg left "$(sha baseline)" --arg right "$(sha candidate)" '{
    registrationIdentity:$key,pullRequest:{number:$pr,head:$h},base:$b,baselineSHA256:$left,candidateSHA256:$right}' > "$client.request"
  "${run[@]}" --evidence retained < "$client.request" > "$client.report"
  jq -e --arg c "$client" '
    (.attempts | length)==2 and .attempts[0].output.itemIDs==["B"] and
    (if $c=="storefront-original" then .finding=="newly exposed failure" and .attempts[1].output.itemIDs==[] and .attempts[1].output.requestedCursors==[""]
     else .finding=="passed" and .attempts[1].output.itemIDs==["B"] and .attempts[1].output.requestedCursors==["","C"] end)' "$client.report" >/dev/null
  if [[ -n ${RV_LIVE_REPORT_DIR:-} ]]; then
    mkdir -p "$RV_LIVE_REPORT_DIR"
    cp "$client.report" "$RV_LIVE_REPORT_DIR/$client.json"
  fi
  jq -c '{consumer:.request.receipt.registration.consumer,finding,observations:[.attempts[].output.itemIDs]}' "$client.report"
done

if [[ -n ${RV_PAGINATION_FIXTURE:-} ]]; then
  "$published_check" "$provider"
  exit
fi

"$assess_check" "$provider"
"$history_check" "$provider"

# Redeliver from the authorized route; mutate evidence only in isolated controls.
jq 'map(.command=["/bin/cat","reply"])' routes > next
mv next routes
check() {
  jq "{attempts:($1)}" storefront-original.report > reply
  "${run[@]}" --evidence "$2" < storefront-original.request > control
  jq -e "$3" control >/dev/null
}
check '.attempts' retained '.finding=="newly exposed failure" and (.attempts|length)==2'
check '[.attempts[1] | .outcome="passed" | .output.itemIDs=["B"]]' retained '.finding=="unresolved" and (.reason|contains("conflicting"))'
check '.attempts + [.attempts[1] | .attemptID="fresh-retry" | .outcome="passed"]' retries '.finding=="unresolved"'
check '.attempts | .[0].providerSHA256=.[1].providerSHA256' digest '.finding=="unresolved"'
check '.attempts | .[1].startingConditions.seed="different"' seed '.finding=="unresolved"'
check '.attempts | .[1].configuration.category="other"' config '.finding=="unresolved"'
check '.attempts | .[0].outcome="failed" | .[1].outcome="passed"' recovery '.finding=="recovered"'
check '.attempts | .[0].outcome="failed"' existing '.finding=="baseline failure"'
check '.attempts | .[1].outcome="interrupted" | .[1].output=null' stopped '.finding=="unresolved" and .attempts[1].outcome=="interrupted"'
check '[.attempts[0]]' missing '.finding=="unresolved"'
check '.attempts | .[1].mode="replay"' replay '.finding=="unresolved"'
check '.attempts | .[1].assertionRevision=.[1].consumerRevision' assertion '.finding=="unresolved"'
check '.attempts | .[1].consumerRevision=.[1].assertionRevision' consumer '.finding=="unresolved"'
check '.attempts | .[1].producer="other-runner"' producer '.finding=="unresolved"'
check '.attempts | .[1].requestID="older-request"' stale '.finding=="unresolved"'
check '.attempts + [.attempts[1] | .attemptID="interrupted-before-completion" | .outcome="interrupted" | .output=null]' retried '.finding=="newly exposed failure" and (.attempts|length)==3'
echo '[]' > routes
"${run[@]}" --evidence unrouted < storefront-original.request |
  jq -e '.finding=="unresolved" and .transportIssue!=null' >/dev/null
