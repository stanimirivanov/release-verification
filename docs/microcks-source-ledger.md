# Verify a Microcks source ledger

A Microcks → Release Verification ledger can enter live intake after the
custodian checks it against the original provider window and authorized evidence.
The offline verifier binds the closed ledger and restricted evidence index to
the custodian's separately recorded approval, reconciles the original records,
and runs the reviewed native intake twice. It publishes the private result and
replay record together for the owner.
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
| `evidence-index.json` | Include `version: 1`, the same bounds, `sourceEvents` and file references `sourceExport`, `openingCursor`, `closingCursor`, `closingEvent` (final original source event or null if there are no events), `ciPolicy`, `independenceReview` and `workflowReview`. The opening cursor contains `after` (predecessor ledger ordinal) and `cursor` (original source token). The closing cursor contains `through` (last included ledger ordinal), `cursor` (original source token) and `event` (final source event digest or null). Set `workflow` and `workerClass` to the approved values for this window. Include one `revisions` entry for every ledger ordinal. |
| Separate custodian approval | Include `version: 1`, `evidenceKind: "owner"`, `pair: "microcks/microcks → stanimirivanov/release-verification"`, the named `authority`, `decision: "approved"`, `closedAt`, `outcomesReleasedAt`, `ledgerSHA256`, `evidenceIndexSHA256`, and `reviewedIntake` containing the reviewed source `revision` and executable `sha256`. Use RFC 3339 timestamps. Use `evidenceKind: "synthetic"` for fixtures. |

### Source export and original decisions

The original JSON export contains the provider, opening and closing cursor
tokens, and an ordered array of exact event digests or JSON event objects. The
default source fields are `provider`, `after`, `through` and `events`. Event
records use `cursor`, `observedAt` and PR coordinates `number`, `base` and
`head`. Base and head can be SHAs or GitHub branch objects with `sha`. For
original provider envelopes, use `sourceMapping` in the approved evidence index.
Each mapping is an array of JSON field names. The keys `provider`, `opening`,
`closing` and `events` select fields from the export. The keys `cursor` and
`revision` select the event cursor and the nested PR coordinates from each
original event. Keep the native export in its original form. The custodian
verifies the export's provenance and consecutive coverage at the source.

Keep one `sourceEvents` entry per original event, in export order. Each has an
`event` reference and a reviewed `kind`. A `revision` includes the matching
ledger `sequence`. A `retry` includes its earlier ledger `sequence` and the
retry's original paired `buildReceipt`, whose image digests must match that
revision. An `other` event includes a specific reviewed `reason` for leaving
it outside the ledger. The last event determines the closing cursor even when
the event adds no ledger row.

When an original event lacks `observedAt`, index its original time record as
`eventTime`. It contains `event` (the digest of those exact provider bytes),
`record` (a reference to the original timestamped record), and optional
`observedAtPath` (an array of field names, default `["observedAt"]`). The
custodian verifies that the timestamp records the observation of that original
event. Use the same structure as `mergeEvidenceTime` for a provider status
projection that lacks its own observation timestamp.

For each evidence-index revision, record `sequence`, `eligibility` and
`linkedPullRequests` (an empty array if none are known). Index the original
`event`, `eligibilityDecision` and `lineageReview`. Both review records identify
the `provider`, `sequence`, `pullRequest`, `base`, `event` digest and
`reviewedAt` timestamp. The eligibility decision also records the `ciPolicy`
digest, `eligibility` and the exclusion `reason` when applicable. The lineage
review records `linkedPullRequests`. If the ledger has a `buildReceipt`, index
that exact paired receipt as well. If the revision was excluded or lacks timely
enrollment, record the specific `reason` and omit `enrollment`.

### Export a synthetic source window

Use the adapter on a closed set of local synthetic deliveries. On Linux with
Python 3.11 or later and filesystem support for `renameat2` with
`RENAME_NOREPLACE`, give it the input manifest and a new output directory
under an existing parent.

```sh
scripts/export-microcks-source-ledger.py --input "$SOURCE_INPUT" --out "$SOURCE_EXPORT"
```

The manifest has `version: 1`, `evidenceKind: "synthetic"`, and the following
fields. Each reference has `path` relative to the manifest's directory and
`sha256` for the exact file bytes as described above.

