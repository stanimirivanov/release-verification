#!/usr/bin/env bash
set -euo pipefail
umask 077
export LC_ALL=C TZ=UTC
root=$PWD
proof=$1
out="$proof/retained"
rv="$proof/rv"
runner="$proof/microcks-benchmark-runner"
sha() { sha256sum -- "$1" | cut -d ' ' -f1; }
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false -o "$rv" ./cmd/rv
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false -o "$runner" ./cmd/microcks-benchmark-runner
runner_sha=$(sha "$runner")
go version -m "$runner" > "$out/runner-build.txt"
cp pilot/catalog.openapi.yaml "$out/catalog.openapi.yaml"
cd "$out"
test "$(sha frozen-enrollment.json)" = "$APPROVED_SHA"
jq -e --arg rev "$runner_sha" '
  .eligible | length==1
' frozen-enrollment.json >/dev/null
jq -e --arg rev "$runner_sha" '
  .lineage.cohort=="natural" and
  (.snapshot.obligations|length)==1 and
  (.snapshot.obligations[0].registration | .consumerRevision==$rev and .assertionRevision==$rev)
' frozen-enrollment.json >/dev/null
base=$(jq -er .base frozen-enrollment.json)
head=$(jq -er .pullRequest.head frozen-enrollment.json)
expected_base=$(jq -er .baselineSHA256 frozen-enrollment.json)
expected_head=$(jq -er .candidateSHA256 frozen-enrollment.json)
check_position() {
  local where=$1
  curl -fsSL --retry 3 https://api.github.com/repos/microcks/microcks/pulls/2446 |
    jq '{number,state,draft,merged,base:.base.sha,head:.head.sha,source:.head.repo.full_name,url:.html_url}' > "$where"
  jq -e --arg base "$base" --arg head "$head" '.number==2446 and .state=="open" and
    (.draft|not) and (.merged|not) and .base==$base and .head==$head and .source=="microcks/microcks"' "$where" >/dev/null
}
check_position upstream-before-setup.json

principal=stanimirivanov/stanimirivanov/release-verification
publisher_key="$root/.github/microcks-2446-publisher.pub"
test "$(ssh-keygen -lf "$publisher_key" | cut -d ' ' -f2)" = 'SHA256:J56kATThGwnmgjjlujbFnEVt2WaeLDOH2s+Tf9RYSkQ'
printf '%s %s\n' "$principal" "$(cut -d ' ' -f 1,2 "$publisher_key")" > "$proof/allowed_signers"
unzip -p "$proof/publisher.zip" registration-envelope.json |
  "$rv" registration publish --store "$proof/registry" --signers "$proof/allowed_signers" > registration-receipt.json
jq -S '.snapshot.obligations[0] | del(.status)' frozen-enrollment.json | cmp - <(jq -S . registration-receipt.json)
registry=(--store "$proof/registry" --provider microcks/microcks --target microcks-native-pagination)
jq .pullRequest frozen-enrollment.json | "$rv" registration discover "${registry[@]}" > discovered-snapshot.json
jq -S .snapshot frozen-enrollment.json | cmp - <(jq -S . discovered-snapshot.json)
chmod a-w "$proof/registry/index.json"
unzip -p "$proof/publisher.zip" publisher.json > publisher-artifact-identity.json

