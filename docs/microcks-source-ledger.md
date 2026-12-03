# Verify a Microcks source ledger

A Microcks → Release Verification ledger can enter live intake after the
custodian checks it against the original provider window and authorized evidence.
The offline verifier binds the closed ledger and restricted evidence index to
the custodian's separately recorded approval, then runs the reviewed native
intake twice. It leaves the private result and a replay record for the owner.
[Issue #62](https://github.com/stanimirivanov/release-verification/issues/62) ·
[Live intake specification](https://github.com/stanimirivanov/release-verification/issues/57#issuecomment-7382693173)

## Readiness of Microcks #2446

The #2446 workflow retained a point-in-time upstream PR status, exact upstream
base and head build receipts, and a reviewed consumer enrollment route. PR #59
records prior owner eligibility approval, an independent pair review, protected
publication, and a restricted capture with the original metering receipt. The
capture job identifies where the CI owner can start tracing billing attribution.
[PR #59](https://github.com/stanimirivanov/release-verification/pull/59) ·
[Original capture recipe](https://github.com/stanimirivanov/release-verification/blob/d73468b245814cbbdc676643029ded213edb79da/.github/microcks-2446-control.sh#L29-L89) ·
[Protected publisher](https://github.com/stanimirivanov/release-verification/actions/runs/46759995134) ·
[Restricted capture job](https://github.com/stanimirivanov/release-verification/actions/runs/46768045021/job/143073903189)

The source closure for #2446 is **pending custodian verification**. Draft PR
#61 rehearsed intake with a reconstructed ledger. Recover the original
consecutive source export, the approved opening and closing cursor records,
the CI policy and original decisions for every revision, and the independently
retained closure digest and approval. Obtain authorized immutable coordinates
for the exact frozen enrollment, reports, and CI cost receipt. Reconcile
original provider status times and source lineage before admitting the
historical episode. The single pre-setup PR status and capture job identifiers
provide leads for the custodians. [Draft PR #61](https://github.com/stanimirivanov/release-verification/pull/61)

## Custodian review

1. Review the original source export against the approved target-branch CI
   policy and the opening and closing source cursors. Trace every intervening
   revision to its original event and dated eligibility decision. A new base,
   head or artifact pair has its own row. A retry of the same builds preserves
   the existing enrollment. The closing event can be a retry or another source
   event beyond the last distinct revision. Record known backports, reverts and
   seeded copies, policy exclusions with reasons, and eligible revisions whose
   original enrollment is unavailable.
2. Reconcile the original build receipts to the exact base and head and to the
   canonical image digests in the frozen enrollment. Verify original provider
   status proving that enrollment preceded merge. Check the trusted discovery
   population against the original protected publication documents, signatures,
   publisher grant, acknowledged registry receipts and runner pins. Review
   eligibility, required status, criticality, prerequisites, seed, environment
   and scenario before execution. Retain the independent review establishing
   who owns the provider and consumer.
3. Retain the original enrollment and separate final reports, trusted
   completion record and original CI metering receipt. Have the billing owner
   reconcile attributable attempt, retry, setup and selector charges through the
   [paid cost importer](benchmark-archive.md#import-paid-costs-from-the-paired-control-workflow).
   Preserve unknown amounts as gaps, including when a receipt supplies an
   unattributable aggregate. Keep the approved workflow revision and worker
   class. Keep the selected window and eligibility decisions independent of
   control findings and costs.
4. Save the exact closed-ledger bytes, evidence index, and immutable input
   coordinates in restricted storage. Retain the approval record separately
   in an owner-controlled location and record the ledger digest before the
   intake operator opens outcomes. For historical recovery, document how the
   original records establish closure and the outcome-access boundary. The
   intake operator obtains the approval through the trusted custodian channel
   and confirms the authority, timestamps and approved scope there. The
   verifier checks file identities and supported evidence fields against that
   approval. The custodian verifies the completeness, authority and timing of
   the original event export, decisions and approval.

## Restricted files

Materialize the authorized artifacts in a private, read-only evidence
directory. All file references in `evidence-index.json` are objects with
`path` and `sha256`. Use a relative local path and `sha256:<lowercase hex>`
of the exact bytes. Keep immutable remote coordinates alongside the restricted
records for retrieval and audit. Use separate storage for the approval and
write results into a new directory within an authorized private output area.

| File | Version 1 contract |
| --- | --- |
| `closed-ledger.json` | Use the draft #61 closed ledger fields: `provider`, `consumer`, `ciPolicy`, inclusive `firstSequence` and `throughSequence`, and `revisions` in original sequence order. Rows include `sequence`, `pullRequest`, `base`, `observedAt`, `event` digest, `mode`, `eligibility`, original `buildReceipt` digest when available, and known `linkedPullRequests`. Use `reason` for policy exclusions. For an empty observed window, set `throughSequence` to `firstSequence - 1`. |
| `evidence-index.json` | Include `version: 1`, the same bounds, and file references `sourceExport`, `openingCursor`, `closingCursor`, `closingEvent` (original boundary event, or null for an empty window), `ciPolicy`, `independenceReview` and `workflowReview`. The owner-approved cursor records expose `after` (opening predecessor ordinal), `through` (closing last included ledger ordinal) and `event` (closing event digest or null). Set `workflow` and `workerClass` to the approved values for this window. Include one `revisions` entry for every ledger ordinal. |
| Separate custodian approval | Include `version: 1`, `evidenceKind: "owner"`, `pair: "microcks/microcks → stanimirivanov/release-verification"`, the named `authority`, `decision: "approved"`, `closedAt`, `outcomesReleasedAt`, `ledgerSHA256`, `evidenceIndexSHA256`, and `reviewedIntake` containing the reviewed source `revision` and executable `sha256`. Use RFC 3339 timestamps. Use `evidenceKind: "synthetic"` for fixtures. |

For each evidence-index revision, record `sequence`, `eligibility` and
`linkedPullRequests` (an empty array if none are known). Index the original
`event`, `eligibilityDecision` and `lineageReview`. If the ledger has a
`buildReceipt`, index that exact paired receipt as well. If the revision was
excluded or lacks timely enrollment, record the specific `reason` and omit
`enrollment`. An original enrolled revision also has these
`enrollment` fields:

| Fields | Retained inputs |
| --- | --- |
| `frozen`, `enrollmentReview`, `discovery` | The original outcome-free archive input, owner eligibility approval and original trusted discovery response. |
| `baselineBuildReceipt`, `candidateBuildReceipt` | Exact side receipts carrying `side`, `revision` and prefixed `ociManifest`. The original paired receipt has `baseline` and `candidate` objects matching those receipts. |
| `mergeEvidence`, `mergedAt` or `observedOpenAt` | Original provider status with `number`, exact `base` and `head` (or GitHub branch objects with `sha`), `state` and `merged`. A merged record includes `mergedAt` or `merged_at`. An open record includes its original `observedAt` at or after enrollment, with the PR still open. Index the matching time. The pre-setup #2446 projection needs additional original time evidence if it cannot establish this order. |
| `runnerBuildReceipt`, `registrations`, `files` | Original approved runner build receipt. Each signed registration entry has references to the original `document`, detached `signature` and `publicationReceipt`. Index the frozen seed and environment files in `files`. |
| `reports`, `completion`, `paid` | An array of available final `rv live` reports, one per check. When available, provide `completion` containing local receipt reference `record` and trusted RFC 3339 time `at`. When costs are available, provide `paid` containing original `receipt` and normalized paid `export` references. The export source must match the receipt digest. |

## Run the offline verifier

Use a Linux operator host with Python 3.11 or later. Build the binary from
reviewed [draft PR #61 revision `bd935720da45b050b95dcba8216e3dc2980edfde`](https://github.com/stanimirivanov/release-verification/commit/bd935720da45b050b95dcba8216e3dc2980edfde)
using the Go toolchain declared in that checkout. Retain the exact source
revision and local binary digest in the independently supplied record. Set
`RV`, `EVIDENCE`, `CUSTODIAN_APPROVAL` and `OUTPUT` to the respective paths.

```sh
umask 077
scripts/verify-microcks-source-ledger.py \
  --rv "$RV" --evidence "$EVIDENCE" --approval "$CUSTODIAN_APPROVAL" --out "$OUTPUT"
```

The verifier checks custody and the underlying enrollment metadata for the whole
window before reading final reports or metering. It invokes only
`rv benchmark intake` on retained inputs. It compares two complete results
byte for byte and confirms that native intake rejects changed ledger bytes under
the original digest. It writes the resulting `intake-input.json`,
`intake-result.json` and final `verification.json` with private permissions.
Check the recorded output digest and preserve all three files. The proof records
whether the batch contains a complete natural archive with full-control costs.
Check `ownerStreamReady` for the owner stream, and review each revision's
exclusions, cost gaps and lineage in the private result. The other pair remains
in `missingStreams` until the parent ticket assembles both streams. The
holdout split, archive and census are native intake results. Keep their contents
within the authorized store.

Run the fixture replay against the same reviewed draft binary using
`RV_INTAKE_CLI="$RV" python3 -B -m unittest discover -s scripts -p 'test_microcks_source_ledger.py'`.
The fixture uses isolated local test data and a synthetic runner. Native replay
tests require the explicit draft binary path.

## Collect a fresh eligible episode if the #2446 originals are insufficient

Preserve the historical window and its documented gaps. Have the owner approve
a new prospective opening cursor, the applicable eligibility policy, and the
restricted evidence store and custodians. Continue recording every distinct
revision in source order while setup is underway. Establish the live registry
and operator, authorized protected signer and consumer route, approved paid
workflow and CI owner, reviewed worker class, and original metering source
before executing a paid control.

For the next eligible open PR revision, apply the
[reviewed Microcks enrollment procedure](benchmark-archive.md#enroll-a-reviewed-microcks-episode)
to the exact upstream builds. Verify and freeze the original enrollment while
the revision is open, including the complete required and optional population.
Retain original provider status and time proof, and close the window using the
approved cursor procedure and separate custodian record. Use equivalent fresh
starting state for both controls, preserve retries in the same enrollment, and
retain the original CI billing receipt and the attributable export. If
enrollment misses merge, keep the eligible revision and its specific gap and
continue from the retained cursor. Verify the fresh window offline before
handing the approved stream to #57.