| Field | Synthetic input |
| --- | --- |
| `openingCursor` | Reference to a JSON record with `position` (the last source position before the window), `after` (the last ledger ordinal before the window), and the original `cursor` token. |
| `closingCursor` | Reference to a JSON record with `position` (the inclusive final source position), `through` (the inclusive final ledger ordinal), `cursor` and `event` identifying the final delivery, and the RFC 3339 `closedAt`. An empty window uses the opening position, ordinal and cursor with `event: null`. |
| `ciPolicy` | Reference to the original synthetic CI policy. |
| `events` | One entry per delivery in source position order. Each has an `event` reference to the original JSON object with `position`, `cursor` and RFC 3339 `observedAt`. Materialized PR records also have `number`, `base` and `head` in the formats above and may include `capability`. |

Positions and ledger ordinals are separate nonnegative integers. Event
positions start one after the opening position. Observation times must be
nondecreasing through closure and event cursor tokens must be unique. Tokens
are nonempty strings or nonnegative integers, with null also allowed as the
opening token and as the closing token for an empty window.

- For the first occurrence of a PR revision and build pair, include `mode`
  (`historical` or `prospective`), `eligibilityDecision` and `lineageReview`
  references in the original decision formats above. Their `sequence` is the
  ledger ordinal for this distinct row. Each entry in `linkedPullRequests`
  has only an `owner/repo` `provider` and a positive PR `number`. Provide
  `buildReceipt` when available. Its `baseline` and `candidate` objects each
  have `side`, the exact git `revision`, and the `ociManifest` digest. An
  eligible revision without a receipt requires `unavailableEnrollmentReason`.
  For an eligible revision with a receipt, supply that reason if enrollment
  is unavailable, or attach the enrollment when assembling the replay.
- For an exact-build retry, supply the original `event` and `buildReceipt`.
  The adapter matches the PR number, base, head and both image digests to an
  earlier ledger row and retains the retry receipt's own bytes.
- For a delivery outside the ledger, supply the original `event` and a
  specific reviewed `otherReason`. It counts toward the source window and can
  be the closing event.

The adapter publishes `source-export.json` with the ordered event digests,
`closed-ledger.json` with the distinct revisions, `evidence-index.json` with
the source references, and the exact retained bytes under `source-records/`
named by their hexadecimal digests.
The same input produces the same file bytes. A missing position, mismatched
cursor, or invalid source record exits with status 1 and leaves the new output
unpublished. The diagnostic names the first missing position and where it was
detected.

### Assemble a synthetic evidence bundle

