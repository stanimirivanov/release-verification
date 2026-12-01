#!/usr/bin/env bash
# Exercise consumer and provider CI entry points against an isolated registry.
set -euo pipefail
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
publisher_source="$PWD/scripts/read-microcks-registration.sh"
go build -o "$work/rv" ./cmd/rv
cd "$work"
rv=(./rv registration)
publish=("${rv[@]}" publish --store state --signers allowed_signers)
discover=("${rv[@]}" discover --store state --provider example/provider --target integration)
rev=$(git hash-object --stdin <<< 'synthetic test revision')
jq -n --arg rev "$rev" '{id:"listing", owner:"sample-team",consumer:"example/consumer",
  consumerRevision:$rev, provider:"example/provider", target:"integration",
  assertion:"lists all items", assertionRevision:$rev, runner:"offline",
  disclosure:{audience:["provider-team"],fields:["outcome"]}}' > approved.json
jq -n --arg head "$rev" '{number:12,head:$head,capability:"pagination"}' > pr.json

inspect() { "${discover[@]}" < pr.json; }
reject() {
  if "$@" > rejected-receipt; then
    echo "Unexpected successful publication" >&2
    exit 1
  fi
  test ! -s rejected-receipt
}
sign() {
  ssh-keygen -Y sign -q -f "$1" -n rv-registration-v1 < "$2" > signature
  jq -n --rawfile document "$2" --rawfile signature signature '{document:$document, signature:$signature}' > envelope
}

inspect > empty
jq -e '.impact == "unknown" and .obligations == []' empty >/dev/null
"${rv[@]}" preview < approved.json | jq -e '.preview.registration.id == "listing"' >/dev/null
inspect | cmp empty -
ssh-keygen -q -t ed25519 -N '' -f publisher
ssh-keygen -q -t ed25519 -N '' -f preview
printf 'sample-team/example/consumer %s\n' "$(cat publisher.pub)" > allowed_signers
sign preview approved.json
reject "${publish[@]}" < envelope
inspect | cmp empty -

sign publisher approved.json
"${publish[@]}" < envelope > receipt
approved=$(sha256sum approved.json | cut -d' ' -f1)
inspect > first
jq -e --slurpfile r receipt --slurpfile doc approved.json --arg sha "$approved" '
  .impact == "unverified" and (.snapshotRevision | length) == 64 and
  .obligations == [$r[0] + {status:"unverified"}] and
  $r[0] == {registrationRevision:$sha,registration:$doc[0]}' first >/dev/null

jq 'del(.assertionRevision)' approved.json > ambiguous.json
sign publisher ambiguous.json
reject "${publish[@]}" < envelope
inspect | cmp first -

# Even the real key cannot publish for a different principal; changing signed
# document bytes also prevents activation under the original principal.
jq '.consumer = "other/repo"' approved.json > other.json
sign publisher other.json
reject "${publish[@]}" < envelope
inspect | cmp first -
sign publisher approved.json
jq '.document += " "' envelope > changed-envelope
reject "${publish[@]}" < changed-envelope
inspect | cmp first -

jq --arg prev "$approved" '{changes:[{predecessor:$prev, registration:(.capability = "pricing")}]}' approved.json > narrow.json
sign publisher narrow.json
"${publish[@]}" < envelope > new-receipt
inspect | jq -e '.obligations == [] and .impact == "unknown"' >/dev/null
jq '.capability = "pricing"' pr.json | "${discover[@]}" > matching
jq -e --slurpfile r new-receipt --slurpfile old first '
  .obligations == [$r[0].changes[0] + {status:"unverified"}] and
  .snapshotRevision != $old[0].snapshotRevision' matching >/dev/null
for scope in "other/provider integration" "example/provider other-target"; do
  read -r provider target <<< "$scope"
  "${rv[@]}" discover --store state --provider "$provider" --target "$target" < pr.json |
    jq -e '.impact == "unknown" and .obligations == []' >/dev/null
