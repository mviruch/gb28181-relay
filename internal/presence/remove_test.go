package presence

import (
	"testing"

	"github.com/mviruch/gb28181-relay/internal/monitor"
)

func TestRemove_ThenSeedOffline_OnlineEdgeFiresLater(t *testing.T) {
	var online []string
	tr := New(Hooks{OnOnline: func(v string) { online = append(online, v) }})
	tr.Seed("007")
	tr.Apply([]monitor.Status{{VID: "007", Online: true}})
	tr.Remove("007")
	tr.Seed("007") // re-added device: offline seed
	if len(online) != 1 {
		t.Fatalf("online=%v", online)
	}
	tr.Apply([]monitor.Status{{VID: "007", Online: true}})
	if len(online) != 2 {
		t.Fatalf("re-added online vehicle should register on next tick: %v", online)
	}
}
