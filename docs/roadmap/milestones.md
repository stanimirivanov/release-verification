# Implementation plan · From a provider change to a consumer failure

M1 uses the [pagination pilot stack](../adr/0003-pagination-pilot-stack.md). The [GitHub milestone](https://github.com/stanimirivanov/release-verification/milestone/1) tracks one issue per PR, including the [stack and plan PR issue](https://github.com/stanimirivanov/release-verification/issues/1).

## M1 · Identify the catalog client that loses an item

Use one controlled Catalog API, a released build and a candidate build. Both expose the same OpenAPI contract. Both receive the same seeded catalog and filter. Only item B matches. The released build returns B on its terminal first page. The candidate can scan a page of nonmatching records first, returning an empty list and cursor C. A request with C returns B and ends pagination. Drive both sequences to completion with a reference client during capture, since the affected consumer never asks for the second page.

### Acceptance matrix

Each cell is a planned assertion on the output of runnable consumer code. The expected complete result is always `[B]`. Pin a consumer revision across the two provider columns and reset the environment between attempts.

| Consumer revision | Released provider | Candidate provider | Expected finding |
| --- | --- | --- | --- |
| Storefront, original | Returns `[B]` | Returns `[]` after one request | Newly exposed failure. Item B missing. |
| Catalog Export | Returns `[B]` | Returns `[B]` after following C | Passes this scenario on both builds. |
| Storefront, corrected | Returns `[B]` | Returns `[B]` after following C | Repair verified on both builds. Preserve the original finding. |

### Delivery order

| Slice | Depends on | Deliverable and verification |
| --- | --- | --- |
| [PR-1 · Establish the provider behavior](https://github.com/stanimirivanov/release-verification/issues/2) | PR-0 | Build and identify both providers. Seed fresh data and drive the reference client. Save actual exchanges per build, including the cursor request. Run upstream Microcks conformance checks against the live endpoints and verify the page examples match the same schema. |
| [PR-2 · Establish consumer impact](https://github.com/stanimirivanov/release-verification/issues/3) | 1 | Run all six matrix cells against the real provider builds using each client's native runner. Assert visible item IDs and capture requested cursors. The original Storefront must exit normally with the wrong collection, so its failed assertion can be distinguished from a crash or timeout. |
| [PR-3 · Package both provider sequences](https://github.com/stanimirivanov/release-verification/issues/4) | 1 | Derive sanitized fixtures from the recorded exchanges. Bind them to the contract and provider revisions, preserve the cursor relationship with a synthetic value and import each set into an isolated Microcks instance or run. Verify the exact first and continuation responses and reject unmatched requests. |
| [PR-4 · Reproduce and reduce](https://github.com/stanimirivanov/release-verification/issues/5) | 2 and 3 | Run the same consumer checks against both simulations. Require agreement with every live matrix cell. Remove incidental fields one at a time only if the fixtures still conform and all outcomes persist, including the healthy client's retrieval of B. Retain the original capture provenance and final fixture digest. |
| [PR-5 · Publish and rerun](https://github.com/stanimirivanov/release-verification/issues/6) | 4 | The provider CI entry point publishes the impact table, owners, actual revisions, missing item, live and replay results, fixture digest and one local invocation. Consumer CI downloads that digest and reruns the comparison on its pinned client. Both entry points use the same assertion for that client. |

**M1 is complete when** three clean executions of the live matrix and the equivalent Microcks replays give the listed outcomes. A maintainer can reproduce the Storefront failure and the Export control using the published bundle, with the real provider offline. As negative controls, remove a consumer result, change an artifact digest and break a mock import. Each must produce incomplete evidence for the affected comparison. A baseline failure must be reported separately from a newly exposed failure. These checks establish the pilot result for the named clients and data only.

## Later milestones

| Milestone | Depends on | Deliverable and exit evidence |
| --- | --- | --- |
| M2 · Show impact across registered projects | M1 | Accept provider PR events and versioned registrations from independent consumer repositories. Add a PR summary and web detail view with owner, scenario, consumer revision, paired attempts and replay bundle. Register a third consumer with no runnable result and show it as unverified. Rerunning a newer revision must preserve the prior report. |
| M3 · Keep shared fixtures useful as APIs evolve | M2 | Import scoped staging examples through an existing HTTP recorder. Make redaction and link preservation repeatable. Reduce a longer sequence while preserving the failed consumer output and a passing control. Let owners review the fixture diff and replay the accepted revision offline. |
| M4 · Prioritize informative runs and propose correlations | M2 for ranking, M3 for correlation | Compare ML-assisted selection with declared dependencies and deterministic shape-based sampling on held-out changes under the same CI budget. Compare suggested field links with exact matching. Report confirmed failures per CI minute, missed affected consumers and incorrect proposed links. Adopt an assist only where it improves on its baseline without dropping required checks. Model unavailability must allow deterministic execution. |

Argus can supply candidate consumer or test mappings in M4. A reviewed Argus SRE finding can later supply a scenario, and Perfeng can attach measurements when the outcome involves performance. Each integration can be added independently once a concrete consumer case needs it. [Responsibilities](../architecture/overview.md)