done
# Exercise a PR-1 store through its first update and through delayed retries.
jq '{"sample-team/example/consumer/listing": .}' receipt > state/index.json
inspect | cmp first -
sign publisher approved.json
"${publish[@]}" < envelope | cmp receipt -

# Retire, redeliver an acknowledged create, then submit a previously unseen
# update based on the old head. Neither delivery can restore the obligation.
jq --arg prev "$approved" '{changes:[{predecessor:$prev,retire:true,registration:.}]}' approved.json > retire.json
sign publisher retire.json
"${publish[@]}" < envelope > retired
inspect | cmp empty -
sign publisher approved.json
"${publish[@]}" < envelope | cmp receipt -
inspect | cmp empty -
sign publisher narrow.json
reject "${publish[@]}" < envelope 2> conflict
grep -F "$(jq -r .publicationRevision retired)" conflict
inspect | cmp empty -

jq --slurpfile old retired '{changes:[{predecessor:$old[0].publicationRevision,registration:.}]}' approved.json > restore.json
sign publisher restore.json
"${publish[@]}" < envelope > restored
inspect > active
jq -e --slurpfile r restored '.obligations == [$r[0].changes[0] + {status:"unverified"}]' active >/dev/null
sign publisher retire.json
"${publish[@]}" < envelope | cmp retired -
inspect | cmp active -

# Replace one check with two in one publication. A conflict in the last member
# must preserve the first two members and must never be acknowledged.
jq --slurpfile old restored '{changes:[
  {predecessor:$old[0].publicationRevision,retire:true,registration:.},
  {registration:(.id="first-page")},
  {registration:(.id="continuation")}]}' approved.json > replacements.json
jq --arg prev "$approved" '.changes[2].predecessor = $prev' replacements.json > invalid.json
sign publisher invalid.json
reject "${publish[@]}" < envelope
inspect | cmp active -
sign publisher replacements.json
"${publish[@]}" < envelope > replaced
inspect > split
jq -e '[.obligations[].registration.id] == ["continuation","first-page"]' split >/dev/null
"${publish[@]}" < envelope | cmp replaced -
inspect | cmp split -

# Synthetic succession walkthrough: the ordinary incoming key alone cannot
# claim an active check. Its exact-revision grant stands in for the operator's
# review of organizational attestation and incoming acceptance.
ssh-keygen -q -t ed25519 -N '' -f incoming
printf 'incoming/example/consumer %s\n' "$(cat incoming.pub)" >> allowed_signers
jq --slurpfile prev replaced '{changes:[{originalOwner:.owner,predecessor:$prev[0].publicationRevision,
  registration:(.id="first-page"|.owner="incoming"|.runner="incoming-ci")}]}' approved.json > handoff.json
sign incoming handoff.json
reject "${publish[@]}" < envelope
inspect | cmp split -
grant=$(sha256sum handoff.json | cut -d' ' -f1)
printf 'handoff/%s %s\n' "$grant" "$(cat incoming.pub)" >> allowed_signers
"${publish[@]}" < envelope > transferred
inspect > after-transfer
jq -e --slurpfile before split --arg grant "$grant" '
  .obligations[0] == $before[0].obligations[0] and
  (.obligations[1] | .originalOwner == "sample-team" and .registration.owner == "incoming" and
    .registration.runner == "incoming-ci" and .registrationRevision == $grant and
    .registration.disclosure == $before[0].obligations[1].registration.disclosure)
' after-transfer >/dev/null
jq -e '.obligations[1].registration.owner == "sample-team"' split >/dev/null
# The outgoing publisher cannot reclaim the transferred identity by using its
# original principal and the current predecessor. Scope survives restoration.
jq --arg prev "$grant" '{changes:[{predecessor:$prev,registration:(.id="first-page")}]}' approved.json > reclaim.json
sign publisher reclaim.json
reject "${publish[@]}" < envelope
inspect | cmp after-transfer -

