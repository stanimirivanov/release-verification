# M4 paired-control archive

Release Verification enrolls a provider PR revision at the M2 registration and live-attempt boundary. Keep the enrollment and resulting archive in restricted storage authorized for every registration. They contain raw consumer evidence and are separate from the audience-filtered provider assessment.

## Enroll and reconcile an episode

Retain the provider event, build receipts, signed registration documents and receipts, and the complete `rv registration discover` snapshot from the same scope as the live runs. Record the eligible checks and their policy inputs before running them. Run `rv live` for every check in that frozen snapshot, including optional checks. Keep runner retries in the same private evidence directory and retain the final report for each check so all earlier attempts stay available.

The table lists the fields in the JSON document for `rv benchmark archive`.

| Field | Source |
| --- | --- |
| `pullRequest`, `base`, `baselineSHA256`, `candidateSHA256` | M2 input from the provider event and trusted build receipts. |
| `snapshot` | Complete JSON response from `rv registration discover`. |
| `lineage` | `cohort` is `natural`, `pilot`, or `seeded`. Record `enrolledAt` as the RFC 3339 timestamp when this revision became eligible and its policy inputs were frozen. List related backports, reverts, or seeded copies in `linkedPullRequests` as `{ "provider": "owner/repo", "number": 123 }`. Repeated revisions in the same provider PR group automatically. |
| `eligible` | One entry per source snapshot receipt with `registrationIdentity`, an explicit `required` boolean, optional owner-reviewed `criticality` (`critical`, `non-critical` or `unknown`), prerequisite registration identities, pinned `seed` and `environment` references, and the expected M2 `scenario` maps (`configuration`, `startingConditions`). Use reviewed, immutable seed and environment references. Consumer and assertion versions come from the snapshot receipt. |
| `observations` | One entry `{ "report": ..., "runnerCosts": [...] }` per available final `rv live` report. Each runner cost has the report's `producer` and `attemptID`, observed nonnegative `paidMilliseconds`, and the retained cost export's `source`. Record every available attempt cost, including interrupted attempts and retries. |
| `completedAt` | Trusted RFC 3339 completion timestamp for the full control when available. |

The archive recomputes the discovery digest, reconciles exact registration identities, and verifies each report against the same snapshot, request pins, and observed scenario. It rejects duplicate or out-of-scope enrollment and prerequisites outside the population or forming a cycle. The final archive contains a row for each eligible registration, including checks whose reports or completed attempts are missing. It retains the original M2 report and records the reviewed benchmark finding and exclusion reasons per check.

A newly exposed failure needs a completed baseline pass and two distinct, agreeing candidate failure attempts under equivalent starting conditions. The archive keeps a lone candidate failure with an incomplete benchmark finding. It distinguishes baseline failure, recovery, passes, conflicting observations, and incomplete evidence. A valid break remains visible when another check contradicts or lacks evidence. Counts for scoreable controls require a complete eligible population, a completion timestamp, and runner cost evidence for each observed attempt. Missing telemetry stays visible in the archive.

Build the CLI from this checkout and create the archive and split manifest.

```sh
go build -o /tmp/rv ./cmd/rv
/tmp/rv benchmark archive < enrollment.json > archive.json
jq -s '{episodes: .}' archives/*.json | /tmp/rv benchmark split > split.json
```

## Import paid costs from the paired-control workflow

Use the original M2 archive and the export from the owner of the authorized paired-control workflow. Keep the final live reports, the original CI billing or metering receipt, the workflow run and retry references, and the mapping from original record IDs to M2 attempts in the same restricted evidence store. Hash the original receipt bytes and use that digest as the export's `source`. Use the workflow and worker class from the reviewed CI configuration as the expected values when importing.

The owner export has `episode`, `workflow`, `workerClass`, `source`, and `records`. For an archive containing one episode, find its ID in `split.json` with `jq -er '.groups[0].episodes[0].id' split.json`. Find attempt identities with the following command and reconcile them against the original CI records. A retry or interrupted attempt with its own attempt identity has its own cost record.

```sh
jq -r '.checks[].report.attempts[]? | [.producer, .attemptID, .side, .outcome] | @tsv' archive.json
```

| Record kind | Required target fields |
| --- | --- |
| `attempt` | `producer` and `attemptID` from the final M2 report. |
| `setup` | `environment` from the eligible checks. Export setup once per distinct pinned environment. |
| `selector` | `selector` is one of `declared-dependency`, `shape-sampling`, `recent-failure`, `argus`, or `full-control`. |

