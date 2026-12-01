# Collect consecutive natural benchmark evidence

Run intake for Perfeng Control Plane → Argus and Microcks → Release Verification in the restricted evidence store. The provider and consumer owners retain their own CI, build, registration, and billing records. Release Verification reconciles the paired controls and freezes the comparison. The existing CI selection and required checks remain authoritative.

## Close and review the revision ledgers

For each pair, start from an owner-approved cursor in the provider's original PR and build event history. Retain the source export and define the last included event before inspecting controls. Keep every distinct revision in chronological order through that boundary, including events excluded by the applicable CI policy. Continue from the saved cursor for the next collection window. For a cumulative census, retain the earlier rows and extend the same ledger. Record empty windows so an operator can distinguish an observed stream from an absent stream.

Record one ledger row per observed base/head and trusted build pair. Keep the same enrollment when a workflow retries the same builds. A new head, base, or artifact pair has its own row. Preserve reported backports, reverts, and seeded copies. Retain repeated runner attempts in the final M2 report. A rerun of an intake batch uses the same enclosed ledgers and retained reports.

Use the CI policy in effect when the event occurred to determine eligibility. Record the event and decision at the original time. Enroll prospective revisions as their approved builds and frozen registration population become available. Import historical revisions only from the original trusted event, build, and timely enrollment records. If an applicable revision lacks its original enrollment, preserve it as eligible with the specific evidence gap. Keep prior qualification and seeded fault runs as pilot and seeded evidence when they have an archive. An existing pilot replay provides evidence for that cohort.

Keep the raw source export, policy approval, original provider event, build receipts, signed registration and publication receipts, discovery snapshot, eligibility review, original frozen enrollment, reports, and CI cost receipt in the pair's authorized location. Retain a path or immutable artifact coordinate for each SHA-256 reference in a restricted evidence index. Verify referenced bytes on retrieval. This is the operator's provenance check. The intake command checks the digest format and reconciles the submitted records.

