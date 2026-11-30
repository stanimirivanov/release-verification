# Repository agent guide

## Agent skills

Use `mattpocock/skills` as the primary workflow for planning, ticketing, implementation, TDD, review and pull requests. Repository verification gates, architectural constraints and authorization requirements apply throughout.

- For issues, dependencies and PR delivery, read the [issue tracker configuration](docs/agents/issue-tracker.md).
- For triage, read the [label mapping](docs/agents/triage-labels.md).
- For domain terms, ownership and architectural decisions, read the [domain guide](docs/agents/domain.md).

## Technical constraints

Argus, Perfeng and Argus SRE own their evidence and public contracts. Release Verification owns cross-project comparison, fixture identity and replay. Stop real providers before the offline replay. Track incomplete evidence separately from a completed assertion failure.

Use the Go version in `go.mod` and the pinned Microcks image under Docker. Run the relevant checks in the [pilot instructions](README.md) and retain the identities and results required by the [milestone](docs/roadmap/milestones.md).
