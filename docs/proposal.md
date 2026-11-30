# Release Verification · Consumer impact on provider pull requests

When a team changes a shared API, its pull request should answer **which consumer revision breaks, what its user loses, and how either team can reproduce it**. Release Verification will run registered consumers against behavior from the released provider and the candidate. Microcks will make the relevant exchanges replayable on a laptop or in either team's CI.

## The first finding a developer should see

> **Catalog API PR · proposed M1 output**
>
> Storefront omits item B with the candidate provider. The released provider returns B on the first page. The candidate returns an empty page with a continuation cursor, then returns B on the next page. Storefront stops after the empty page. Catalog Export follows the cursor and returns B with both builds.

Both provider responses satisfy the same API specification. A schema check can confirm that either page is legal. Only an assertion on the consumer's output shows whether the user gets the complete catalog. Empty filtered pages with a continuation key are documented behavior in DynamoDB. M1 uses a small catalog API with this rule, synthetic data and runnable clients. The example describes a planned pilot. [Pagination semantics behind the example](https://docs.aws.amazon.com/amazondynamodb/latest/APIReference/API_Query.html)

## How teams use it

1. **Onboard once.** The provider owner supplies a versioned contract, a released build, a candidate build and a repeatable data setup. Each participating consumer owner registers its build, test entry point and observable expectation. For the catalog, both clients must return the complete seeded set of item IDs.
2. **Compare on the provider PR.** CI runs each pinned consumer against both real provider builds from the same initial state. A report row identifies the consumer owner, revisions, expected and actual output, and the first relevant difference. A run that fails on both sides is a pre-existing failure for that assertion. Missing runs and unstable comparisons stay visible. Every result is scoped to the listed consumers and scenarios.
3. **Hand the failure to either team.** The report attaches a sanitized, versioned fixture derived from the provider exchanges. Microcks serves the baseline and candidate examples separately. A developer runs the same consumer check against each fixture locally. The report identifies which evidence came from real builds and which came from simulation.
4. **Decide who changes what.** The consumer owner can correct an assumption and rerun both sides. The provider owner can revise the rollout or support the old behavior. The release owner decides whether to ship. The retained fixture gives both teams a regression case they can use on the next change.

## What we reuse and what we build

| Responsibility | Reuse | Build in Release Verification |
| --- | --- | --- |
| Capture and replay | Existing CI test client or bounded HTTP recorder, Microcks artifact import, request dispatch, mock endpoints and conformance runner | Associate each exchange with its producing build and scenario. Sanitize linked values consistently, verify that the import matched, and package examples with their replay instructions. |
| Exercise real code | Consumer-owned assertions and native test commands, provider-owned build and seed process, existing CI runners and artifact storage | Select registered consumers, coordinate comparable runs, bind results to exact revisions and distinguish a newly exposed failure from an existing failure or missing evidence. |
| Explain and share a failure | Microcks serves the recorded dependency behavior. CI runs the real consumer against that behavior. | Reduce the fixture while preserving the observed failure and passing controls. Publish a PR result and, later, a web view with revision history, ownership and a local replay action. |

Microcks already supports augmenting a versioned API with captured examples. Its own conformance results describe the provider boundary. The product's added evidence is the downstream assertion and the comparison that explains why it changed. [Microcks multi-artifact support](https://microcks.io/documentation/explanations/multi-artifacts/)

## Where ML helps

M1 uses an explicit consumer list, exact cursor matching and a deterministic comparison. Later, ML can prioritize rare response sequences within a CI budget and suggest links across sanitized exchanges when IDs or field names vary. Argus can contribute change-impact signals. Each suggested case must reproduce the observed difference before publication. Owners control business assertions and accepted masking rules. Evaluate ML against simple selection and matching rules using confirmed failures found per CI minute, missed affected consumers and reviewer corrections. [Implementation plan](roadmap/milestones.md)
