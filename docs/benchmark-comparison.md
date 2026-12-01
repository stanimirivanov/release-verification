# M4 calibrated ranking comparison

Use the frozen natural split and private training and calibration archives. Retain the original enrollment and the reviewed decision inputs for each calibration and holdout episode. Keep the holdout control archives and paid timing exports sealed while freezing. The split records enrollment digests separately from control archive digests. Generate a fresh split from the same pinned corpus if the saved manifest predates enrollment digests. [M4 archive and split](benchmark-archive.md)

## Freeze calibration and schedules

Build `rv` with the Go version in `go.mod`. Build `predictive-decisions` and `predictive-ordered-schedule` from a reviewed Argus revision with the producer interfaces tracked in [Argus #330](https://github.com/stanimirivanov/argus/issues/330). Retain the owner training index, observations, reviewed constraints, request, exact decision output and revision. The decision command uses unlabeled target candidates. It reads completed historical controls that precede the target window. Run it against historical inputs compatible with each benchmark episode’s own feature cutoff.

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
| `scheduler` | Absolute local `executable` path for `predictive-ordered-schedule`, its `sha256` and `timeoutMilliseconds`. |
| `policies` | One reviewed decision input for each calibration and holdout episode. |
| `calibrationCosts` | One paid setup and selector overhead report for each calibration episode. |

Each policy names the `episode` ID from the split. Copy `enrollment` from the saved input of `rv benchmark archive`, retaining the PR and build pins, lineage, registration snapshot and eligible checks. Supply the `source`, `recordedAt` and shared `workerClass` from the policy review. The feature cutoff is the enrollment timestamp. An approved policy can be frozen at that timestamp. Historical controls need a completion timestamp strictly earlier than the cutoff.

- Record `changedCapabilities`, `changedOperations`, and optional directed `dependencyEdges`. A `{ "from": "consumer-capability", "to": "provider-capability" }` edge means `from` depends on `to`. Equal path lengths break ties first by estimated paired cost, then by registration identity. A registration without a capability is provider-wide.
- Key `shapes` by registration identity. Each value has an optional versioned `operation` and an `assertionClass`. An absent operation uses the registered capability. Checks without a complete group key share the unclassified group. Each round visits matching groups first, with stable group and member orders.
- Set `dependencyDecision` to `eligible` when the reviewed dependency evidence permits deterministic selection or `full-control` when broader coverage is required. Recent failure history comes only from the split’s eligible completed controls for the same provider, target and registered assertion version. Break ties by estimated paired cost, then registration identity.
- Provide `estimate.source`, `estimate.checkMilliseconds` by registration identity, `estimate.setupMilliseconds` by pinned environment, and `estimate.selectorMilliseconds`. Charge each check’s baseline, candidate and expected retries in its estimated cost. Use the same estimate, environment and worker class for all four arms. When owner decisions are available, the shared check and setup estimates must match the Argus cost evidence.
- For an available `model`, set `status` to `available` and include the reviewed `evidence` object. Set the owner target `episode`, `trainingIndexSHA256`, `trainingReplaySHA256`, `manifestSHA256`, and the `sha256` of the compact `decision` JSON without its trailing newline. Supply `history` from Argus episode IDs to eligible Release Verification history IDs, `candidateIds` from registration identities to Argus candidate IDs, and `environmentIds` from enrolled environments to Argus reviewed environment keys. Set `decision` to the unchanged `argus.dev/predictive-decisions/v1` object. Keep the independently reviewed source that links the Argus manifest and candidate IDs to the enrolled provider and consumer artifacts.
- Set `model.status` to `timeout` or `unavailable` if the Argus model could not produce a decision. A missing model records unavailability. The model arm uses the declared-dependency order when that decision is eligible. The benchmark retains full execution when Argus abstains or the reviewed dependency decision requires full control.

A cost report specifies `episode`, `workerClass`, and an immutable `source` for the paid telemetry. `setupMilliseconds` lists actual costs for every enrolled environment. `selectorMilliseconds` lists actual paid overhead under `declared-dependency`, `shape-sampling`, `recent-failure`, `argus`, and `full-control`. Use explicit zeroes for components without paid cost. The paired archive supplies paid costs per attempt. Record setup and selector overhead separately from attempt costs so each charge is counted once.

The primary cap is 50% of the median complete full-control paid cost for the cohort. Sensitivity runs use 25% and 75%, rounded down to whole milliseconds. The artifact records every schedule, the policy and corpus identities, the calibration replay and the decision rule. The strongest deterministic comparator is the arm with the highest deduplicated confirmed yield per paid runner minute at the primary cap. Ties use declared dependency, shape sampling, then recent failure.

## Replay realized costs

After retaining the freeze and its digest, open one pinned holdout archive and its paid cost report. Submit an object with `freeze`, `freezeSHA256`, `archive` and `costs`. Compute the freeze SHA-256 over the emitted compact object without its final newline.

```sh
freeze_sha=$(jq -cj '.' freeze.json | sha256sum | cut -d' ' -f1)
jq -n --arg hash "$freeze_sha" --slurpfile freeze freeze.json \
  --slurpfile archive holdout.json --slurpfile costs paid-costs.json \
  '{freeze:$freeze[0],freezeSHA256:$hash,archive:$archive[0],costs:$costs[0]}' |
  rv benchmark replay > replay.json
```

Replay advances a serial clock in paid milliseconds through the frozen order. It charges setup once per environment, counts all paired attempts and retries, and starts the clock with the selector overhead for that arm. A paired result earns within-cap credit only if its final counted attempt lands at or before the cap. The replay shows the cost of all scheduled work and required overruns. It retains full-control cost separately.

Run the archive, freeze, and replay checks with the pinned Argus scheduler.

```sh
RV_ARGUS_ORDERED_SCHEDULE=/absolute/path/to/predictive-ordered-schedule \
  go test -count=1 ./internal/benchmark
```

The fixture exercises all four arms on five complete synthetic PR groups. Its calibration median is 985 ms and its caps are 246, 492, and 738 ms. It rebuilds the split after changing a holdout finding and the paid attempt runtimes and checks that the arm schedules are identical. It verifies required prerequisites, stable orders, actual completion cutoff, required overrun, learned order, model outage, and full-control fallback.
