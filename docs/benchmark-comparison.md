# M4 calibrated ranking comparison

Use the frozen natural split and private training and calibration archives. Retain the original enrollment and the reviewed decision inputs for each calibration and holdout episode. Keep the holdout control archives and paid timing exports sealed while freezing. The split records enrollment digests separately from control archive digests. Generate a fresh split from the same pinned corpus if the saved manifest predates enrollment digests. [M4 archive and split](benchmark-archive.md)

The [intake runbook](benchmark-intake.md#freeze-with-the-approved-policy-evidence) shows how to assemble these inputs from a split with holdout completion timestamps sealed. The [synthetic intake handoff](benchmark-intake.md#freeze-a-synthetic-intake-projection-offline) automates this path offline for the synthetic corpus.

## Freeze calibration and schedules

Build `rv` with the Go version in `go.mod`. Build `predictive-decisions` and `predictive-ordered-schedule` from a reviewed Argus revision with the producer interfaces tracked in [Argus #330](https://github.com/stanimirivanov/argus/issues/330). Retain the owner training index, observations, reviewed constraints, request, exact decision output and revision. The decision command uses unlabeled target candidates. It reads the completed historical controls that precede the target window. An explicit empty training index returns reviewed cold-start estimates and requires full control. Run it against historical inputs compatible with each benchmark episode’s own feature cutoff.

```sh
predictive-decisions -training-index index.json -constraints constraints.json \
  < argus-targets.json > argus-decisions.json
rv benchmark freeze < freeze-input.json > freeze.json
```

The `freeze-input.json` object has the following fields.

| Field | Contents |
| --- | --- |
| `split` | Saved output of `rv benchmark split`. |
| `archives` | Every pinned training and calibration archive. |
| `scheduler` | Absolute local `executable` path for `predictive-ordered-schedule`, its `sha256` and `timeoutMilliseconds`. Set `producerRevision` to the reviewed full Argus commit and pin `requestVersion` to `argus.dev/predictive-ordered-schedule-request/v1` and `responseVersion` to `argus.dev/predictive-ordered-schedule/v1`. |
| `policies` | One reviewed decision input for each calibration and holdout episode. |
| `calibrationCosts` | One paid setup and selector overhead report for each calibration episode. |

Each policy names the `episode` ID from the split. Copy `enrollment` from the saved input of `rv benchmark archive`, retaining the PR and build pins, lineage, registration snapshot and eligible checks. Supply the `source`, `recordedAt` and shared `workerClass` from the policy review. The feature cutoff is the enrollment timestamp. An approved policy can be frozen at that timestamp. Historical controls need a completion timestamp strictly earlier than the cutoff.

- Record `changedCapabilities`, `changedOperations`, and optional directed `dependencyEdges`. A `{ "from": "consumer-capability", "to": "provider-capability" }` edge means `from` depends on `to`. Equal path lengths break ties first by estimated paired cost, then by registration identity. A registration without a capability is provider-wide.
- Key `shapes` by registration identity. Each value has an optional versioned `operation` and an `assertionClass`. An absent operation uses the registered capability. Checks without a complete group key share the unclassified group. Each round visits matching groups first, with stable group and member orders.
- Set `dependencyDecision` to `eligible` when the reviewed dependency evidence permits deterministic selection or `full-control` when broader coverage is required. Recent failure history comes only from the split’s eligible completed controls for the same provider, target and registered assertion version. Break ties by estimated paired cost, then registration identity.
- Provide `estimate.source`, `estimate.checkMilliseconds` by registration identity, `estimate.setupMilliseconds` by pinned environment, and `estimate.selectorMilliseconds`. Charge each check’s baseline, candidate and expected retries in its shared paired estimate. All four arms use these check and setup estimates, the same environments and worker class. The Argus arm also divides its calibrated probabilities by these paired estimates.
- For an available `model`, set `status` to `available` and include the reviewed `evidence` object. Set `producerRevision` to the same reviewed Argus commit, `requestVersion` to `argus.dev/predictive-decisions-request/v1`, and `decision` to the unchanged `argus.dev/predictive-decisions/v1` output. Pin its owner target `episode`, `requestSHA256`, `constraintsSHA256`, `trainingIndexSHA256`, `trainingReplaySHA256`, `manifestSHA256`, and `sha256` of the compact decision JSON without its trailing newline. Keep the independently reviewed source that links the Argus manifest and candidate IDs to the enrolled provider and consumer artifacts.
- Supply `candidateIds` from registration identities to Argus candidate IDs and `environmentIds` from enrolled environments to reviewed Argus environment keys. The reviewed `additionalCheckMilliseconds` map has a nonnegative amount for every registration. For example, an Argus one-test estimate of 100 ms and 100 ms of other expected paired work must equal the shared 200 ms check estimate. Record the projection under the reviewed pre-cutoff policy source and keep setup as a separate charge that matches the Argus environment estimate.
- Key `history` by Argus training episode ID. Each value carries the reviewed Release Verification `episode`, `archiveSHA256` and `observations` map from every Argus observation SHA-256 to its group coordinates digest. The owner replay must cover exactly the eligible history in the frozen split. Verify each owner observation against the pinned archive and stable pull request, base, head, and cutoff. When the pre-cutoff history changes, use a separate owner decision invocation for that history. Send an explicit empty history object for cold start.
- Set `model.status` to `timeout` or `unavailable` if the Argus model could not produce a decision. A missing model records unavailability. The model arm uses the declared-dependency order when that decision is eligible. The benchmark retains full execution when Argus abstains or the reviewed dependency decision requires full control.

A cost report specifies `episode`, `workerClass`, and an immutable `source` for the paid telemetry. `setupMilliseconds` lists actual costs for every enrolled environment. `selectorMilliseconds` lists actual paid overhead under `declared-dependency`, `shape-sampling`, `recent-failure`, `argus`, and `full-control`. Use explicit zeroes for components without paid cost. The paired archive supplies paid costs per attempt. Record setup and selector overhead separately from attempt costs so each charge is counted once.

The primary cap is 50% of the median complete full-control paid cost for the cohort. Sensitivity runs use 25% and 75%, rounded down to whole milliseconds. With a sealed holdout split, every control used for common calibration must complete strictly before the earliest scheduled holdout enrollment. The artifact retains the scheduler executable digest and producer revision and interface, every schedule with its supplied order, the policy and corpus identities, the calibration replay and the decision rule. The strongest deterministic comparator is the arm with the highest deduplicated confirmed yield per paid runner minute at the primary cap. Ties use declared dependency, shape sampling, then recent failure.

## Prepare a synthetic Argus decision policy

Run `rv benchmark decision-policy` on Linux for one calibration or holdout episode in the sealed synthetic intake projection. Use the reviewed [`predictive-decisions` contract](https://github.com/stanimirivanov/argus/blob/34c87e39e546a3d5a6718b17862bae36c4f33878/docs/integrations/predictive-benchmark.md#decision-evidence) for the unlabeled request, training index, observations, and constraints. The adapter checks the enrollment and stages only the indexed prior controls covered by the reviewed history. Holdout archives and paid runtimes stay outside this step.

The fixture's review record has these fields.

| Field | Contents |
| --- | --- |
| `policy` | Reviewed policy for the target Release Verification episode, including estimates and dependency decision. The sealed projection supplies enrollment and the adapter supplies `model`. |
| `argusEpisode`, `sourcePullKey`, `manifestSHA256` | Reviewed Argus identities for the target request and constraints, bound to the policy's enrolled change. |
| `history` | Reviewed Argus training episode to Release Verification archive and observation crosswalk, using the existing model-evidence format. |
| `candidateIds`, `environmentIds`, `additionalCheckMilliseconds` | Reviewed crosswalk and paired cost projection described above. |

Build both binaries from a clean checkout of [reviewed Argus revision `34c87e39e546a3d5a6718b17862bae36c4f33878`](https://github.com/stanimirivanov/argus/commit/34c87e39e546a3d5a6718b17862bae36c4f33878). Set `RV` to the Release Verification binary and `RV_ARGUS_PREDICTIVE_DECISIONS` and `RV_ARGUS_ORDERED_SCHEDULE` to the absolute paths of the Argus binaries.

```sh
set -eu
argus_checkout=/absolute/path/to/reviewed-argus
(
  cd "$argus_checkout"
  test "$(git rev-parse HEAD)" = "34c87e39e546a3d5a6718b17862bae36c4f33878"
  test -z "$(git status --porcelain)"
  CGO_ENABLED=0 GOTOOLCHAIN=go1.26.11 go build -mod=readonly -buildvcs=true -trimpath \
    -o "$RV_ARGUS_PREDICTIVE_DECISIONS" ./cmd/predictive-decisions
  CGO_ENABLED=0 GOTOOLCHAIN=go1.26.11 go build -mod=readonly -buildvcs=true -trimpath \
    -o "$RV_ARGUS_ORDERED_SCHEDULE" ./cmd/predictive-ordered-schedule
)
"$RV" benchmark decision-policy --projection freeze-evidence.json \
  --review decision-review.json --request argus-target.json \
  --training-index training/index.json --constraints constraints.json \
  --predictive-decisions "$RV_ARGUS_PREDICTIVE_DECISIONS" \
  --executable-sha256 "$(sha256sum "$RV_ARGUS_PREDICTIVE_DECISIONS" | cut -d ' ' -f1)" \
  --out decision-run
```

The result directory retains `request.json`, the unmodified `decision.json`, the pinned executable digest, and exact copies of the constraints, training index, and indexed observations. `policy.json` is the single reviewed policy for the selected episode with its Argus model evidence and provenance pins. Use the batch command below to prepare the complete policy array for a sealed projection.

Run the synthetic verification from the Release Verification root. It uses both pinned binaries, compares the retained decision against a direct Argus execution, and verifies that the generated policy reaches native freeze and scorecard. It also checks cutoff and crosswalk failures.

```sh
RV_ARGUS_PREDICTIVE_DECISIONS="$RV_ARGUS_PREDICTIVE_DECISIONS" \
RV_ARGUS_ORDERED_SCHEDULE="$RV_ARGUS_ORDERED_SCHEDULE" \
  go test -count=1 ./internal/benchmark \
  -run '^TestBenchmark(BuildsSyntheticArgusDecisionPolicy|RejectsLateArgusDecisionHistory|RejectsMismatchedArgusDecisionPolicy|RejectsUnsealedArgusDecisionInputs|RejectsUnpinnedArgusDecisions)$'
```

## Prepare synthetic decision policies in a batch

Use `rv benchmark decision-policy-batch` on Linux with the sealed synthetic intake projection and the pinned `predictive-decisions` binary. The manifest is a JSON array with one record per scheduled calibration or holdout episode. Each record supplies `review`, `request`, `trainingIndex`, and `constraints` paths for the same inputs as the single-episode adapter. Paths may be absolute or relative to the manifest directory. The reviewed policy's `episode` identifies the target. Each separate Argus invocation uses the target's own cutoff and exact eligible history from the projection. Keep held-out outcomes and paid runtimes outside this step.

```sh
"$RV" benchmark decision-policy-batch --projection freeze-evidence.json \
  --manifest decision-inputs.json \
  --predictive-decisions "$RV_ARGUS_PREDICTIVE_DECISIONS" \
  --executable-sha256 "$(sha256sum "$RV_ARGUS_PREDICTIVE_DECISIONS" | cut -d ' ' -f1)" \
  --out decision-batch
"$RV" benchmark freeze-intake --projection freeze-evidence.json \
  --policies decision-batch/policies.json --scheduler scheduler.json --out freeze-run
```

Use the [synthetic intake freeze instructions](benchmark-intake.md#freeze-a-synthetic-intake-projection-offline) for the pinned scheduler declaration. The batch publishes `policies.json` in projection order and retains the individual adapter artifacts in `episodes/1`, `episodes/2`, and so on in the same order. Each directory's `policy.json` names the episode. Publication requires a new output directory and succeeds only when every episode has a valid policy. The generated array preserves the embedded decisions for freeze.

From the Release Verification root, use the same two reviewed Argus binaries as the single-episode verification. The tests compare each policy and its evidence against individual runs, freeze the batch with the pinned scheduler, and check that invalid manifests and a mismatched history prevent publication. The [pinned Argus CI check](#run-the-pinned-argus-ci-check-locally) also runs both batch tests and requires all five rejection subtests.

```sh
RV_ARGUS_PREDICTIVE_DECISIONS="$RV_ARGUS_PREDICTIVE_DECISIONS" \
RV_ARGUS_ORDERED_SCHEDULE="$RV_ARGUS_ORDERED_SCHEDULE" \
  go test -count=1 ./internal/benchmark \
  -run '^TestBenchmark(BuildsSyntheticDecisionPolicyBatch|RejectsInvalidDecisionPolicyBatch)$'
```

## Replay realized costs

After retaining the freeze and its digest, open one pinned holdout archive and its paid cost report. Submit an object with `freeze`, `freezeSHA256`, `archive` and `costs`. Compute the freeze SHA-256 over the emitted compact object without its final newline.

```sh
freeze_sha=$(jq -cj '.' freeze.json | sha256sum | cut -d' ' -f1)
jq -n --arg hash "$freeze_sha" --slurpfile freeze freeze.json \
  --slurpfile archive holdout.json --slurpfile costs paid-costs.json \
  '{freeze:$freeze[0],freezeSHA256:$hash,archive:$archive[0],costs:$costs[0]}' |
  rv benchmark replay > replay.json
```

Replay advances a serial clock in paid milliseconds through the frozen order. It charges setup once per environment, counts all paired attempts and retries, and starts the clock with the selector overhead for that arm. A paired result earns within-cap credit only if its final counted attempt lands at or before the cap. The replay shows the cost of all scheduled work and required overruns. It retains full-control cost separately. When no checks are mandatory, selector overhead can put the run over budget without recording a required-check overrun.

Run the archive, freeze, and replay checks with the pinned Argus scheduler.

```sh
RV_ARGUS_ORDERED_SCHEDULE=/absolute/path/to/predictive-ordered-schedule \
  go test -count=1 ./internal/benchmark
```

The fixture exercises all four arms on five complete synthetic PR groups. Its calibration median is 985 ms and its caps are 246, 492, and 738 ms. It rebuilds the split after changing a holdout finding and the paid attempt runtimes and checks that the arm schedules are identical. It verifies required prerequisites, stable orders, actual completion cutoff, required overrun, a 100 ms + 100 ms paired projection in every arm, learned order, model outage, and full-control fallback.

## Score a synthetic freeze offline

Use the outputs of [the synthetic intake-to-freeze handoff](benchmark-intake.md#freeze-a-synthetic-intake-projection-offline) and the original sealed split from the same intake projection. Keep the freeze digest file separately from the freeze artifact and use the retained digest when scoring. Use the [post-freeze extractor](benchmark-intake.md#extract-synthetic-holdout-evidence-after-freeze) to prepare the holdout inputs from a private synthetic intake result.

| File | Contents |
| --- | --- |
| `freeze.json` | Native freeze output. |
| `freeze.sha256` | The separately retained lowercase SHA-256 from the freeze handoff. |
| `split.json` | The original `split` object from the sealed intake projection. |
| `holdout-archives.json` | A JSON array of synthetic held-out paired-control archives. |
| `holdout-costs.json` | A JSON array of synthetic held-out paid-cost reports. |
| `independent-pairs.json` | A JSON array of synthetic pair-review records with `pair` and `source` fields. |

Build `rv` from this checkout and run the handoff with local synthetic files.

```sh
set -eu
umask 077
go build -o ./rv ./cmd/rv
./rv benchmark scorecard-offline \
  --freeze freeze-run/freeze.json --freeze-sha256 retained/freeze.sha256 \
  --split split.json --archives holdout-archives.json --costs holdout-costs.json \
  --independent-pairs independent-pairs.json > scorecard.json
```

The handoff uses the native scorecard to check the retained digest and evidence pins, replay frozen schedules, and write the report to stdout. Use an empty array when no archives, costs, or reviews are available. The scorecard reports missing evidence and applies the same advancement gate. Scoring uses retained files and needs no scheduler or provider process.

Run the fixture on Linux to reproduce the handoff from two synthetic pairs, compare both runs byte for byte with the native scorecard, and verify the evidence rejection and incomplete-report cases. The fixture defaults to a local scheduler test double for the freeze step.

```sh
go test -count=1 ./internal/benchmark \
  -run '^(TestBenchmarkScoresSyntheticFreezeOffline|TestBenchmarkRejectsMismatchedOfflineScorecardEvidence|TestBenchmarkReportsIncompleteOfflineScorecardEvidence)$'
```

### Run the pinned Argus CI check locally

The **Synthetic intake-to-scorecard** CI job builds the reviewed Argus decision and scheduling commands. To repeat the job on Linux, use a clean checkout of [Argus revision `34c87e39e546a3d5a6718b17862bae36c4f33878`](https://github.com/stanimirivanov/argus/commit/34c87e39e546a3d5a6718b17862bae36c4f33878) and run these commands from the Release Verification root. Both builds use the Go version declared by that Argus revision. The check runs under the Go version declared by Release Verification.

```sh
set -eu
argus_checkout=/absolute/path/to/reviewed-argus
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
(
  cd "$argus_checkout"
  test "$(git rev-parse HEAD)" = "34c87e39e546a3d5a6718b17862bae36c4f33878"
  CGO_ENABLED=0 GOTOOLCHAIN=go1.26.11 go build -mod=readonly -buildvcs=true \
    -trimpath -o "$work/" ./cmd/predictive-ordered-schedule ./cmd/predictive-decisions
)
CGO_ENABLED=0 GOTOOLCHAIN=go1.27.4 python3 -B scripts/check-synthetic-scorecard.py \
  "$work/predictive-ordered-schedule" "$work/predictive-decisions"
```

The check verifies both executables' build information and passes their paths to the fixtures. The freeze and decision policy adapter check the binaries' SHA-256 digests. Test execution uses local synthetic evidence and starts no live providers or paid runs. Live acceptance remains open in #62, and the #51 adoption decision awaits the held-out gate. [Live acceptance](https://github.com/stanimirivanov/release-verification/issues/62), [Adoption decision](https://github.com/stanimirivanov/release-verification/issues/51).

`TestBenchmarkRehearsesSyntheticIntakeToScorecard` runs native intake twice with the same two-pair fixture. Each run passes the extracted projection unchanged to `decision-policy-batch` and `freeze-intake`, keeping held-out outcomes and their paid runtimes in the private intake result. After freeze, `extract-holdout` uses that same intake result, the original sealed split, the freeze and its separately retained digest. `scorecard-offline` consumes the extracted files directly. The test compares the scorecards byte for byte and requires one complete held-out group with a confirmed finding for each independently reviewed pair, Perfeng → Argus and Microcks → Release Verification. `mismatched_freeze_digest` and `mismatched_sealed_split` both require rejection at holdout extraction without publishing holdout evidence or emitting a scorecard.

`TestBenchmarkScorecardAdvancesOnlyWhenComparatorConsumersArePreserved` uses the reviewed Argus scheduler for a synthetic scorecard with 50 held-out PR groups. It verifies the paired confidence interval, advancement when all criteria pass, and retention of deterministic selection when Argus misses a comparator-detected change–consumer pair or held-out evidence is incomplete.

`TestBenchmarkFreezesCalibratedCapsAndOrdersWithoutHoldoutControls` uses the reviewed Argus scheduler to freeze calibrated caps and arm orders. Changing held-out outcomes and paid runtimes changes the pinned corpus while preserving the frozen schedules. The fixture checks that a sealed split rejects calibration completed at or after the earliest holdout enrollment. It also checks replay and scorecard paid-cost handling, including the nested `scorecard/paid_costs` group and its 12 cases.

The standalone offline scorecard tests compare their output with direct native scoring. The decision policy tests feed a pinned Argus decision through native freeze and scorecard, exercise rejected evidence, and check the subprocess output limit.

The same command runs `TestBenchmarkScoresCalibratedArgusRanking`. Its first held-out episode has 24 completed prior controls, which give Argus 21 calibration examples across three checks. At the 75% cap of 232 ms, the required check and higher-risk optional check fit in 210 ms. Both optional checks fail in the held-out control, and replay credits the higher-risk finding within budget.

The batch tests compare retained policies and evidence with individual runs and pass the batch to native freeze. The verifier requires both batch tests and each rejection subtest (`empty`, `missing`, `duplicate`, `unrelated`, and `swapped_history`).

The holdout extraction tests compare the extracted scorecard with manual assembly and verify that missing paid costs stay visible. The verifier requires all four extraction tests and each of the ten subtests for bad pins or conflicting evidence. [Holdout extraction](benchmark-intake.md#extract-synthetic-holdout-evidence-after-freeze)

The freeze-projection extractor tests verify that extraction preserves the original projection bytes, raw number tokens, and archive digests. They feed the extracted projection directly to batch policy preparation and native freeze. The verifier requires all three extractor tests and each of the ten rejection subtests. [Freeze-projection extraction](benchmark-intake.md#extract-the-freeze-projection)

The offline `freeze-intake` handoff tests use the reviewed Argus scheduler on Linux to reproduce the native freeze bytes and digest and verify that both files are identical on repeat. All four unavailable destination cases must fail before scheduling, with the existing directory untouched. All 18 unsealed evidence and policy join cases must fail before scheduling and leave the output unpublished.

The verifier requires all eight native intake tests and the seven independently closed ledger subtests. They cover consecutive intake across both pairs, incomplete paid overhead, lineage through missing enrollments and policy exclusions, original enrollment reuse for the same build pair, and scorecard telemetry coverage. The sealed freeze projection test uses the reviewed scheduler on Linux. It checks that holdout timings and outcomes stay private, that history respects each enrollment cutoff, and that scoring reconciles the sealed split after freeze.

The paid-cost import tests cover receipt provenance, measured zero, missing and unknown charges, split eligibility, ambiguous attribution, and refusal to overwrite prior charges. The verifier requires all six import tests, the three full-control overhead subtests, and the 13 invalid attribution subtests.

The archive reconciliation test distinguishes confirmed failures from contradictions and incomplete controls across the full eligible population. The split test keeps linked PR revisions together and admits only controls completed before the enrollment cutoff. A direct freeze test checks that native freeze rejects a holdout archive.

The verifier requires explicit passes for all 42 tests and 98 subtests, with zero skips.

Run `python3 -B scripts/test_synthetic_scorecard_ci.py` to verify the CI check's failure paths, including a missing binary, a failed Go invocation, an explicit skip, and a missing expected result. The guard tests check missing results for the freeze calibration test and all 16 of its subtests. They also check an explicit skip of `scorecard/paid_costs/missing_selector`. For the offline handoff, the guard tests check missing results for all three tests and all 22 subtests, and explicit skips for the positive handoff test and cases in both rejection groups. For native intake, they check missing results for all eight tests and seven ledger subtests, and explicit skips for the two-pair batch and `missing_ledger`. For paid-cost import, they check every missing result and explicit skips of the paid attempt and overhead evidence test and the `multiple_lines_for_one_attempt` attribution subtest with a successful Go exit. They also check skipped and missing results for each archive, split, and direct freeze test.

Before leaving the shell used for the pinned Argus build, run the strict check again with the lineage split test filtered out.

```sh
GOFLAGS='-skip=^TestSplitKeepsLineageTogetherAndReleasesOnlyEarlierControls$' \
  CGO_ENABLED=0 GOTOOLCHAIN=go1.27.4 python3 -B scripts/check-synthetic-scorecard.py \
  "$work/predictive-ordered-schedule" "$work/predictive-decisions"
```

Go completes successfully. The verifier exits with an error and reports `expected tests did not pass: TestSplitKeepsLineageTogetherAndReleasesOnlyEarlierControls`.

## Regenerate the held-out scorecard

Retain the freeze and its independently recorded digest, the matching split,
the held-out paired-control archives and the paid setup and selector exports.
Run the scorecard in the restricted owner-review location used for the archive.
The report includes consumer identities and assertion labels.

Supply the same `freeze` and `freezeSHA256` used for replay, and the original
`split`. Submit the held-out archives in `archives` and their paid cost reports
in `costs`. For `independentPairs`, record each owner-reviewed independent pair
as `{"pair":"owner/provider → owner/consumer","source":"<immutable review reference>"}`.
Use the lowercase pair names in the split. The review should justify the
pairs' independence. Record it before scoring.

```sh
jq -n --arg hash "$freeze_sha" --slurpfile freeze freeze.json \
  --slurpfile split split.json --slurpfile archive holdout.json \
  --slurpfile costs paid-costs.json --slurpfile pairs independent-pairs.json \
  '{freeze:$freeze[0],freezeSHA256:$hash,split:$split[0],archives:$archive,costs:$costs,independentPairs:$pairs[0]}' |
  rv benchmark scorecard > scorecard.json
```

With multiple held-out episodes, give `--slurpfile` a stream of JSON documents
for each evidence type. The command verifies the freeze, split, enrollment and
archive pins and checks that every retained schedule covers the required checks
and prerequisites. A missing archive, missing cost report, or omitted or null
setup or selector amount leaves the whole PR group out of scoring and blocks
advancement. An explicit zero is a measured cost. The report lists each episode's
evidence gaps and the excluded split groups. The `unassessableChangeConsumers`
list records affected pairs confirmed by verified controls in incomplete holdout
groups, including controls from complete sibling episodes. Every scored view uses
complete PR groups. The report retains outcome labels, per-attempt payments,
paid setup and selector costs, and replayed completion times alongside the
artifact digests. Keep the original artifacts to review the inputs and frozen
schedules.

Each of the 25%, 50%, and 75% caps reports all scored episodes and a common
optional-headroom view. An episode has optional headroom when it has an
eligible check outside the required prerequisite closure and its frozen
estimated selector, setup and mandatory work costs leave time under that cap.
Both views also appear for each provider–consumer pair. An episode serving
multiple pairs contributes its full paid cost to each of those pair views.
Those costs overlap across pairs.

The yield numerator counts a confirmed expectation once per provider PR
revision, consumer, assertion revision and assertion. The denominator includes
all paid scheduled work, including overruns and fallback. First-finding times
are the earliest within-cap paired completions for each change. A change and
consumer count as missed when the full controls confirm at least one affected
expectation for that consumer and the policy detects none within the cap.
Recall also shows partially covered pairs by tracking individual expectations.
Review criticality in the pinned enrollment before collecting controls. Missing
or conflicting criticality on a confirmed expectation blocks advancement.

The absolute yield-gain intervals use 10,000 paired bootstrap draws with
replacement from whole PR lineage groups. The draws use Go's PCG with fixed
seed words 50 and 95 and visit the group IDs in lexicographic order. Each draw
recalculates the ratio of confirmed findings to aggregate paid time for both
arms. The 95% interval uses the 250th and 9,750th ordered differences. The
interval is unavailable below two groups or when a draw has zero paid time for
either arm.

The decision uses the all-episode 50% result and the frozen calibration
comparator. Advancement requires at least 50 complete held-out PR groups,
20 with confirmed breaks, and complete held-out coverage for at least two
owner-reviewed independent pairs. It also requires a measured comparator
finding, at least 10% relative yield gain, a positive absolute gain interval
lower bound, retained required coverage, within-cap detection of every
confirmed critical break, and preservation of every affected change–consumer
pair the comparator detected. The recommendation concerns an independent
prospective shadow trial. Current CI selection remains authoritative.
