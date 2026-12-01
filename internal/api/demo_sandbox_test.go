package api

import (
	"testing"
	"time"
)

// The hosted edge cuts an answer at 60 seconds: a demo start or run waits
// past that, so the edge's answer is the one shown, and longer than the
// client's own 30 seconds.
func TestDemoTimeoutOutlastsTheEdge(t *testing.T) {
	if demoSandboxTimeout <= 60*time.Second {
		t.Fatalf("the demo timeout %s is not above the edge's 60s", demoSandboxTimeout)
	}
}
