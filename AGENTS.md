# Repository agent guide

Use the [documentation map](docs/README.md) to locate the applicable proposal, milestone or decision. Use the [glossary](GLOSSARY.md) for domain terms.

Respect the project sequence in [CONTRIBUTING.md](CONTRIBUTING.md). Keep work scoped to this repository and its milestone. Treat Argus, Perfeng and Argus SRE as independent evidence producers and consult their own instructions before making changes there.

Record durable choices in the [ADR index](docs/adr/README.md). Verify observable behavior against milestone acceptance criteria and distinguish missing evidence from a failing assertion.

## Delivering planned work

Use Git and the GitHub CLI to deliver each implementation as a pull request linked to a dedicated issue.

1. Check working tree status and preserve existing work. Start from a clean main branch updated with `git pull --ff-only`. Read only the instructions, plan and source relevant to the task.
2. Create a GitHub issue with requirements, scope and verifiable acceptance criteria. Use the agreed plan title, including its `PR-{n}` prefix when present. Attach the corresponding milestone. Branch from main as `feature/issue-<number>` or `fix/issue-<number>`.
3. Implement the smallest coherent change in scope. Follow repository conventions and run focused tests, lint and type checks as applicable. Expand verification for cross-cutting changes or insufficient coverage. Resolve failures caused by the implementation.
4. Review the final diff and stage only related files. Commit as `[#<number>] <concise summary>`, push the branch and open the PR with `gh`. Title it `[#<number>] <PR title>`. Include `Closes #<number>`, the implementation summary, verification results and any known limitations.
5. Return the PR URL and verification status, then stop. Leave merging, CI polling and further revisions for explicit requests.

For requested PR revisions, reuse the branch, issue number and conversation context. Inspect the relevant feedback, apply the correction and verify it. Commit with the same issue prefix, push, comment on the PR with the issue and resolution, then return the existing PR URL and stop.

Prefer existing scripts for deterministic Git operations. Avoid unrelated refactoring and repeated exploration or testing when the inputs are unchanged. Preserve existing work when repository state is unexpected.