Each record has a unique `recordID`, its `kind`, the target fields above, and an integer `paidMilliseconds` from the source. If the record ID differs from the original owner receipt's line or job ID, retain that original identity in `sourceRecordID`. For example, an explicitly billed zero for an identified job can support zero for each known component in that job. Give each component its own `recordID` and use the same `sourceRecordID` for the job. A shared receipt with a positive total needs individual attributable costs from the owner. For an aggregate the owner cannot allocate, retain the receipt and leave affected components without an amount. Use `null` or omit the amount for a known record without a measured cost. Use `0` for a supported measured zero. Job elapsed duration and estimated check cost are separate measurements.

Set `WORKFLOW` and `WORKER_CLASS` to the reviewed values. In the private evidence directory, verify the normalized export's source against the original receipt before importing.

```sh
set -eu
umask 077
source="sha256:$(sha256sum owner-cost-receipt.json | cut -d' ' -f1)"
jq -e --arg source "$source" '.source == $source' owner-cost-export.json >/dev/null
jq -n --arg workflow "$WORKFLOW" --arg workerClass "$WORKER_CLASS" \
  --slurpfile archive archive.json --slurpfile export owner-cost-export.json \
  '{archive:$archive[0],workflow:$workflow,workerClass:$workerClass,export:$export[0]}' |
  /tmp/rv benchmark import-costs > cost-import.json
jq '.archive' cost-import.json > archive-with-costs.json
jq '.costs' cost-import.json > paid-costs.json
jq '.gaps' cost-import.json
```

The importer checks episode, workflow and worker class, rejects duplicate or unmatchable attribution, and leaves missing amounts visible in `gaps`. It retains the normalized export for reconciliation and the original M2 findings in the updated archive. Use the original costless M2 archive for any rerun. `archive-with-costs.json` is the input to the usual split process and `paid-costs.json` supplies the paid overhead in the [benchmark comparison](benchmark-comparison.md). Keep the original archive alongside those outputs. A qualification archive retains its pilot cohort and any incomplete control. A measured zero supplies cost evidence but yields no finite findings-per-paid-minute rate on its own.

## Freeze the split

Keep all consecutive eligible revisions in the census, including controls that were incomplete. Supply known lineage links before generating the split. Transitive links and repeated revisions share one group. Groups containing mixed cohorts are excluded from natural scoring. Known M1–M3 pilots and seeded faults remain in their recorded qualification and stress cohorts.

The split rechecks each archive, records the SHA-256 of its compact Go JSON representation, and sorts complete natural PR groups by their latest enrollment time, using group identity to break ties. The first floor(0.60 × groups) belong to training, up to floor(0.80 × groups) belong to calibration, and the rest belong to holdout. A PR group with an incomplete natural control, unknown completion time or missing costs stays visible as excluded. Freeze the resulting manifest before evaluating holdout outcomes. The manifest contains grouping, provenance, coverage and history. Outcome labels stay in the restricted episode archives. A rebuild with a different provider artifact or a rebase to a different baseline is a distinct episode in the same PR group. Regenerating after adding linked revisions or newly completed controls produces a new freeze.

The feature cutoff is each episode's enrollment time. Its `history` lists full controls from earlier training and calibration groups only when `completedAt` is strictly before that cutoff. History excludes the same group, holdout outcomes, and pilot or seeded controls. Use the per-episode list when producing features so that a late control from an earlier group cannot contribute its outcomes or timings.

After freezing, pass the saved manifest and the same archives to the census command. The command checks archive digests and split membership before counting complete holdout PR groups and groups with a confirmed break, once each.

```sh
jq -s --slurpfile split split.json '{episodes: ., split: $split[0]}' archives/*.json |
  /tmp/rv benchmark census > census.json
```

The census lists observed holdout pairs using lowercase GitHub repository names. Its pair gap is a lower bound based on the observed pair count. Confirm independent ownership from retained pair records before counting pairs toward the milestone.

Use the pinned split and enrollment digests to freeze the [calibrated ranking comparison](benchmark-comparison.md) before opening holdout controls.

## Perfeng → Argus qualification

