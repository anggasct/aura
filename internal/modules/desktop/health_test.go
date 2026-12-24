package desktop

import (
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/health"
)

func TestDesktopHealthLiveNodeOnlyOnNonLinux(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	cfg := Default()
	cfg.Enabled = true
	cfg.LiveNode.Enabled = true

	for _, goos := range []string{"darwin", "windows"} {
		finding := checkRuntimeHealth(&cfg, goos, now)
		if finding.Status != health.StatusUp || finding.Detail != "live_node_only" {
			t.Fatalf("%s live-node health = (%s, %q), want (up, live_node_only)", goos, finding.Status, finding.Detail)
		}
	}
}
