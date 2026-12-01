# Release Verification

Release Verification is a proposed Go platform that shows which registered consumers a provider change breaks. It compares real consumer outcomes across provider builds and uses Microcks to package the behavior for local and CI replay.

Start with the [project proposal](docs/proposal.md) and [implementation plan](docs/roadmap/milestones.md). The first milestone follows a pagination change that makes one catalog client silently omit an item while another continues to return it.

The [documentation map](docs/README.md) covers architecture, terminology and decisions. See [contributing](CONTRIBUTING.md) for the project workflow.

See [consumer registration](docs/registration.md) to publish a reviewed obligation and discover it for a provider PR. The [provider report](docs/registration.md#publish-the-provider-pr-summary-and-web-detail) shows confirmed consumer impact while other checks are still running.

## Verify the pilot providers

With Go 1.27.4 and a running Docker engine, run the following from the repository root. Use an empty evidence directory for each run.

```sh
RV_EVIDENCE_DIR="$(mktemp -d)"
export RV_EVIDENCE_DIR
go vet ./...
go test -count=1 ./...
```

The suite builds distinct catalog binaries, walks each live HTTP sequence, and starts a fresh Microcks 1.16.0 instance for each build. Both use the same [OpenAPI contract](pilot/catalog.openapi.yaml). The reference client filters for the selected category and follows the returned cursor even when a page is empty. A separate malformed endpoint exercises the schema failure path.

Each provider evidence file contains the provider binary and contract SHA-256 values, the pinned Microcks image, the actual HTTP exchanges and the Microcks result. The baseline file also contains the malformed control result. GitHub Actions includes both files in the `catalog-provider-evidence` artifact.

## Compare live consumer outcomes

Run `go test -count=1 ./pilot -run '^TestLiveConsumerImpact$'` for the six live HTTP checks. Set `RV_EVIDENCE_DIR` as above to keep `live-consumers.json`. The existing CI artifact includes this report.

Each pair uses one consumer binary, a fresh provider process for each attempt, and the same expected item IDs (`["B"]`). The report retains all three consumer revisions, provider and consumer binary digests, item IDs, and requested cursors in order. An empty cursor string denotes the initial request. A consumer that exits unsuccessfully produces incomplete evidence.

## Package and replay provider captures

Use the `baseline.json` and `candidate.json` files from the provider conformance run. Their exchanges include a JSON `body`. The exact comparison evidence uses `bodyBase64` to preserve the original HTTP response bytes and serves as a record of what the producer read. The command prints the path of the archive, named for the SHA-256 of its compressed bytes.

```sh
go run ./cmd/package-catalog -evidence "$RV_EVIDENCE_DIR" -out "$RV_EVIDENCE_DIR"
```

The archive contains the shared OpenAPI contract, separate baseline and candidate HAR files, Microcks dispatch metadata, and a versioned manifest. Packaging validates each original body against the contract before selecting the item IDs, optional continuation cursor, and synthetic scan count. It substitutes `page-1` for the continuation cursor in the response and following request. The canonical host, entry timestamps and archive headers make the output reproducible.

The v2 manifest identifies the scenario and pins the contract, provider binaries, sanitized source exchanges and HAR assignments by SHA-256. The sanitized source files retain the full allowed response before reduction. Before importing, replay checks that both HARs derive byte-for-byte from their assigned sanitized sources using the same allowed field deletions. The broken-import control uses a historical v1 manifest to exercise Microcks’ own import failure path.

For each variant, start a fresh Microcks instance, import `catalog.openapi.yaml` as the primary artifact, then import that variant's HAR and finally `replay-metadata.yaml` as secondary artifacts. Applying the dispatcher last restricts responses to that capture. Run `go test -count=1 -v ./pilot -run '^TestPackagedReplay$'` to exercise this sequence with the live providers offline during replay. With `RV_EVIDENCE_DIR` set, the test retains the verified archive.

## Reduce the consumer replay fixture

Run `go run ./cmd/rv compare --out evidence/run-1` with Docker running. The output directory receives the original and reduced archives and `consumer-reduction.json`. Check the report's `status` for the current attempt. A failed comparison exits nonzero and leaves an `incomplete` report with the failure `stage` and the live observations and replay trials completed before it failed. A new comparison clears the previous `pagination-case.json`, `summary.md` and any `shared-regression.json` before starting the runner. Compare and replay serialize writes to the same output directory and publish an incomplete report before the runner starts. A successful comparison publishes the new case and summary.

The test records the three consumer binaries against both live builds, waits for every provider process to exit, then runs the same binaries against fresh Microcks endpoints for each proposed fixture. It first compares every field in the sanitized responses, including the scan count, with only the documented cursor substitution. A reduction trial must produce schema-valid pages and match all six live item lists and ordered cursor requests. The report records each trial’s digest and verdict alongside the live findings.

The pilot tries two field deletions. Removing the optional synthetic scan count preserves the failure and controls. Removing the continuation cursor leaves the first page schema-valid but prevents Export and corrected Storefront from reaching item B. The reducer records that trial as unverified and retains the last verified bundle.

## Run the shared pagination regression

Provider CI runs three fresh live matrices and their Microcks replays. It generates `pagination-case.json` from each accepted reduction. The case pins the fixture digest, runner revision, consumer binaries and live assertions. The provider and consumer workflows both execute it with `rv replay`. A verified replay can contain a failing consumer assertion. If a replay page violates the schema, the overall replay is incomplete. A consumer that finished on earlier valid pages retains its reproduction result. For the original Storefront, the expected IDs are `["B"]` and the candidate returns `[]`.

Download the provider run’s `catalog-provider-evidence` artifact under `evidence/`. Check out the exact `runnerRevision` in `pagination-case.json` and use the case’s `bundleSHA256`. This also applies to historical v1 archives. Use the original Go build environment to reproduce the pinned client binaries. From the repository root, run:

```sh
go run ./cmd/rv replay --bundle "evidence/run-3/$SHA256.tar.gz" --sha256 "$SHA256" --out replay-result
```

Replay starts isolated Microcks containers and rebuilds the three pinned clients. It requires Docker and the producer’s Go build environment. The JSON verdict in `replay-result/shared-regression.json` records each simulated outcome. A digest mismatch, failed import, missing output or disagreement produces incomplete evidence and a nonzero exit. The report retains completed replay cells, and schema diagnostics include the simulated variant, one-based page number and cursor. Each row has a `liveFinding` and a `reproduction` status per variant. The row's `finding` remains `incomplete` when either side cannot be reproduced.

The provider artifact retains the per-run live and replay evidence and reduced archives. Each producer run saves the exact synthetic source exchanges in `captures/<raw-sha256>.json`. Its `captureProvenanceIndex` in `consumer-reduction.json` names the index under `capture-provenance/<original-bundle-sha256>/<index-sha256>.json`. The index links raw files to the sanitized source digests. Reusing an output directory can advance `capture-provenance.json` to the latest index while earlier digest-addressed indices and captures remain available. The consumer replay artifact contains the sanitized archive and case only.

When the current reader examines a valid v1 bundle, `replay.captureProvenance` records `historical raw capture unavailable`. A runner revision mismatch still produces an incomplete result before building the clients or starting Microcks. Use the archived case and bundle with the original pinned checkout to execute that replay.

A standalone comparison's `summary.md` contains a replay command for its output directory. Run it from the repository root at the recorded runner revision. For an independent Actions rerun, dispatch **Consumer pagination replay** at the producer revision with its run ID, artifact ID and reduced bundle SHA-256. The provider workflow also calls this consumer workflow automatically after uploading the artifact.
