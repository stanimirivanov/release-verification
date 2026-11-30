# Architecture and ownership

A provider PR identifies two builds and a scenario. Release Verification pairs both builds with the same consumer revision, seed and assertion. The live comparison establishes impact. A second comparison replays the provider exchanges through Microcks to give both teams a portable reproducer. The report links both forms of evidence and identifies the dependency used in each attempt.

| Owner | Responsibility |
| --- | --- |
| Provider team | Publish the contract, baseline and candidate builds, reproducible seed and scenario inputs. Review behavior changes and rollout options. |
| Consumer team | Register the supported revision, owner, runnable check and expected user-visible outcome. Review fixture and assertion changes. |
| Upstream Microcks | Import the contract and examples, select responses for incoming requests, serve the simulated provider and run provider conformance checks. |
| Release Verification (Go) | Coordinate live and replay comparisons, preserve capture provenance and cursor or ID links during sanitization, reduce fixtures, and publish consumer outcomes and replay instructions. |
| Participating CI | Execute pinned builds, collect observations and publish immutable artifacts. The provider and consumer entry points can rerun the same case. |
| Argus | Supply change-impact and test-selection evidence when available. Release Verification records the consumers actually exercised. |
| Perfeng | Own performance workloads, baselines and measurement conclusions for cases that require them. |
| Argus SRE | Own incident investigation and the reviewed findings that can seed a case. |

For a **newly exposed failure**, the same consumer and assertion must pass on the live baseline and fail on the live candidate with comparable inputs. Two passes mean the consumer passed that scenario. Two failures indicate a baseline failure as well. A baseline failure followed by a pass indicates recovery. Missing, mismatched or unstable runs leave impact unresolved. If live runs establish a failure and simulation disagrees, retain the live finding and mark the reproducer unverified. A release owner interprets the report in light of the registered population and any untested consumers.

The PR summary and planned web UI read the same report revision. ML can propose examples and prioritize optional runs. Execution and owner-approved assertions determine the result. [Pilot and delivery plan](../roadmap/milestones.md)