The [independent M2 pilot](https://github.com/stanimirivanov/release-verification/issues/24) used [Perfeng PR #380](https://github.com/stanimirivanov/perfeng-control-plane/pull/380) and published its [immutable assessment](https://github.com/stanimirivanov/perfeng-control-plane/blob/df071e93c9b10fad253dc015c5d6ee3b7a1c4ae6/assessment.md). Rebuild the actual catalog handler and Argus reader using their supported Go toolchain (Go 1.26.11 at these pins). Use disposable checkouts of Perfeng at baseline `35a57a3793703be81f824900c199bdf4bb76e7e9` and candidate `68b46a16f2d890424e837446344b57fb24900533`, and Argus at `2f472a18cb01a1287cff82c0d8abc01ee22c5f29`.

The baseline PR source predates the disposable listener. In the baseline checkout extract only the test-only listener from Perfeng commit `9335d935ed4f4df264f47a3fccb200e294ad6716` via `git show`. The candidate already includes the listener. The rebuild records fresh binary digests in the enrollment.

```sh
# Use absolute paths to the three pinned checkouts and a writable build directory.
fixture=internal/httpapi/catalog_pilot_test.go
git -C "$PERFENG_BASELINE" show "9335d935ed4f4df264f47a3fccb200e294ad6716:$fixture" \
  > "$PERFENG_BASELINE/$fixture"
(cd "$PERFENG_BASELINE" && go test -c -trimpath -o "$BUILD/baseline.test" ./internal/httpapi)
(cd "$PERFENG_CANDIDATE" && go test -c -trimpath -o "$BUILD/candidate.test" ./internal/httpapi)
(cd "$ARGUS" && go build -trimpath -o "$BUILD/argus-catalog" ./cmd/performance-catalog-pilot)
go build -o "$BUILD/rv" ./cmd/rv

scripts/check-benchmark-archive.sh "$BUILD/rv" "$ARGUS/scripts/verify-perfeng-catalog-pilot.sh" \
  "$BUILD/argus-catalog" "$BUILD/baseline.test" "$BUILD/candidate.test" \
  "$PERFENG_BASELINE/internal/contract/snapshot/examples/performance-catalog/pages.json" \
  "$BUILD/qualification"
```

The independent Argus pilot script publishes fresh local signed fixture registrations and exercises the setup under `primer/`. The wrapper records the discovery snapshot, eligibility, scenarios and enrollment time in `frozen-enrollment.json` before running the qualification checks. SHA-256 references identify the retained `seed.json` fixture and `environment.json` descriptor. The descriptor records the local platform and process settings. The M2 runner records the fixture checksum and effective scenario in its attempts.

The qualification starts fresh loopback-only providers for two executions of each routed check and retains the M2 deliveries under `live/`. The wrapper verifies that none of the qualification attempt identities appear in the primer and that the final reports were written after the enrollment freeze. The continuation assertion passed on both baseline attempts with two pages and the `checkout-smoke` profile. Both candidate attempts stopped at one page and rejected the incomplete snapshot. The optional single-page assertion passed twice on each build. The unavailable runner remained enrolled with zero attempts and an incomplete finding. The three rows reconcile to the discovery snapshot. The M2 runner lacks per-attempt cost telemetry and the whole control did not complete, so the episode contributes pilot evidence only.

## Pair inventory and natural history

| Provider → consumer | Available evidence | Natural controls admitted |
| --- | --- | --- |
| Perfeng Control Plane → Argus | Pinned M2 catalog pilot, including the repeatable continuation break, passing single-page control and unavailable runner above. | 0 |
| Microcks → Release Verification | The independently maintained Microcks runtime runs in Release Verification's `TestPackagedReplay` and provider conformance CI. The current pin is `quay.io/microcks/microcks-uber:1.16.0@sha256:0e487a792d542595fe718ec278d22ad9f5f954bb2d84446388d570ca4452b618`. Upstream releases 1.16.0, 1.15.0, 1.14.0 and 1.13.2 are candidates for historical intake. [Upstream release history](https://github.com/microcks/microcks/releases) | 0 |

Historical enrollment for Microcks still needs the provider PR and lineage crosswalk, trusted baseline and candidate image digests, a consumer-owner-approved pinned replay assertion and discovery snapshot, and original paired live attempts covering the eligible checks with completion times and runner costs. Collect consecutive eligible provider changes prospectively if those records are unavailable.

The qualified archive has **0 of 50** complete natural holdout PR groups and **0 of 20** groups with confirmed breaks, with **0 of 2** qualifying pairs represented in natural holdout. The known Perfeng → Argus break remains visible in the pilot cohort.
