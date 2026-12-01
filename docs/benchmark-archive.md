# M4 paired-control archive

Release Verification enrolls a provider PR revision at the M2 registration and live-attempt boundary. Keep the enrollment and resulting archive in restricted storage authorized for every registration. They contain raw consumer evidence and are separate from the audience-filtered provider assessment.

## Enroll and reconcile an episode

Retain the provider event, build receipts, signed registration documents and receipts, and the complete `rv registration discover` snapshot from the same scope as the live runs. Record the eligible checks and their policy inputs before running them. Run `rv live` for every check in that frozen snapshot, including optional checks. Keep runner retries in the same private evidence directory and retain the final report for each check so all earlier attempts stay available.

Send one JSON object to `rv benchmark archive`. It includes:

| Field | Source |
| --- | --- |
| `pullRequest`, `base`, `baselineSHA256`, `candidateSHA256` | M2 input from the provider event and trusted build receipts. |
| `snapshot` | Complete JSON response from `rv registration discover`. |
| `lineage` | `cohort` is `natural`, `pilot`, or `seeded`. Record `enrolledAt` as the RFC 3339 timestamp when this revision became eligible and its policy inputs were frozen. List related backports, reverts, or seeded copies in `linkedPullRequests` as `{ "provider": "owner/repo", "number": 123 }`. Repeated revisions in the same provider PR group automatically. |
| `eligible` | One entry per source snapshot receipt with `registrationIdentity`, an explicit `required` boolean, prerequisite registration identities, pinned `seed` and `environment` references, and the expected M2 `scenario` maps (`configuration`, `startingConditions`). Use reviewed, immutable seed and environment references. Consumer and assertion versions come from the snapshot receipt. |
| `observations` | One entry `{ "report": ..., "runnerCosts": [...] }` per available final `rv live` report. Each runner cost has the report's `producer` and `attemptID`, observed nonnegative `paidMilliseconds`, and the retained cost export's `source`. Record every available attempt cost, including interrupted attempts and retries. |
| `completedAt` | Trusted RFC 3339 completion timestamp for the full control when available. |

The archive recomputes the discovery digest, reconciles exact registration identities, and verifies each report against the same snapshot, request pins, and observed scenario. It rejects duplicate or out-of-scope enrollment and prerequisites outside the population or forming a cycle. The final archive contains a row for each eligible registration, including checks whose reports or completed attempts are missing. It retains the original M2 report and records the reviewed benchmark finding and exclusion reasons per check.

A newly exposed failure needs a completed baseline pass and two distinct, agreeing candidate failure attempts under equivalent starting conditions. The archive keeps a lone candidate failure with an incomplete benchmark finding. It distinguishes baseline failure, recovery, passes, conflicting observations, and incomplete evidence. A valid break remains visible when another check contradicts or lacks evidence. Counts for scoreable controls require a complete eligible population, a completion timestamp, and runner cost evidence for each observed attempt. Missing telemetry stays visible in the archive.

Build the CLI from this checkout:

```sh
go build -o /tmp/rv ./cmd/rv
/tmp/rv benchmark archive < enrollment.json > archive.json
jq -s '{episodes: .}' archives/*.json | /tmp/rv benchmark split > split.json
```

## Freeze the split

Keep all consecutive eligible revisions in the census, including controls that were incomplete. Supply known lineage links before generating the split. Transitive links and repeated revisions share one group. Groups containing mixed cohorts are excluded from natural scoring. Known M1–M3 pilots and seeded faults remain in their recorded qualification and stress cohorts.

The split rechecks each archive, records the SHA-256 of its compact Go JSON representation, and sorts complete natural PR groups by their latest enrollment time, using group identity to break ties. The first floor(0.60 × groups) belong to training, up to floor(0.80 × groups) belong to calibration, and the rest belong to holdout. A PR group with an incomplete natural control, unknown completion time or missing costs stays visible as excluded. Freeze the resulting manifest before evaluating holdout outcomes. Regenerating after adding linked revisions or newly completed controls produces a new freeze.

The feature cutoff is each episode's enrollment time. Its `history` lists full controls from earlier training and calibration groups only when `completedAt` is strictly before that cutoff. History excludes the same group, holdout outcomes, and pilot or seeded controls. Use the per-episode list when producing features so that a late control from an earlier group cannot contribute its outcomes or timings.

The census counts complete holdout PR groups once, counts groups with at least one confirmed break once, and lists the provider–consumer pairs represented in the holdout. Confirm independent ownership from the retained pair records.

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

The check uses fresh local signed fixture registrations with the Argus pilot script, loopback-only fixture providers, and two independent executions per routed check. The continuation assertion passed on both baseline attempts with two pages and the `checkout-smoke` profile. Both candidate attempts stopped at one page and rejected the incomplete snapshot. The optional single-page assertion passed twice on each build. The unavailable runner remained enrolled with zero attempts and an incomplete finding. The three rows reconcile to the discovery snapshot. The M2 runner lacks per-attempt cost telemetry and the whole control did not complete, so the episode contributes pilot evidence only.

## Pair inventory and natural history

| Provider → consumer | Available evidence | Natural controls admitted |
| --- | --- | --- |
| Perfeng Control Plane → Argus | Pinned M2 catalog pilot, including the repeatable continuation break, passing single-page control and unavailable runner above. | 0 |
| Perfeng Contracts → Perfeng Environment | The [environment updater and verification workflow](https://github.com/stanimirivanov/perfeng-environment/blob/3e57dddca6b5f7e65da6f382e1c93cd037deb44e/docs/development/contract-distribution.md) consume signed bundles from the separate [contract release history](https://github.com/stanimirivanov/perfeng-contracts/releases/tag/contract-history-42672401359). The release retains nine revision-pinned bundle, manifest, candidate and admission sets plus the signed catalog, providing candidate chronology for the independently maintained provider and consumer. | 0 |

For the second pair, the retained artifacts establish bundle and admission identities. Enrollment still needs a consumer-owner-approved pinned assertion for the environment updater, PR lineage crosswalks, and full eligible paired attempts with completion times and costs. Collect consecutive eligible changes prospectively if the historical artifacts cannot support those controls.

The qualified archive has **0 of 50** complete natural holdout PR groups and **0 of 20** groups with confirmed breaks, with **0 of 2** qualifying pairs represented in natural holdout. The known Perfeng → Argus break remains visible in the pilot cohort.
