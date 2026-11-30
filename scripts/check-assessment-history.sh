#!/usr/bin/env bash
# Called from the isolated M1 registry fixture in check-registered-live.sh.
set -euo pipefail
provider=$1
sha(){ sha256sum "$1"|cut -d' ' -f1; }
register(){
  local client=$1
  jq -n --arg p "$provider" --arg c "m1/$client" --arg rev "$(sha "$client")" --arg assertion "$(sha runner)" '{
    owner:"demo",consumer:$c,consumerRevision:$rev,id:"listing",assertion:"retrieves B",assertionRevision:$assertion,
    runner:"listing-ci",provider:$p,target:"pilot",disclosure:{audience:[("github:"+$p)],fields:["outcome","consumer","owner","revisions","assertion","output.itemIDs"]}}' > history-registration
  ssh-keygen -q -Y sign -n rv-registration-v1 -f key < history-registration > history-signature
  jq -n --rawfile document history-registration --rawfile signature history-signature '{document:$document,signature:$signature}' > history-envelope
  ./rv registration publish --store history-state --signers signers < history-envelope > history-receipt
}
register storefront-original
cp history-receipt original-receipt
old=${RV_HISTORY_OLD_HEAD:-$(git hash-object --stdin <<< 'candidate A')}
new=$(jq -r .pullRequest.head storefront-original.request)
jq --arg old "$old" 'del(.registrationIdentity) | .pullRequest.head=$old |
   .scenario={configuration:{category:"selected"},startingConditions:{seed:"A=other,B=selected",reset:"fresh catalog process"}}' storefront-original.request > pins
mkfifo release-a release-export publications
cat > history-runner <<'RUNNER'
#!/usr/bin/env bash
set -euo pipefail
request=$(cat)
client=$(jq -r '.receipt.registration.consumer|split("/")|last' <<< "$request")
candidate=baseline
if [[ $(jq -r .candidateSHA256 <<< "$request") != $(sha256sum baseline|cut -d' ' -f1) ]]; then
  candidate=candidate
  read -r _ < release-a
elif [[ $client == catalog-export ]]; then
  read -r _ < release-export
fi
printf '%s %s\n' "$client" "$candidate" >> executions
exec ./runner -producer listing-ci -consumer "./$client" -baseline ./baseline -candidate "./$candidate" <<< "$request"
RUNNER
chmod +x history-runner
jq --arg cmd "$PWD/history-runner" 'map(.command=[$cmd])' routes > history-routes
args=(--store history-state --provider "$provider" --target pilot --routes history-routes --evidence history-evidence)
./rv assess "${args[@]}" --follow pins > publications &
watcher=$!
trap 'kill "$watcher" 2>/dev/null || true' EXIT
exec 8<publications
stage(){
  local label=$1 generation=$2 condition=$3
  IFS= read -r -t 45 -u 8 event || { echo "missing $label" >&2; exit 1; }
  jq -e --argjson gen "$generation" --arg text "$condition" '.generation==$gen and (.summary|contains($text))' <<< "$event" >/dev/null
  printf '%s\n' "$event" > "$label"
  if [[ -n ${RV_HISTORY_EVENTS:-} ]]; then printf '%s\n' "$event" >> "$RV_HISTORY_EVENTS"; fi
  if [[ -n ${RV_HISTORY_ACK:-} ]]; then read -r -t 90 _ < "$RV_HISTORY_ACK"; fi
}
stage a-start 1 '1 pending'
jq --arg new "$new" '.pullRequest.head=$new | .candidateSHA256=.baselineSHA256' pins > next-pins
mv next-pins pins
stage b-start 2 '1 pending'
stage b-pass 2 '1 passed'
echo finish > release-a
stage a-late 1 '1 newly broken'
register catalog-export
stage added-start 3 '1 passed · 1 pending'
jq -e --slurpfile b b-pass '.assessment!=$b[0].assessment and (.detail|contains("Evidence reused from population"))' added-start >/dev/null
echo finish > release-export
stage added-final 3 '2 passed'
# Exact retry: same receipt, admission and final report, including observation origin.
./rv registration publish --store history-state --signers signers < history-envelope | cmp history-receipt -
./rv assess "${args[@]}" < pins | cmp added-final -
test "$(wc -l < executions)" -eq 3
# Changing an assertion at the same head invalidates only its own evidence.
jq '{changes:[{registration:(.registration | .assertionRevision=("0"*64)),predecessor:.registrationRevision}]}' original-receipt > updated
ssh-keygen -q -Y sign -n rv-registration-v1 -f key < updated > signature
jq -n --rawfile document updated --rawfile signature signature '{document:$document,signature:$signature}' |
  ./rv registration publish --store history-state --signers signers >/dev/null
stage edit-start 4 '1 passed · 1 pending'
stage edit-final 4 '1 passed · 1 unverified'
# A changed scenario is a fresh assessment and cannot inherit an old pass.
jq '.scenario.configuration.category="different"' pins > next-pins
mv next-pins pins
stage changed-start 5 '2 pending'
echo finish > release-export
for n in 1 2; do IFS= read -r -t 45 -u 8 event; done
jq -e '.generation==5 and (.summary|contains("2 unverified"))' <<< "$event" >/dev/null
test "$(wc -l < executions)" -eq 6
rm pins
wait "$watcher"
trap - EXIT
# Exercise the same current-pointer rule used by the GitHub publisher. A late
# stage remains historical even when it targets the same Git head as its successor.
position="$(dirname "$0")/assessment-position.jq"
decision(){
 jq -er --arg head "$new" --argjson previous "$(cat "$1")" -f "$position" "$2"
}
[[ $(decision b-pass a-late) == historical ]]
[[ $(decision added-start b-pass) == historical ]]
[[ $(decision added-final added-start) == historical ]]
[[ $(decision added-final added-final) == unchanged ]]
[[ $(decision b-pass added-start) == current ]]
echo 'Verified late A, current B, registration-triggered reuse, exact retry and context invalidation.'
