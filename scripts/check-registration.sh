#!/usr/bin/env bash
# Exercise consumer and provider CI entry points against an isolated registry.
set -euo pipefail
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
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

jq '.capability = "pricing"' approved.json > narrow.json
sign publisher narrow.json
"${publish[@]}" < envelope > new-receipt
inspect | jq -e '.obligations == [] and .impact == "unknown"' >/dev/null
jq '.capability = "pricing"' pr.json | "${discover[@]}" > matching
jq -e --slurpfile r new-receipt --slurpfile old first '
  .obligations == [$r[0] + {status:"unverified"}] and
  .snapshotRevision != $old[0].snapshotRevision' matching >/dev/null
for scope in "other/provider integration" "example/provider other-target"; do
  read -r provider target <<< "$scope"
  "${rv[@]}" discover --store state --provider "$provider" --target "$target" < pr.json |
    jq -e '.impact == "unknown" and .obligations == []' >/dev/null
done
echo 'Registration publication and provider PR discovery checks passed.'