Keep the source export and independently prepared synthetic evidence in local
storage. Build the [reviewed #61 CLI](#run-the-offline-verifier) and record its
executable digest from your reviewed build. Set `SYNTHETIC_EVIDENCE_INPUT` to
the attachment manifest and `EVIDENCE` to a new directory outside the source
export, under an existing private parent.

```sh
umask 077
scripts/assemble-microcks-evidence-bundle.py \
  --source "$SOURCE_EXPORT" --input "$SYNTHETIC_EVIDENCE_INPUT" \
  --rv "$RV" --out "$EVIDENCE"
```

The version 1 input manifest uses `evidenceKind: "synthetic"` and the fields
below. Each attached file reference uses the path relative to the manifest's
directory and the SHA-256 digest of the original bytes.

| Field | Synthetic assembly input |
| --- | --- |
| `source` | `ledgerSHA256` and `evidenceIndexSHA256` of the exact `closed-ledger.json` and `evidence-index.json` from the source export. |
| `reviewedIntake` | `revision` of the reviewed #61 CLI and `sha256` of the local executable. |
| `independenceReview`, `workflowReview` | References to the separately prepared synthetic pair and workflow review records. |
| `workflow`, `workerClass` | The workflow revision and worker class from the reviewed fixture evidence. A supplied paid export must match both. |
| `revisions` | An array of attachments. Each entry has the source `sequence` and the original `event` digest plus one `enrollment` or `reason` field. Use the enrollment fields below. Use a reason if the original enrollment is unavailable and the source index has no reason. Omit attachments for policy exclusions and eligible rows with a retained gap reason. |

When controls are unavailable, list the retained reports or use an empty
`reports` array. Include `completion` only with the original matching completion
record. Omit `paid` when billing evidence is unavailable. Use the native paid
export field names exactly, including their capitalization. The native intake
keeps the existing exclusions and cost gaps for incomplete episodes.

Assembly preserves `closed-ledger.json` and the source records byte for byte.
It retains the original index as `source-evidence-index.json`, with its
digest in the final index's `sourceEvidenceIndex` reference. New references
point to the original evidence bytes under `evidence-records/`, named by
their hexadecimal digests. The final index keeps source order, source gap
reasons, and policy exclusions. Identical inputs produce identical output
bytes. The assembler reconciles source and enrollment evidence and checks
report and paid export identity with the pinned intake CLI in a private
staging directory. Invalid or conflicting attachments fail before publication.

Have the synthetic fixture custodian record the closed ledger digest and the
**final** `evidence-index.json` digest in the separate synthetic approval.
The verifier requires synthetic approval for an index with `sourceEvidenceIndex`
and checks the digest of the original source index. Source approval and live
acceptance are handled under issue #62.

### Enrollment and final reports

Use these `enrollment` fields for an original enrolled revision.


| Fields | Retained inputs |
| --- | --- |
| `frozen`, `enrollmentReview`, `discovery` | The original outcome-free archive input, owner eligibility approval with the exact `approvedSHA256` of the frozen bytes, and original trusted discovery response. The #2446 workflow retained the unprefixed approved digest in `identity.json`. |
| `baselineBuildReceipt`, `candidateBuildReceipt` | Exact side receipts carrying `side`, `revision` and prefixed `ociManifest`. The original paired receipt has `baseline` and `candidate` objects matching those receipts. |
| `mergeEvidence`, `mergedAt` or `observedOpenAt` | Original provider status with `number`, exact `base` and `head` (or GitHub branch objects with `sha`), `state` and `merged`. A merged record includes `mergedAt` or `merged_at`. An open record includes its original `observedAt` or a separate `mergeEvidenceTime` proving that the exact PR remained open at or after enrollment. Index the matching time. Recover the original time evidence for the pre-setup or launch #2446 projection. |
| `runnerBuildReceipt`, `runnerReview`, `registrations`, `files` | Index the original runner build receipt. The approved runner review records `runner` (registered route), `runnerSHA256` (the executable hash), `buildReceipt` (original receipt digest), and `frozenSHA256`. Match the executable hash to the verified original workflow or reviewed build reproduction. The #2446 `runner-build.txt` carries Go build metadata. If the original or reproduced executable is available, index it as `runnerBinary`. Each signed registration entry has references to the original `document`, detached `signature` and `publicationReceipt`. The custodian verifies the protected signer and registry acknowledgment. Index the frozen seed and environment files in `files`. |
| `reports`, `completion`, `paid` | An array of available final `rv live` reports, one per check, in the order of the original completed enrollment's observations. When the original records completion, provide `completion.record` referencing the original `enrollment.json` and `completion.at` matching its RFC 3339 `completedAt`. The verifier reconciles the entire original enrollment with the frozen metadata and original reports. When costs are available, provide `paid` containing original `receipt` and normalized paid `export` references. The export source must match the receipt digest. |

## Run the offline verifier

Use a Linux operator host with Python 3.11 or later and filesystem support for
`renameat2` with `RENAME_NOREPLACE`. Use a private output parent directory. Build the binary from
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
the original digest. It stages `intake-input.json`, `intake-result.json` and
`verification.json` in a private sibling directory, then publishes them
together at the specified new path with private permissions.
Check the recorded output digest and preserve all three files. The proof records
whether the batch contains a complete natural archive with full-control costs.
Check `ownerStreamReady` for the owner stream, and review each revision's
exclusions, cost gaps and lineage in the private result. The other pair remains
in `missingStreams` until the parent ticket assembles both streams. The
holdout split, archive and census are native intake results. Keep their contents
within the authorized store.

The Catalog provider conformance workflow builds the reviewed #61 CLI in a
separate checkout and runs the full synthetic Microcks ledger suite. To run
the same check locally, use the reviewed binary and run:

```sh
RV_INTAKE_CLI="$RV" python3 -B scripts/test_microcks_source_ledger.py
```

This entry point fails if the binary is missing or any test is skipped. It
uses isolated synthetic data and a synthetic runner. Owner-stream acceptance
still requires the restricted originals and custodian approval.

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
