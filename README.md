# Release Verification

Release Verification is a proposed Go platform that shows which registered consumers a provider change breaks. It compares real consumer outcomes across provider builds and uses Microcks to package the behavior for local and CI replay.

Start with the [project proposal](docs/proposal.md) and [implementation plan](docs/roadmap/milestones.md). The first milestone follows a pagination change that makes one catalog client silently omit an item while another continues to return it.

The [documentation map](docs/README.md) covers architecture, terminology and decisions. See [contributing](CONTRIBUTING.md) for the project workflow.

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
