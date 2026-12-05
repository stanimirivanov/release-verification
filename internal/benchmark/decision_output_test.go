package benchmark

import (
	"io"
	"strings"
	"testing"
)

func TestDecisionOutputCopyEnforcesLimit(t *testing.T) {
	output := boundedDecisionOutput{limit: 4}
	// Expose only Read so io.Copy can select the destination's ReadFrom,
	// as it can when copying a subprocess pipe.
	source := struct{ io.Reader }{strings.NewReader("five!")}
	if copied, err := io.Copy(&output, source); err == nil {
		t.Fatalf("copied %d bytes without an error, want an output limit error", copied)
	}
}
