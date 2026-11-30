package pilot

import "testing"

func TestClassifyImpact(t *testing.T) {
	pass := &ConsumerOutput{ItemIDs: []string{"B"}, RequestedCursors: []string{""}}
	fail := &ConsumerOutput{ItemIDs: []string{}, RequestedCursors: []string{""}}
	for _, tc := range []struct {
		name                string
		baseline, candidate *ConsumerOutput
		want                string
	}{
		{"stable", pass, pass, "passed"},
		{"regression", pass, fail, "newly exposed failure"},
		{"existing", fail, fail, "baseline failure"},
		{"recovery", fail, pass, "recovered"},
		{"missing baseline", nil, fail, "incomplete"},
		{"crashed candidate", pass, nil, "incomplete"},
		{"empty output", pass, &ConsumerOutput{}, "incomplete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyImpact(tc.baseline, tc.candidate); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
