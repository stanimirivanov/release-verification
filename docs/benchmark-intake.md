# Collect consecutive natural benchmark evidence

Run intake for Perfeng Control Plane → Argus and Microcks → Release Verification in the restricted evidence store. The provider and consumer owners retain their own CI, build, registration, and billing records. Release Verification reconciles the paired controls and freezes the comparison. The existing CI selection and required checks remain authoritative.

Use the [offline two-pair rehearsal](synthetic-intake-rehearsal.md) to verify the producer handoff with synthetic evidence.

## Close and review the revision ledgers

For each pair, start from an owner-approved cursor in the provider's original PR and build event history. Retain the source export and define the last included event before inspecting controls. Keep every distinct revision in chronological order through that boundary, including events excluded by the applicable CI policy. Continue from the saved cursor for the next collection window. For a cumulative census, retain the earlier rows and extend the same ledger. Record empty windows so an operator can distinguish an observed stream from an absent stream.

Record one ledger row per observed base/head and trusted build pair. Keep the same enrollment when a workflow retries the same builds. A new head, base, or artifact pair has its own row. Preserve reported backports, reverts, and seeded copies. Retain repeated runner attempts in the final M2 report. A rerun of an intake batch uses the same enclosed ledgers and retained reports.

Use the CI policy in effect when the event occurred to determine eligibility. Record the event and decision at the original time. Enroll prospective revisions as their approved builds and frozen registration population become available. Import historical revisions only from the original trusted event, build, and timely enrollment records. If an applicable revision lacks its original enrollment, preserve it as eligible with the specific evidence gap. Keep prior qualification and seeded fault runs as pilot and seeded evidence when they have an archive. An existing pilot replay provides evidence for that cohort.

Keep the raw source export, policy approval, original provider event, build receipts, signed registration and publication receipts, discovery snapshot, eligibility review, original frozen enrollment, reports, and CI cost receipt in the pair's authorized location. Have the ledger custodian retain the closed ledger and record its SHA-256 at an independently retained, owner-approved location before the intake operator opens the outcomes. For historical evidence, use the original retained source and eligibility decisions and document the closure's custody. Retain a path or immutable artifact coordinate for each SHA-256 reference in a restricted evidence index. Before intake, retrieve the closed ledger and its digest from the custodian and verify the referenced bytes. The command checks those bytes, the claimed window, and the decision on each revision against the supplied digest. Custodians and reviewers establish the authority, timing and completeness of the closure against the provider event history.

Write each closed ledger as a JSON object with `provider`, `consumer`, `ciPolicy`, `firstSequence`, `throughSequence`, and `revisions` in ascending sequence order. Each revision has `sequence`, `pullRequest`, `base`, `observedAt`, `event`, `mode`, `eligibility`, the original `buildReceipt` when available, and any known `linkedPullRequests`. Include `reason` for policy exclusions. Use an empty `revisions` array for an empty observed window. Put the original archived lineage links in the closed ledger and retain the same links in the manifest enrollment. Add later approvals, missing enrollment explanations, workflow records, reports and paid exports in the manifest only.

