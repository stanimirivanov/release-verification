# Release Verification

Release Verification is a proposed Go platform that shows which registered consumers a provider change breaks. It compares real consumer outcomes across provider builds and uses Microcks to package the behavior for local and CI replay.

Start with the [project proposal](docs/proposal.md) and [implementation plan](docs/roadmap/milestones.md). The first milestone follows a pagination change that makes one catalog client silently omit an item while another continues to return it.

The [documentation map](docs/README.md) covers architecture, terminology and decisions. See [contributing](CONTRIBUTING.md) for the project workflow.