| Pair | Owner entry point |
| --- | --- |
| `stanimirivanov/perfeng-control-plane` → `stanimirivanov/argus` | Use the Perfeng CI event and exact catalog baseline and candidate build receipts with the protected Argus catalog registration and runner. The existing [Perfeng catalog qualification](benchmark-archive.md#perfeng--argus-qualification) documents the assertion, runner setup, and equivalent starting conditions, including optional and unavailable checks. Keep its known qualification in the pilot cohort. |
| `microcks/microcks` → `stanimirivanov/release-verification` | Follow the [Microcks owner publication and live capture workflow](benchmark-archive.md#enroll-a-reviewed-microcks-episode). Retain the exact source event and upstream workflow and image receipts, approved executable, protected registration, and scenario from those builds. |

Use the pair's approved target, registry store, and consumer-owned runner routes. Freeze the complete trusted discovery snapshot and owners' required, criticality, prerequisite, seed, environment, and scenario fields before control execution. Confirm the trusted discovery response and approved frozen snapshot match. For each eligible check, including optional checks, run the usual `rv live` paired route. The baseline and candidate use fresh, equivalent state. Keep the same private evidence directory across retries so the final report reconciles every attempt. Record trusted control completion when it is available. If a final report is missing, leave the check in the frozen eligibility population.

For each episode, normalize the original workflow's attributable paid records with the [paid cost import guide](benchmark-archive.md#import-paid-costs-from-the-paired-control-workflow). Match the export to the episode ID from an archive of the original enrollment and reports. Retain the exact workflow revision and worker class from the reviewed CI configuration. Verify that the export's `source` is the SHA-256 of the original owner receipt. Keep missing or unknown costs as gaps. An unattributable charge or elapsed duration supplies no exact paid amount. The full control requires paid costs for all attempts, each distinct setup, and the full-control selector. Ranking selector gaps stay visible for calibration and replay.

### Build the intake manifest

The intake manifest is one JSON object with `evidenceKind`, `streams`, and optional `independentPairs`. Use `owner` only for retained owner evidence and `synthetic` for regression fixtures. Both are labeled in the result. An operator must verify the restricted owner artifacts before using a batch as live evidence.

| Field | Retained input |
| --- | --- |
| Stream `provider`, `consumer` | Exact repository names from the table above. At most one stream per pair. |
| Stream `source`, `ciPolicy` | `sha256:<lowercase hex>` references to the original closed ledger and the policy review or historical mapping of applicable policy revisions. |
| Stream `workflow`, `workerClass` | Reviewed expected workflow at its exact revision and paid worker class. If these changed, add the approved `workflow` or `workerClass` on the individual revision. The export must match the applicable expected values. |
| Stream `firstSequence`, `throughSequence`, `revisions` | Inclusive original ledger ordinals and one row at each ordinal. For an empty observed window, set `throughSequence` to `firstSequence - 1` and supply an empty array. |
| Revision `sequence`, `pullRequest`, `base`, `observedAt`, `event` | Original ledger ordinal, standard M2 PR and base coordinates, original RFC 3339 observation time, and SHA-256 reference to the provider event. |
| Revision `mode`, `eligibility`, `reason` | `prospective` or `historical`, and `eligible` or `excluded` under the reviewed CI policy. Include the specific reason when excluded or when the exact original enrollment is unavailable. |
| Revision `buildReceipt`, `enrollmentReview`, `enrollment` | SHA-256 references to the trusted build receipt and owner eligibility approval, plus the original `rv benchmark archive` input including available live reports. Cost import uses the original input before paid costs were joined. Use the existing lineage cohort and linked PRs in archived enrollments. |
| Revision `linkedPullRequests` | For an eligible revision whose frozen enrollment is unavailable, record known linked PRs as `{ "provider": "owner/repo", "number": 123 }`. The revision stays in its lineage and prevents that group from qualifying. |
| Revision `paidExport` | The normalized owner cost export accepted by `rv benchmark import-costs`, if available. |
| Top-level `independentPairs` | Each entry has `pair` in the form `provider/repo → consumer/repo` and a SHA-256 `source` for the retained review of independent ownership. The private census counts a reviewed pair when it participates in a qualified holdout group. |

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
jq '.freezeEvidence' intake-result.json > freeze-evidence.json
jq '{episodes: [.episodes[].archive | select(. != null)],
     unarchived: (.split.unarchived // []), sealHoldout: true}' intake-result.json |
  "$RV" benchmark split > regenerated-split.json
jq -e --slurpfile regenerated regenerated-split.json '. == $regenerated[0]' split.json >/dev/null
jq '{episodes: [.episodes[].archive | select(. != null)],
     split, independentPairs}' intake-result.json |
  "$RV" benchmark census > regenerated-census.json
jq -e --slurpfile regenerated regenerated-census.json '. == $regenerated[0]' private-census.json >/dev/null
```

Keep the original manifest and full private result together with the artifact index. Each inventory row retains its event, build and owner review references, enrollment and archive identities when available, archive, normalized cost export, observed paid costs, exclusions, and cost gaps. Inspect `missingStreams` and `split.unarchived` to assess collection coverage. The census reports progress toward 50 complete natural holdout PR groups, 20 with confirmed breaks, and two independently reviewed pairs. `pairGap` reflects which pairs are observed. `reviewedPairGap` reflects which held-out pairs have retained owner reviews. Keep both counts and episode findings inside the restricted location through freeze.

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

The freeze command rejects holdout archives and holdout paid exports. Missing calibration telemetry must be resolved from attributable owner records to freeze a comparison. If a control, link, or review reference later changes, retain the updated intake result and rerun the dependent steps against the new pinned inputs.

After recording the freeze digest, authorize replay reviewers to open the matching holdout archives and paid exports in the restricted result. Use the split's holdout episode IDs to locate each inventory row. Use the exact split and the `census.independentPairs` references for the [held-out scorecard](benchmark-comparison.md#regenerate-the-held-out-scorecard). A natural batch with records for both pairs verifies intake. Scheduling remains governed by the existing selection policy pending qualified held-out evidence and its review.