| Pair | Owner entry point |
| --- | --- |
| `stanimirivanov/perfeng-control-plane` → `stanimirivanov/argus` | Use the Perfeng CI event and exact catalog baseline and candidate build receipts with the original Argus-owner approved and signed catalog registration and authorized runner route. Record a gap when the signed registration or an authorized publisher or route is unavailable. The existing [Perfeng catalog qualification](benchmark-archive.md#perfeng--argus-qualification) documents the assertion, runner setup, and equivalent starting conditions, including optional and unavailable checks. Keep its known qualification in the pilot cohort. |
| `microcks/microcks` → `stanimirivanov/release-verification` | Follow the [Microcks owner publication and live capture workflow](benchmark-archive.md#enroll-a-reviewed-microcks-episode). Retain the exact source event and upstream workflow and image receipts, approved executable, protected registration, and scenario from those builds. |

Use the pair's approved target, registry store, and consumer-owned runner routes. Freeze the complete trusted discovery snapshot and owners' required, criticality, prerequisite, seed, environment, and scenario fields before control execution. Confirm the trusted discovery response and approved frozen snapshot match. For each eligible check, including optional checks, run the usual `rv live` paired route. The baseline and candidate use fresh, equivalent state. Keep the same private evidence directory across retries so the final report reconciles every attempt. Record trusted control completion when it is available. If a final report is missing, leave the check in the frozen eligibility population.

For each episode, normalize the original workflow's attributable paid records with the [paid cost import guide](benchmark-archive.md#import-paid-costs-from-the-paired-control-workflow). Match the export to the episode ID from an archive of the original enrollment and reports. Retain the exact workflow revision and worker class from the reviewed CI configuration. Verify that the export's `source` is the SHA-256 of the original owner receipt. Keep missing or unknown costs as gaps. An unattributable charge or elapsed duration supplies no exact paid amount. The full control requires paid costs for all attempts, each distinct setup, and the full-control selector. Ranking selector gaps stay visible for calibration and replay.

### Build the intake manifest

The intake manifest is one JSON object with `evidenceKind`, `streams`, and optional `independentPairs`. Use `owner` only for retained owner evidence and `synthetic` for regression fixtures. Both are labeled in the result. An operator must verify the restricted owner artifacts before using a batch as live evidence.

| Field | Retained input |
| --- | --- |
| Stream `provider`, `consumer` | Exact repository names from the table above. At most one stream per pair. |
| Stream `source`, `ciPolicy` | `sha256:<lowercase hex>` references to the independently retained closed ledger and the policy review or historical mapping of applicable policy revisions. |
| Stream `sourceLedger` | Base64 of the original closed ledger file, including its original whitespace. Keep the custodian's separately recorded `source`. |
| Stream `workflow`, `workerClass` | Reviewed expected workflow at its exact revision and paid worker class. If these changed, add the approved `workflow` or `workerClass` on the individual revision. The export must match the applicable expected values. |
| Stream `firstSequence`, `throughSequence`, `revisions` | Inclusive original ledger ordinals and one row at each ordinal. For an empty observed window, set `throughSequence` to `firstSequence - 1` and supply an empty array. |
| Revision `sequence`, `pullRequest`, `base`, `observedAt`, `event` | Original ledger ordinal, standard M2 PR and base coordinates, original RFC 3339 observation time, and SHA-256 reference to the provider event. |
| Revision `mode`, `eligibility`, `reason` | `prospective` or `historical`, and `eligible` or `excluded` under the reviewed CI policy. Include the specific reason when excluded or when the exact original enrollment is unavailable. |
| Revision `buildReceipt`, `enrollmentReview`, `enrollment` | SHA-256 references to the trusted build receipt and owner eligibility approval, plus the original `rv benchmark archive` input including available live reports. Cost import uses the original input before paid costs were joined. Use the existing lineage cohort and linked PRs in archived enrollments. |
| Revision `linkedPullRequests` | For a revision without a frozen enrollment, record known linked PRs as `{ "provider": "owner/repo", "number": 123 }`. A missing eligible enrollment keeps the group from qualifying. Links from a policy-excluded revision still connect its lineage without adding a missing eligible enrollment. |
| Revision `paidExport` | The normalized owner cost export accepted by `rv benchmark import-costs`, if available. |
| Top-level `independentPairs` | Each entry has `pair` in the form `provider/repo → consumer/repo` and a SHA-256 `source` for the retained review of independent ownership. The private census counts a reviewed pair when it participates in a qualified holdout group. |

For `jq` assembly, use `--rawfile ledger closed-ledger.json` and set `sourceLedger: ($ledger | @base64)` on the stream.

Run from the restricted directory with the binary built from the reviewed Release Verification revision. Set `RV` to its absolute path. Keep file permissions restricted. Configure CI and shell logging to suppress live report contents, per-check findings, and actual meter values. Refer reviewers to the restricted store.

```sh
set -eu
umask 077
"$RV" benchmark intake < intake-input.json > intake-result.json
"$RV" benchmark intake < intake-input.json > intake-rerun.json
cmp intake-result.json intake-rerun.json
sha256sum intake-input.json intake-result.json > intake.sha256

jq '.split' intake-result.json > split.json
jq '.census' intake-result.json > private-census.json
jq '.scorecardCoverage' intake-result.json > private-scorecard-coverage.json
jq '{episodes: [.episodes[].archive | select(. != null)],
     unarchived: (.split.unarchived // []), sealHoldout: true}' intake-result.json |
  "$RV" benchmark split > regenerated-split.json
jq -e --slurpfile regenerated regenerated-split.json '. == $regenerated[0]' split.json >/dev/null
jq '{episodes: [.episodes[].archive | select(. != null)],
     split, independentPairs}' intake-result.json |
  "$RV" benchmark census > regenerated-census.json
jq -e --slurpfile regenerated regenerated-census.json '. == $regenerated[0]' private-census.json >/dev/null
```

Keep the original manifest and full private result together with the artifact index. Each inventory row retains its event, build and owner review references, enrollment and archive identities when available, archive, normalized cost export, observed paid costs, exclusions, and cost gaps. Inspect `missingStreams` and `split.unarchived` to assess collection coverage. The full-control census reports progress toward 50 complete natural holdout PR groups, 20 with confirmed breaks, and two independently reviewed pairs. `pairGap` reflects which pairs are observed. `reviewedPairGap` reflects which held-out pairs have retained owner reviews.

`scorecardCoverage` counts holdout groups, confirmed-break groups, and independently reviewed pairs only when every episode in the group has all paid ranking telemetry. It reports `calibrationCostGaps`, `holdoutCostGaps`, `lateCalibration`, `scheduledWorkerClasses` and `blockers`. Scheduled episodes need a common worker class, and the retained policy evidence still needs review. Keep both summaries and episode findings in the restricted location through freeze. The held-out scorecard applies the existing advancement rule after replay.

### Extract the freeze projection

Run the native extractor in the restricted directory with a retained synthetic `intake-result.json`. Use the Go version in `go.mod` to build `rv`.

```sh
umask 077
"$RV" benchmark extract-freeze-projection < intake-result.json > freeze-evidence.json
```

The command verifies that the embedded projection matches the original sealed split and its archive and enrollment pins. It emits the original `freezeEvidence` object so the archive digests and raw runner output number tokens are preserved. Held-out archives, findings, completion times, and paid runtimes stay outside the projection. Pass the successful output directly to [batch decision policy preparation](benchmark-comparison.md#prepare-synthetic-decision-policies-in-a-batch) and [offline freeze](#freeze-a-synthetic-intake-projection-offline).

To repeat the synthetic verification, [build both reviewed Argus binaries and set their paths](benchmark-comparison.md#prepare-a-synthetic-argus-decision-policy). The fixture passes the extractor output directly to the batch and freeze commands and checks rejection of invalid projections without emitting evidence.

```sh
(
  set -eu
  test -x "${RV_ARGUS_PREDICTIVE_DECISIONS:?Set the pinned predictive-decisions path}"
  test -x "${RV_ARGUS_ORDERED_SCHEDULE:?Set the pinned predictive-ordered-schedule path}"
  RV_ARGUS_PREDICTIVE_DECISIONS="$RV_ARGUS_PREDICTIVE_DECISIONS" \
    RV_ARGUS_ORDERED_SCHEDULE="$RV_ARGUS_ORDERED_SCHEDULE" \
    go test -count=1 ./internal/benchmark \
    -run '^TestBenchmark(ExtractsSyntheticFreezeProjection|ConsumesExtractedFreezeProjection|RejectsInvalidFreezeProjection)$'
)
```

#### Extract the projection from a retained owner intake

Run this in the restricted directory with the native owner `intake-result.json`. Use the Go version in `go.mod`. The extractor copies the projection as raw JSON to preserve the runner output number tokens used to compute archive digests.

```sh
(
  set -eu
  umask 077
  extractor=$(mktemp -d)
  trap 'rm -f "$extractor/project.go" && rmdir "$extractor"' EXIT
  cat > "$extractor/project.go" <<'GO'
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
)

func main() {
	var result struct {
		FreezeEvidence json.RawMessage `json:"freezeEvidence"`
	}
	if err := json.NewDecoder(os.Stdin).Decode(&result); err != nil {
		log.Fatal("cannot read the native intake result")
	}
	if len(result.FreezeEvidence) == 0 || result.FreezeEvidence[0] != '{' {
		log.Fatal("native intake result lacks freeze evidence")
	}
	if _, err := fmt.Println(string(result.FreezeEvidence)); err != nil {
		log.Fatal("cannot write the freeze projection")
	}
}
GO
  go run "$extractor/project.go" < intake-result.json > freeze-evidence.json
)
```

## Freeze a synthetic intake projection offline

Run the synthetic handoff on Linux with the `rv` binary built using the Go version in `go.mod`. Retain three input files.

| File | Contents |
| --- | --- |
| `freeze-evidence.json` | Only the `freezeEvidence` object from native synthetic intake, with `evidenceKind` set to `synthetic` and `split.holdoutSealed` set to `true`. Follow [Extract the freeze projection](#extract-the-freeze-projection) to retain the archive identities. |
| `reviewed-policy-fields.json` | An array of the [reviewed policy objects](benchmark-comparison.md#freeze-calibration-and-schedules), one per projected calibration and holdout episode. Supply the `episode` and reviewed fields. Omit `enrollment` because the handoff supplies the pinned enrollment from the projection. |
| `scheduler.json` | The [pinned scheduler declaration](benchmark-comparison.md#freeze-calibration-and-schedules), including the exact local executable SHA-256, absolute path, reviewed Argus revision, interface versions and timeout. |

For the synthetic verification, use the local `./cmd/predictive-ordered-schedule` binary built with Go 1.26.11 from [reviewed Argus revision `34c87e39e546a3d5a6718b17862bae36c4f33878`](https://github.com/stanimirivanov/argus/commit/34c87e39e546a3d5a6718b17862bae36c4f33878). Set `RV` and `RV_ARGUS_ORDERED_SCHEDULE` to the absolute paths of the two executables. Verify the review reference and executable digest against the local build before scheduling.

```sh
set -eu
umask 077
jq -n --arg executable "$RV_ARGUS_ORDERED_SCHEDULE" \
  --arg sha256 "$(sha256sum "$RV_ARGUS_ORDERED_SCHEDULE" | cut -d ' ' -f1)" \
  '{executable: $executable, sha256: $sha256, timeoutMilliseconds: 2000,
    producerRevision: "34c87e39e546a3d5a6718b17862bae36c4f33878",
    requestVersion: "argus.dev/predictive-ordered-schedule-request/v1",
    responseVersion: "argus.dev/predictive-ordered-schedule/v1"}' > scheduler.json

"$RV" benchmark freeze-intake --projection freeze-evidence.json \
  --policies reviewed-policy-fields.json --scheduler scheduler.json --out freeze-run
"$RV" benchmark freeze-intake --projection freeze-evidence.json \
  --policies reviewed-policy-fields.json --scheduler scheduler.json --out freeze-rerun
cmp freeze-run/freeze.json freeze-rerun/freeze.json
cmp freeze-run/freeze.sha256 freeze-rerun/freeze.sha256
test "$(head -c -1 freeze-run/freeze.json | sha256sum | cut -d ' ' -f1)" = \
  "$(cat freeze-run/freeze.sha256)"
```

Choose a new output directory under an existing directory. A successful handoff publishes `freeze.json` in the native freeze format and `freeze.sha256` with its lowercase SHA-256 over the compact JSON without the final newline. The handoff supplies only the projected training and calibration archives, calibration costs and scheduled enrollments to native freeze. Native freeze checks feature cutoffs and computes the comparisons and schedules.

From the Release Verification root, run the complete fixture with the reviewed scheduler. It calls native intake for three training groups, one calibration group and two holdout groups, compares the handoff with native freeze, and verifies the repeated artifacts. The rejection cases exercise the private input, incorrect policy joins, injected holdout evidence and unavailable output paths.

```sh
RV_ARGUS_ORDERED_SCHEDULE="$RV_ARGUS_ORDERED_SCHEDULE" go test -count=1 ./internal/benchmark \
  -run '^(TestBenchmarkFreezesSyntheticIntakeWithPinnedLocalScheduler|TestBenchmarkRejectsUnsealedIntakeEvidenceAndPolicyJoins|TestBenchmarkRejectsUnavailableFreezeDestinationBeforeScheduling)$'
```

## Freeze with the approved policy evidence

Share only `freeze-evidence.json` with the authorized calibration and freeze job. It contains the same pinned split, training and calibration control archives, calibration costs, and calibration/holdout enrollment references. The holdout entries in the split keep archive and enrollment digests and pre-cutoff histories. Holdout completion times, reports, and paid runtimes stay outside this projection.

Prepare `reviewed-policy-fields.json` as an array of the reviewed policy objects described in the [comparison guide](benchmark-comparison.md#freeze-calibration-and-schedules), with their `episode` and policy fields. The projection supplies the pinned enrollment. Keep the original policy review and verify the feature cutoff before scheduling. Prepare `scheduler.json` with the pinned Argus scheduler declaration from the same guide.

```sh
jq -e --slurpfile policy reviewed-policy-fields.json --slurpfile scheduler scheduler.json '
  . as $e |
  {split, archives, calibrationCosts, scheduler: $scheduler[0],
   policies: [$e.policyEnrollments[] as $pin |
     [$policy[0][] | select(.episode == $pin.episode)] |
     if length != 1 then error("expected one reviewed policy per pinned episode")
     else .[0] + {enrollment: $pin.enrollment} end]} |
  if (.policies | length) != ($policy[0] | length)
  then error("reviewed policies must match the projected episodes") else . end
' freeze-evidence.json > freeze-input.json
"$RV" benchmark freeze < freeze-input.json > freeze.json
jq -cj '.' freeze.json | sha256sum > freeze.sha256
```

The freeze command rejects holdout archives and holdout paid exports. The common calibration must complete strictly before the earliest scheduled holdout enrollment. Resolve missing calibration telemetry from attributable owner records before freezing. When a control or review reference changes, retain the updated intake result and rerun the dependent steps against the new pinned inputs. Have the ledger custodian review and retain a corrected closure separately if source rows or lineage links need correction.

After recording the freeze digest, authorize replay reviewers to open the matching holdout archives and paid exports in the restricted result. Use the split's holdout episode IDs to locate each inventory row. Use the exact split and the `census.independentPairs` references for the [held-out scorecard](benchmark-comparison.md#regenerate-the-held-out-scorecard). A natural batch with records for both pairs verifies intake. Scheduling remains governed by the existing selection policy pending qualified held-out evidence and its review.

## Extract synthetic holdout evidence after freeze

Use `rv benchmark extract-holdout` on Linux with the retained freeze, its separately retained digest, the original sealed split used for freeze, and the private synthetic intake result. The command verifies the freeze and sealed split before opening the private result. The intake must match the pinned split.

```sh
"$RV" benchmark extract-holdout \
  --freeze freeze-run/freeze.json --freeze-sha256 retained/freeze.sha256 \
  --split split.json --intake intake-result.json --out holdout-evidence
```

The command writes the original `split.json`, `holdout-archives.json`, `holdout-costs.json`, and `independent-pairs.json` into a new directory. The arrays come from pinned holdout inventory rows and the intake census's retained pair reviews. The command publishes the directory atomically after validation. If a cost report is absent, its episode contributes the native incomplete-evidence gap at scoring.

```sh
"$RV" benchmark scorecard-offline \
  --freeze freeze-run/freeze.json --freeze-sha256 retained/freeze.sha256 \
  --split holdout-evidence/split.json --archives holdout-evidence/holdout-archives.json \
  --costs holdout-evidence/holdout-costs.json --independent-pairs holdout-evidence/independent-pairs.json \
  > scorecard.json
```

Run the synthetic verification from the repository root with the [reviewed Argus scheduler](#freeze-a-synthetic-intake-projection-offline). The two-pair fixture compares the extracted scorecard with manual assembly and verifies missing-cost reporting. The negative cases check that freeze and split pin failures take precedence over a missing private input and that conflicting holdout identities prevent publication.

```sh
RV_ARGUS_ORDERED_SCHEDULE="$RV_ARGUS_ORDERED_SCHEDULE" \
  go test -count=1 ./internal/benchmark \
  -run '^TestBenchmark(ExtractsSyntheticHoldoutEvidence|RetainsMissingExtractedHoldoutCosts|ChecksHoldoutPinsBeforeReadingPrivateIntake|RejectsConflictingSyntheticHoldoutEvidence)$'
```
