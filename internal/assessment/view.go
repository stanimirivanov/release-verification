package assessment

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/stanimirivanov/release-verification/internal/live"
	"github.com/stanimirivanov/release-verification/internal/registration"
	"github.com/stanimirivanov/release-verification/internal/replay"
)

type row struct {
	consumerKey                                                                                      string // groups checks for a supported revision without disclosing its identity
	Consumer, Owner, Expected, ConsumerRevision, AssertionRevision, RegistrationRevision, ReusedFrom string
	Status, Gap                                                                                      string
	Observations                                                                                     []string
	Case                                                                                             *replay.Reference `json:",omitempty"`
	Replay                                                                                           *replayReference  `json:",omitempty"`
}

func visibleRows(pop registration.Population, reports []*live.Report, pagination *paginationReplay, replayCase *caseAttachment) []row {
	rows := []row{}
	for i, item := range pop.Obligations {
		reg := item.Registration
		allows := func(field string) bool { return slices.Contains(reg.Disclosure.Fields, field) }
		if !slices.Contains(reg.Disclosure.Audience, "github:"+pop.Provider) || !allows("outcome") {
			continue
		}
		r := row{Status: "pending", consumerKey: reg.Consumer + "@" + reg.ConsumerRevision}
		if allows("consumer") {
			r.Consumer = reg.Consumer
		}
		if allows("owner") {
			r.Owner = reg.Owner
		}
		if allows("assertion") {
			r.Expected = reg.Assertion
		}
		if allows("revisions") {
			r.ConsumerRevision = reg.ConsumerRevision
			r.AssertionRevision = reg.AssertionRevision
			r.RegistrationRevision = item.Revision
		}
		if report := reports[i]; report != nil {
			if allows("revisions") && report.Request.Snapshot != pop.SnapshotRevision {
				r.ReusedFrom = report.Request.Snapshot
			}
			r.Status = report.Finding
			r.Replay = pagination.forFinding(item, report)
			r.Case = replayCase.forFinding(item, report)
			if r.Status == "unresolved" {
				r.Status = "unverified"
				r.Gap = report.Reason
				if report.Transport != "" {
					r.Gap = report.Transport
				}
			}
			for _, a := range report.Attempts {
				// Attempt identity, config, raw payloads and captures stay in the private store.
				if a.Side != "baseline" && a.Side != "candidate" {
					continue
				}
				output, ok := a.Output.(map[string]any)
				if !ok {
					continue
				}
				var fields []string
				for key, value := range output {
					if (allows("output."+key) || ((key == "itemIDs" || key == "requestedCursors") && allows(key))) && flat(value) {
						b, err := json.Marshal(value)
						if err == nil {
							fields = append(fields, key+"="+string(b))
						}
					}
				}
				sort.Strings(fields)
				if len(fields) > 0 {
					r.Observations = append(r.Observations, a.Side+": "+strings.Join(fields, ", "))
				}
			}
		}
		rows = append(rows, r)
	}
	return rows
}

func flat(value any) bool {
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			switch item.(type) {
			case string, bool, json.Number, float64, nil:
			default:
				return false
			}
		}
		return true
	case string, bool, json.Number, float64, nil:
		return true
	}
	return false
}

func surfaces(rows []row, p publication, pop registration.Population, input live.Input) (string, string) {
	// Count a consumer revision once even when several of its obligations run.
	priority := []string{"newly exposed failure", "baseline failure", "unverified", "pending", "recovered", "passed"}
	byConsumer := make(map[string]string)
	var broken []string
	for _, r := range rows {
		old, ok := byConsumer[r.consumerKey]
		if !ok || slices.Index(priority, r.Status) < slices.Index(priority, old) {
			byConsumer[r.consumerKey] = r.Status
		}
		if r.Status == "newly exposed failure" && r.Consumer != "" {
			broken = append(broken, code(r.Consumer))
		}
	}
	sort.Strings(broken)
	broken = slices.Compact(broken)
	counts := map[string]int{}
	for _, status := range byConsumer {
		counts[status]++
	}
	var totals []string
	for _, status := range []string{"newly exposed failure", "passed", "pending", "unverified", "baseline failure", "recovered"} {
		if count := counts[status]; count > 0 {
			label := status
			if status == "newly exposed failure" {
				label = "newly broken"
			}
			totals = append(totals, fmt.Sprintf("%d %s", count, label))
		}
	}
	summary := "Consumer impact unknown. No checks are disclosed for this PR audience."
	if len(pop.Obligations) == 0 {
		summary = "No registered consumers. Consumer impact unknown."
	}
	if len(totals) > 0 {
		summary = strings.Join(totals, " · ")
	}
	if len(broken) > 0 {
		summary += "\n\nNewly broken: " + strings.Join(broken, ", ")
	}
	summary += "\n\nTarget " + code(pop.Target) + " · Counts cover disclosed consumer revisions."
	summary += "\n\nAssessment " + code(p.Revision) + " · Population " + code(pop.SnapshotRevision)
	var detail strings.Builder
	fmt.Fprintf(&detail, "# Consumer impact for PR #%d\n\n%s\n\n", p.PR, summary)
	fmt.Fprintf(&detail, "Provider %s · Target %s\n\n| Live build | Source revision | Artifact SHA-256 |\n| --- | --- | --- |\n| Baseline | %s | %s |\n| Candidate | %s | %s |\n", code(pop.Provider), code(pop.Target), code(input.Base), code(input.BaselineSHA), code(input.PR.Head), code(input.CandidateSHA))
	for _, r := range rows {
		fmt.Fprintf(&detail, "\n### %s", r.Status)
		if r.Consumer != "" {
			fmt.Fprintf(&detail, " · %s", code(r.Consumer))
		}
		detail.WriteString("\n\n")
		for _, field := range [][2]string{{"Owner", r.Owner}, {"Expected", r.Expected}, {"Consumer revision", r.ConsumerRevision}, {"Assertion revision", r.AssertionRevision}, {"Registration revision", r.RegistrationRevision}, {"Evidence reused from population", r.ReusedFrom}, {"Missing evidence", r.Gap}} {
			if field[1] != "" {
				fmt.Fprintf(&detail, "- %s: %s\n", field[0], code(field[1]))
			}
		}
		if r.Case != nil {
			fmt.Fprintf(&detail, "- [Pinned replay bundle](%s) · [Consumer CI input](replay-case-reference.json)\n", r.Case.URL())
		}
		if r.Replay != nil {
			fmt.Fprintf(&detail, "- [Pinned pagination replay artifact](%s) · Bundle SHA-256 %s · [Consumer CI input](pagination-replay.json)\n", r.Replay.url(), code(r.Replay.BundleSHA))
		}
		for _, value := range r.Observations {
			fmt.Fprintf(&detail, "- Observed %s\n", code(value))
		}
	}
	detail.WriteString("\nRaw attempts and captures are restricted.\n")
	return summary, detail.String()
}

// Character references keep untrusted strings inert even in GitHub Markdown headings and lists.
func code(s string) string {
	var b strings.Builder
	b.WriteString("<code>")
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(" ./-_:=", r) {
			b.WriteRune(r)
		} else {
			fmt.Fprintf(&b, "&#%d;", r)
		}
	}
	b.WriteString("</code>")
	return b.String()
}