# Two independent CI jobs race on the same predecessor. Exactly one commits.
for runner in ci-a ci-b; do
  jq --arg runner "$runner" --slurpfile prev replaced '{changes:[
    {predecessor:$prev[0].publicationRevision,registration:(.id="continuation"|.runner=$runner)}]}' approved.json > "$runner.json"
  sign publisher "$runner.json"
  cp envelope "$runner.envelope"
done
"${publish[@]}" < ci-a.envelope > ci-a.receipt 2> ci-a.error & first_pid=$!
"${publish[@]}" < ci-b.envelope > ci-b.receipt 2> ci-b.error & second_pid=$!
if wait "$first_pid"; then winner=ci-a; loser=ci-b; else winner=ci-b; loser=ci-a; fi
if wait "$second_pid"; then test "$winner" = ci-b; else test "$winner" = ci-a; fi
winning_revision=$(jq -er .publicationRevision "$winner.receipt")
grep -F "$winning_revision" "$loser.error"
test ! -s "$loser.receipt"
inspect | jq -e --arg winner "$winner" --arg rev "$winning_revision"   '.obligations[0] | .registration.runner == $winner and .registrationRevision == $rev' >/dev/null
echo 'Registration lifecycle, atomic replacement and manual succession checks passed.'

# Verify the protected publisher reads the reviewed Git blob and its fixed scope.
mkdir -p publisher-checkout/benchmark
jq '.owner="stanimirivanov" | .consumer="stanimirivanov/release-verification" |
  .id="openapi-pagination" | .runner="microcks-conformance-ci" |
  .provider="microcks/microcks" | .target="microcks-native-pagination"' approved.json > publisher-approved.json
cp publisher-approved.json publisher-checkout/benchmark/microcks-registration.json
cd publisher-checkout
git init -q
git config user.name 'Registration verification'
git config user.email 'registration-verification@example.com'
git add benchmark/microcks-registration.json
git commit -qm 'Review the scoped registration'
approved_commit=$(git rev-parse HEAD)
approved_digest=$(sha256sum ../publisher-approved.json | cut -d ' ' -f 1)
git tag -a reviewed-registration -m 'Annotated tag for the approved commit' "$approved_commit"
reject bash "$publisher_source" "$(git rev-parse refs/tags/reviewed-registration)" "$approved_digest"
jq '.provider="other/provider"' ../publisher-approved.json > benchmark/microcks-registration.json
bash "$publisher_source" "$approved_commit" "$approved_digest" | cmp ../publisher-approved.json -
reject bash "$publisher_source" "$approved_commit" "$(printf '%064d' 0)"
git commit -qam 'Use a different provider'
other_commit=$(git rev-parse HEAD)
other_digest=$(sha256sum benchmark/microcks-registration.json | cut -d ' ' -f 1)
reject bash "$publisher_source" "$other_commit" "$other_digest"
cp ../publisher-approved.json benchmark/microcks-registration.json
printf '\n' >> benchmark/microcks-registration.json
git commit -qam 'Review a later scoped registration'
later_commit=$(git rev-parse HEAD)
later_digest=$(sha256sum benchmark/microcks-registration.json | cut -d ' ' -f 1)
LC_ALL=C sed "s/lists all items/lists all items$(printf '\377')/" ../publisher-approved.json > benchmark/microcks-registration.json
git commit -qam 'Use invalid UTF-8 in the assertion'
invalid_commit=$(git rev-parse HEAD)
invalid_digest=$(sha256sum benchmark/microcks-registration.json | cut -d ' ' -f 1)
reject bash "$publisher_source" "$invalid_commit" "$invalid_digest"
git checkout -q --detach "$approved_commit"
reject bash "$publisher_source" "$later_commit" "$later_digest"
echo 'Protected registration publisher scope and source checks passed.'
