package assessment

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stanimirivanov/release-verification/internal/filestate"
	"github.com/stanimirivanov/release-verification/internal/live"
	"github.com/stanimirivanov/release-verification/internal/registration"
)

func TestResumePreservesInterveningRegistrations(t *testing.T) {
	c := coordinator{provider: "m1/catalog", target: "pilot", store: t.TempDir(), evidence: t.TempDir()}
	sha := strings.Repeat("a", 64)
	pins, err := json.Marshal(live.Input{PR: registration.PullRequest{Number: 9, Head: sha}, Base: sha, BaselineSHA: sha, CandidateSHA: sha})
	if err != nil {
		t.Fatal(err)
	}
	admit := func(cursor int) job {
		t.Helper()
		j, err := c.admit(bytes.NewReader(pins), 9, cursor)
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	first := admit(-1)
	var journal [][]registration.Receipt
	for _, id := range []string{"one", "two"} {
		r := registration.Registration{ID: id, Provider: c.provider, Target: c.target, Owner: "demo", Consumer: "m1/consumer"}
		journal = append(journal, []registration.Receipt{{Registration: r, Revision: id}})
	}
	if err := filestate.Write(filepath.Join(c.store, "index.json"), map[string]any{"version": 2, "publications": journal}); err != nil {
		t.Fatal(err)
	}
	resumed := admit(resumeCursor)
	if resumed.ID != first.ID {
		t.Fatal("restart skipped the last admitted population")
	}
	second := admit(resumed.Cursor + 1)
	third := admit(second.Cursor + 1)
	if len(second.Population.Obligations) != 1 || len(third.Population.Obligations) != 2 || third.Generation != first.Generation+2 {
		t.Fatal("acknowledgments did not produce separate revisions")
	}
	if stale := admit(second.Cursor); stale.ID != third.ID {
		t.Fatal("stale registry cursor rolled back current revision")
	}
}