load_image() {
  local side=$1 revision=$2 manifest=$3 tree=$4 config tag inspected
  unzip -p "$proof/$side.zip" receipt.json > "$side-build-receipt.json"
  jq -e --arg side "$side" --arg revision "$revision" --arg manifest "$manifest" --arg tree "$tree" '
    .side==$side and .revision==$revision and .ociManifest==$manifest and .sourceTree==$tree
  ' "$side-build-receipt.json" >/dev/null
  config=$(jq -er .dockerImageID "$side-build-receipt.json")
  [[ "$config" =~ ^sha256:[a-f0-9]{64}$ ]]
  unzip -p "$proof/$side.zip" image.tar > "$proof/$side-oci.tar"
  test "$(sha "$proof/$side-oci.tar")" = "$(jq -er .archiveSHA256 "$side-build-receipt.json")"
  test "$(tar -xOf "$proof/$side-oci.tar" index.json | jq -er '.manifests|select(length==1)|.[0].digest')" = "$manifest"
  tar -xOf "$proof/$side-oci.tar" "blobs/sha256/${manifest#sha256:}" > "$side-image-manifest.json"
  test "$(sha "$side-image-manifest.json")" = "${manifest#sha256:}"
  test "$(jq -er .config.digest "$side-image-manifest.json")" = "$config"
  tar -xOf "$proof/$side-oci.tar" "blobs/sha256/${config#sha256:}" > "$side-image-config.json"
  test "$(sha "$side-image-config.json")" = "${config#sha256:}"
  jq -e --arg rev "$revision" '.os=="linux" and .architecture=="amd64" and
    .config.Labels["org.opencontainers.image.revision"]==$rev' "$side-image-config.json" >/dev/null
  tag="rv-m4/microcks-$side:$revision"
  if ! docker image load -i "$proof/$side-oci.tar" > "$side-docker-load.txt" 2>&1 ||
     ! docker image inspect "$tag" > "$side-docker-image.json" 2>> "$side-docker-load.txt"; then
    if ! command -v skopeo >/dev/null; then
      sudo apt-get -qq update
      sudo apt-get -qq install --no-install-recommends skopeo
    fi
    skopeo copy "oci-archive:$proof/$side-oci.tar" "docker-daemon:$tag" >> "$side-docker-load.txt" 2>&1
    docker image inspect "$tag" > "$side-docker-image.json"
  fi
  jq -er --arg config "$config" --arg manifest "$manifest" --arg rev "$revision" '
    .[0] | select(.Os=="linux" and .Architecture=="amd64" and
      .Config.Labels["org.opencontainers.image.revision"]==$rev) |
    .Id | select(.==$config or .==$manifest)
  ' "$side-docker-image.json" > "$side-image-id.txt"
}
load_image baseline "$base" "sha256:$expected_base" 076960599abbcb5e761151bb872ddb9c545e552e
load_image candidate "$head" "sha256:$expected_head" 90c507262090f78506e8d2cafa2fe85e2b1b1e41
jq -n --slurpfile baseline baseline-build-receipt.json --slurpfile candidate candidate-build-receipt.json \
  '{baseline:$baseline[0], candidate:$candidate[0]}' > builds.json

jq -n --arg contract "$(sha catalog.openapi.yaml)" \
  '{catalogVariant:"candidate",contractSHA256:$contract,malformedBody:"{}"}' > seed.json
cat > environment.json <<'ENVIRONMENT'
{
  "workerClass": "github-hosted/ubuntu-24.04",
  "platform": "linux/amd64",
  "providerTransport": "local Docker with Testcontainers host port relay",
  "providerLifecycle": "fresh container per attempt",
  "runtimeBaseImage": "docker.io/library/eclipse-temurin@sha256:4ba7de2d5d53f8e2faad1f04e08b96719bd085c4b65fad0182b9f1a2cf94d259"
}
ENVIRONMENT
test "sha256:$(sha seed.json)" = "$(jq -er .eligible[0].seed frozen-enrollment.json)"
test "sha256:$(sha environment.json)" = "$(jq -er .eligible[0].environment frozen-enrollment.json)"
"$runner" -describe-scenario -contract catalog.openapi.yaml -seed seed.json > scenario.json
jq -S .eligible[0].scenario frozen-enrollment.json | cmp - <(jq -S . scenario.json)
uname -m | grep -Fx x86_64
mkdir live
jq -n --arg out "$out" --arg runner "$runner" \
  --arg base "$(cat baseline-image-id.txt)" --arg candidate "$(cat candidate-image-id.txt)" '
  [{owner:"stanimirivanov",consumer:"stanimirivanov/release-verification",runner:"microcks-conformance-ci",
    command:["/bin/bash","-c","log=$1; shift; exec \"$@\" 2>> \"$log\"","microcks-route",
      ($out+"/live/runner.log"),$runner,"-baseline",$base,"-candidate",$candidate,
      "-contract",($out+"/catalog.openapi.yaml"),"-seed",($out+"/seed.json"),"-provenance",($out+"/builds.json")]}]
' > "$proof/routes.json"
jq '{pullRequest,base,baselineSHA256,candidateSHA256} + (.eligible[0] | {registrationIdentity,scenario})' \
  frozen-enrollment.json > live/request.json
check_position upstream-at-launch.json
for pair in 1 2; do
  "$rv" live "${registry[@]}" --routes "$proof/routes.json" --evidence live < live/request.json > "live/pair-$pair.json"
  jq -e --slurpfile frozen frozen-enrollment.json '.request.snapshotRevision==$frozen[0].snapshot.snapshotRevision' \
    "live/pair-$pair.json" >/dev/null
done
jq --slurpfile report live/pair-2.json --arg finished "$(date -u +%FT%TZ)" '
  . + {observations:[{report:$report[0]}]} +
  (if ([$report[0].attempts[] | select(.outcome=="passed" or .outcome=="failed")]|length)==4
   then {completedAt:$finished} else {} end)
' frozen-enrollment.json > enrollment.json
"$rv" benchmark archive < enrollment.json > archive.json
"$rv" benchmark archive < enrollment.json | cmp - archive.json
jq '{episodes:[.]}' archive.json | "$rv" benchmark split > split.json
jq -e '.lineage.cohort=="natural"' archive.json >/dev/null
jq '{controlComplete,costsComplete,completedAt,findings:[.checks[].finding]}' archive.json
