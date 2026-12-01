#!/usr/bin/env bash
set -euo pipefail
umask 077
if [[ $# != 3 ]]; then
  echo 'usage: check-microcks-benchmark.sh BASELINE_ZIP CANDIDATE_ZIP NEW_OUT' >&2
  exit 2
fi
root=$(cd -- "$(dirname -- "$0")/.." && pwd)
provenance="$root/benchmark/microcks-2441/provenance.json"
sha() { sha256sum -- "$1" | cut -d' ' -f1; }
verify_archive() {
  local side=$1 archive=$2 expected
  expected=$(jq -er --arg side "$side" '.[$side].archiveSHA256' "$provenance")
  if [[ "sha256:$(sha "$archive")" != "$expected" ]]; then
    echo "$side archive SHA-256 mismatch" >&2
    return 1
  fi
}
baseline=$(realpath -- "$1")
candidate=$(realpath -- "$2")
verify_archive baseline "$baseline"
verify_archive candidate "$candidate"
echo "Running Microcks #2441 pilot qualification with a disposable registration signer." >&2

mkdir -- "$3"
out=$(realpath -- "$3")
work=$(mktemp -d)
tag=microcks/microcks-uber:nightly-native-amd64
alias_prefix="rv-microcks-benchmark:${work##*.}"
old_image=$(docker image inspect --format '{{.Id}}' "$tag" 2>/dev/null || true)
current_image=''
owned_tags=()
cleanup() {
  # If another process changed the upstream tag, leave its replacement alone.
  local tagged_image status=0
  tagged_image=$(docker image inspect --format '{{.Id}}' "$tag" 2>/dev/null || true)
  if [[ -n "$current_image" && "$tagged_image" == "$current_image" ]]; then
    if [[ -n "$old_image" ]]; then
      docker image tag "$old_image" "$tag" >/dev/null || status=1
    else
      docker image rm "$tag" >/dev/null || status=1
    fi
  fi
  if [[ ${#owned_tags[@]} -gt 0 ]]; then
    docker image rm "${owned_tags[@]}" >/dev/null || status=1
  fi
  rm -rf -- "$work"
  return "$status"
}
trap cleanup EXIT
if [[ -n "$old_image" ]]; then
  docker image tag "$old_image" "$alias_prefix-original"
  owned_tags+=("$alias_prefix-original")
fi
export LC_ALL=C TZ=UTC
rv="$work/rv"
runner="$work/microcks-benchmark-runner"
(cd "$root" && go build -trimpath -o "$rv" ./cmd/rv && go build -trimpath -o "$runner" ./cmd/microcks-benchmark-runner)
cp -- "$provenance" "$root/benchmark/microcks-2441/independence.md" "$out"
cp -- "$root/pilot/catalog.openapi.yaml" "$out/catalog.openapi.yaml"
cd "$out"

docker_archive_member=microcks_microcks-uber_nightly-native-amd64
load_build() {
  local side=$1 archive=$2 config manifest alias
  config=$(jq -er --arg side "$side" '.[$side].dockerImageID' provenance.json)
  manifest=$(jq -er --arg side "$side" '.[$side].ociManifest' provenance.json)
  unzip -p "$archive" "$docker_archive_member" | docker image load > "$side-docker-load.txt"
  docker image inspect "$tag" > "$side-image.json"
  current_image=$(jq -er '.[0].Id' "$side-image.json")
  jq -e --arg config "$config" --arg manifest "$manifest" '
    select(length==1) | .[0] | select(.Os=="linux" and .Architecture=="amd64") |
    .Id | select(.==$config or .==$manifest)
  ' "$side-image.json" >/dev/null
  # Both upstream archives contain the same tag. Keep each loaded image referenced.
  alias="$alias_prefix-$side"
  docker image tag "$current_image" "$alias"
  owned_tags+=("$alias")
}
load_build baseline "$baseline"
base_image=$current_image
load_build candidate "$candidate"
candidate_image=$current_image
runner_sha=$(sha "$runner")
cp -- "$runner" runner

go version -m runner > runner-build.txt
jq -n --arg kernel "$(uname -r)" --arg docker "$(docker version --format '{{.Server.Version}}')" \
  --arg go "$(go version)" --arg locale "$LC_ALL" --arg timezone "$TZ" '
  {platform:"linux/amd64",kernel:$kernel,docker:$docker,go:$go,locale:$locale,timezone:$timezone,
   providerTransport:"local Docker, Testcontainers host port relay",providerLifecycle:"fresh container per attempt"}
' > environment.json
jq -n --arg contract "$(sha catalog.openapi.yaml)" '
  {catalogVariant:"candidate",contractSHA256:$contract,malformedBody:"{}"}
' > seed.json

owner=stanimirivanov
consumer=stanimirivanov/release-verification
producer=microcks-conformance-ci
provider=$(jq -er '.provider' provenance.json)
target=microcks-native-pagination
check=openapi-pagination
identity="$owner/$consumer/$check"
registry=(--store registry --provider "$provider" --target "$target")

jq -n --arg owner "$owner" --arg consumer "$consumer" --arg revision "$runner_sha" \
  --arg id "$check" --arg runner "$producer" --arg provider "$provider" --arg target "$target" '
  {owner:$owner,consumer:$consumer,consumerRevision:$revision,id:$id,
   assertion:"Microcks OpenAPI conformance accepts both valid pagination examples and rejects both malformed examples for missing items",
   assertionRevision:$revision,runner:$runner,provider:$provider,target:$target,
   disclosure:{audience:["benchmark-reviewers"],fields:["outcome"]}}
' > registration.json
ssh-keygen -q -t ed25519 -N '' -f "$work/enrollment-key"
printf '%s/%s %s\n' "$owner" "$consumer" "$(cat "$work/enrollment-key.pub")" > signers
ssh-keygen -q -Y sign -n rv-registration-v1 -f "$work/enrollment-key" < registration.json > registration.sig
rm -f -- "$work/enrollment-key"
jq -n --rawfile document registration.json --rawfile signature registration.sig '{document:$document,signature:$signature}' |
  "$rv" registration publish --store registry --signers signers > registration-receipt.json

jq '{pullRequest:{number:.pullRequest,head:.head},base:.baseline.revision,
  baselineSHA256:(.baseline.ociManifest | sub("^sha256:";"")),
  candidateSHA256:(.candidate.ociManifest | sub("^sha256:";""))}' provenance.json > request.json
jq '.pullRequest' request.json | "$rv" registration discover "${registry[@]}" > snapshot.json
jq -e --arg identity "$identity" '
  (.obligations | length)==1 and
  (.obligations[0].registration | (.owner+"/"+.consumer+"/"+.id) == $identity)
' snapshot.json >/dev/null

scenario=$("$runner" -describe-scenario -contract catalog.openapi.yaml -seed seed.json)
jq --slurpfile snapshot snapshot.json --arg at "$(date -u '+%Y-%m-%dT%H:%M:%SZ')" \
  --arg identity "$identity" --arg seed "$(sha seed.json)" --arg environment "$(sha environment.json)" \
  --argjson scenario "$scenario" '
  . + {snapshot:$snapshot[0],lineage:{cohort:"pilot",enrolledAt:$at},eligible:[{
    registrationIdentity:$identity,required:true,criticality:"unknown",prerequisites:[],
    seed:("sha256:"+$seed),environment:("sha256:"+$environment),scenario:$scenario}]}
' request.json > frozen-enrollment.json

mkdir live
jq -n --arg owner "$owner" --arg consumer "$consumer" --arg producer "$producer" \
  --arg out "$out" --arg base "$base_image" --arg candidate "$candidate_image" '
  [{owner:$owner,consumer:$consumer,runner:$producer,
    command:["/bin/bash","-c","log=$1; shift; exec \"$@\" 2>> \"$log\"","microcks-route",($out+"/live/runner.log"),
      ($out+"/runner"),"-baseline",$base,"-candidate",$candidate,
      "-contract",($out+"/catalog.openapi.yaml"),"-seed",($out+"/seed.json"),"-provenance",($out+"/provenance.json")]}]
' > routes.json
jq --slurpfile enrollment frozen-enrollment.json '
  . + ($enrollment[0].eligible[0] | {registrationIdentity,scenario})
' request.json > live/request.json
for pair in 1 2; do
  "$rv" live "${registry[@]}" --routes routes.json --evidence live < live/request.json > "live/pair-$pair.json"
done
cp -- live/pair-2.json live/final.json

jq --slurpfile report live/final.json --arg finished "$(date -u '+%Y-%m-%dT%H:%M:%SZ')" '
  . + {observations:[{report:$report[0]}]} +
  (if ([$report[0].attempts[] | select(.outcome=="passed" or .outcome=="failed")] | length)==4
   then {completedAt:$finished} else {} end)
' frozen-enrollment.json > enrollment.json
"$rv" benchmark archive < enrollment.json > archive.json
jq '{episodes:[.]}' archive.json | "$rv" benchmark split > split.json
"$rv" benchmark archive < enrollment.json | cmp - archive.json
jq '{episodes:[.]}' archive.json | "$rv" benchmark split | cmp - split.json
jq -e '(.groups | length)==1 and .groups[0].split=="pilot"' split.json >/dev/null

jq '(.observations[0].report.attempts[] | select(.side=="candidate")).providerSHA256 = .baselineSHA256' enrollment.json |
  "$rv" benchmark archive > wrong-build-control.json
jq -e '(.controlComplete|not) and .checks[0].finding=="incomplete"' wrong-build-control.json >/dev/null
jq -e '(.lineage.cohort=="pilot" and .controlComplete and (.costsComplete|not) and (.completedAt != null) and
  (.checks | length)==1 and (.checks[0].report.attempts | length)==4 and
  (.checks[0].finding=="passed" or .checks[0].finding=="newly exposed failure"))' archive.json >/dev/null
jq '{controlComplete,costsComplete,completedAt,findings:[.checks[].finding]}' archive.json
