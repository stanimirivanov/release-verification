# GitHub issue tracker

Use GitHub Issues in `stanimirivanov/release-verification`. Verify the checkout’s origin and pass `--repo stanimirivanov/release-verification` to `gh` for writes. Publish specs and implementation tickets there. Reuse a supplied issue, its agreed title and its milestone. Use native blocking relationships where available and qualified links to work owned by other repositories.

Use `feature/issue-<number>` or `fix/issue-<number>`. Prefix commit subjects and PR titles with `[#<number>]`. Include `Closes #<number>`, verification evidence and known limitations in the PR. Pass multiline bodies using `--body-file`. On requested revisions, reuse the existing issue and PR branch. Merging and CI monitoring require an explicit request.

**PRs as a request surface: no.**
