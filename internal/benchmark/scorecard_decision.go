package benchmark

import (
	"math/big"
	"math/rand/v2"
	"slices"
)

const (
	bootstrapSamples              = 10_000
	minimumCompleteHoldoutGroups  = 50
	minimumConfirmedHoldoutGroups = 20
	minimumIndependentPairs       = 2
)

type gainInterval struct {
	Lower float64 `json:"lower"`
	Upper float64 `json:"upper"`
}

type pairedGain struct {
	Absolute         *float64      `json:"absoluteYieldGain"`
	Relative         *float64      `json:"relativeYieldGain"`
	AbsoluteInterval *gainInterval `json:"absoluteYieldGain95PercentInterval"`
	BootstrapSamples int           `json:"bootstrapSamples"`
	FiniteSamples    int           `json:"finiteBootstrapSamples"`
}

func estimatePairedGain(groupIDs []string, argus, comparator armScore, argusGroups, comparatorGroups map[string]comparatorStats) pairedGain {
	result := pairedGain{}
	if argus.YieldPer100Minutes == nil || comparator.YieldPer100Minutes == nil {
		return result
	}
	delta := *argus.YieldPer100Minutes - *comparator.YieldPer100Minutes
	result.Absolute = &delta
	if comparator.ConfirmedExpectations > 0 {
		argusScaled := new(big.Int).Mul(big.NewInt(int64(argus.ConfirmedExpectations)), big.NewInt(comparator.PaidMilliseconds))
		comparatorScaled := new(big.Int).Mul(big.NewInt(int64(comparator.ConfirmedExpectations)), big.NewInt(argus.PaidMilliseconds))
		numerator := argusScaled.Sub(argusScaled, comparatorScaled)
		relative, _ := new(big.Rat).SetFrac(numerator, comparatorScaled).Float64()
		result.Relative = &relative
	}
	if len(groupIDs) < 2 {
		return result
	}
	// The fixed seed and sorted group IDs make reruns reproducible. Every
	// draw contributes both arms from the same complete group.
	random := rand.New(rand.NewPCG(50, 95))
	argusSeries, comparatorSeries := make([]comparatorStats, len(groupIDs)), make([]comparatorStats, len(groupIDs))
	for i, id := range groupIDs {
		argusSeries[i], comparatorSeries[i] = argusGroups[id], comparatorGroups[id]
	}
	result.BootstrapSamples = bootstrapSamples
	gains := make([]float64, 0, bootstrapSamples)
	for range bootstrapSamples {
		var argusHits, comparatorHits, argusMS, comparatorMS float64
		for range groupIDs {
			i := random.IntN(len(groupIDs))
			a, c := argusSeries[i], comparatorSeries[i]
			argusHits += float64(a.Identified)
			comparatorHits += float64(c.Identified)
			argusMS += float64(a.CostMS)
			comparatorMS += float64(c.CostMS)
		}
		a, c := benchmarkYield(argusHits, argusMS), benchmarkYield(comparatorHits, comparatorMS)
		if a != nil && c != nil {
			gains = append(gains, *a-*c)
		}
	}
	result.FiniteSamples = len(gains)
	if len(gains) == bootstrapSamples {
		slices.Sort(gains)
		// Inverse empirical CDF at the equal-tailed 2.5% and 97.5% ranks.
		result.AbsoluteInterval = &gainInterval{Lower: gains[249], Upper: gains[9749]}
	}
	return result
}

type scorecardDecision struct {
	Recommendation          string           `json:"recommendation"`
	Reasons                 []string         `json:"reasons"`
	CompleteGroups          int              `json:"completeHoldoutGroups"`
	ConfirmedGroups         int              `json:"confirmedHoldoutGroups"`
	QualifiedPairs          []string         `json:"qualifiedIndependentPairs"`
	RequiredChecksScheduled bool             `json:"requiredChecksScheduled"`
	ComparatorPairsLost     []changeConsumer `json:"comparatorDetectedPairsLost"`
}

func decideScorecard(card scorecard, rule decisionRule) scorecardDecision {
	primary := card.Caps["50"]
	result := scorecardDecision{Recommendation: rule.Otherwise, Reasons: []string{},
		CompleteGroups: primary.All.PRGroups, ConfirmedGroups: primary.All.GroupsWithFinding, QualifiedPairs: []string{}, RequiredChecksScheduled: len(card.Episodes) > 0}
	for _, p := range card.IndependentPairs {
		if primary.ByPair[p.Pair].All.PRGroups != 0 {
			result.QualifiedPairs = append(result.QualifiedPairs, p.Pair)
		}
	}
	if slices.ContainsFunc(card.Episodes, func(e scoredEpisode) bool { return len(e.EvidenceGaps) != 0 }) {
		result.Reasons = append(result.Reasons, "missing held-out evidence")
	}
	if result.CompleteGroups < minimumCompleteHoldoutGroups {
		result.Reasons = append(result.Reasons, "fewer than 50 complete held-out PR groups")
	}
	if result.ConfirmedGroups < minimumConfirmedHoldoutGroups {
		result.Reasons = append(result.Reasons, "fewer than 20 held-out PR groups with confirmed breaks")
	}
	if len(result.QualifiedPairs) < minimumIndependentPairs {
		result.Reasons = append(result.Reasons, "fewer than two owner-reviewed independent pairs with complete held-out coverage")
	}
	argus, comparator := primary.All.Arms[argusArm], primary.All.Arms[card.Comparator]
	if comparator.ConfirmedExpectations == 0 {
		result.Reasons = append(result.Reasons, "frozen comparator surfaced no confirmed findings within budget")
	}
	gain := primary.All.Gain
	if gain.Relative == nil || *gain.Relative < rule.MinimumRelativeGain {
		result.Reasons = append(result.Reasons, "relative yield gain is below 10% or unavailable")
	}
	if gain.AbsoluteInterval == nil || gain.AbsoluteInterval.Lower <= 0 {
		result.Reasons = append(result.Reasons, "paired 95% interval does not have a positive lower bound")
	}
	critical := argus.RecallByCriticality["critical"]
	if critical.Confirmed != critical.Detected {
		result.Reasons = append(result.Reasons, "Argus missed a confirmed critical break within budget")
	}
	if argus.RecallByCriticality["unknown"].Confirmed != 0 || argus.RecallByCriticality["conflicting"].Confirmed != 0 {
		result.Reasons = append(result.Reasons, "confirmed breaks have missing or conflicting owner criticality")
	}
	lost := map[changeConsumer]bool{}
	for pair := range comparator.detectedPairs {
		if !argus.detectedPairs[pair] {
			lost[pair] = true
		}
	}
	result.ComparatorPairsLost = sortedChangeConsumers(lost)
	if len(lost) > 0 {
		result.Reasons = append(result.Reasons, "Argus missed an affected change–consumer pair surfaced by the comparator")
	}
	if len(result.Reasons) == 0 {
		result.Recommendation = "advance to an independent prospective shadow trial"
	}
	return result
}
