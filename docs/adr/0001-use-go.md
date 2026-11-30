# ADR 0001 · Use Go for Release Verification

**Status** — Accepted by project owner direction.

Use Go as the implementation language for Release Verification. Generated regression cases must work with the tested projects' native runners, so the language of a generated test can differ from the platform language.

Select the Go version, dependency policy, execution model, persistence, model integration and UI technology in later decisions as their requirements become concrete.
