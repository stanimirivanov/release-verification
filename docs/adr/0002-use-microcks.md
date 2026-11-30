# ADR 0002 · Use upstream Microcks for provider simulation and conformance

**Status** — Accepted by project owner direction.

Use upstream Microcks to import versioned contracts and examples, run provider conformance checks and serve isolated baseline and candidate simulations. This reuses the artifact formats and request dispatch needed for a portable consumer reproducer. Building a custom mock server would duplicate those capabilities. [Microcks HAR import](https://microcks.io/documentation/references/artifacts/har-conventions/)

Release Verification owns the link between the observed provider exchanges, consumer revisions and business assertion. Its report distinguishes live provider execution from simulation. For M1, verify that an exported pagination fixture reproduces the live results in fresh Microcks runs from both CI entry points. Select the Microcks version and integration mechanism during M1 setup.
