package presence

import (
	"testing"
	"time"

	"github.com/mviruch/gb28181-relay/internal/monitor"
)

func TestApply_OnlineRegistersOnce_OfflineByesOnce_NoRepeat(t *testing.T) {
	var online, offline []string
	tr := New(Hooks{
		OnOnline:  func(vid string) { online = append(online, vid) },
		OnOffline: func(vid string) { offline = append(offline, vid) },
	})
	tr.Seed("001")

	// still offline → no action
	tr.Apply([]monitor.Status{{VID: "001", Online: false}})
	if len(online) != 0 || len(offline) != 0 {
		t.Fatalf("offline stay: online=%v offline=%v", online, offline)
	}

	// offline → online → register once
	tr.Apply([]monitor.Status{{VID: "001", Online: true, LastSeen: time.Now()}})
	if len(online) != 1 || online[0] != "001" || len(offline) != 0 {
		t.Fatalf("gone online: online=%v offline=%v", online, offline)
	}

	// stay online → no repeat register
	tr.Apply([]monitor.Status{{VID: "001", Online: true, LastSeen: time.Now()}})
	tr.Apply([]monitor.Status{{VID: "001", Online: true, LastSeen: time.Now()}})
	if len(online) != 1 {
		t.Fatalf("online stay should not re-register: online=%v", online)
	}

	// online → offline → BYE once
	tr.Apply([]monitor.Status{{VID: "001", Online: false}})
	if len(offline) != 1 || offline[0] != "001" || len(online) != 1 {
		t.Fatalf("gone offline: online=%v offline=%v", online, offline)
	}

	// stay offline → no repeat BYE
	tr.Apply([]monitor.Status{{VID: "001", Online: false}})
	tr.Apply([]monitor.Status{{VID: "001", Online: false}})
	if len(offline) != 1 {
		t.Fatalf("offline stay should not re-BYE: offline=%v", offline)
	}

	// offline → online again → register once more
	tr.Apply([]monitor.Status{{VID: "001", Online: true, LastSeen: time.Now()}})
	if len(online) != 2 || len(offline) != 1 {
		t.Fatalf("re-online: online=%v offline=%v", online, offline)
	}
}

func TestApply_UnseededFirstOnlineStillRegisters(t *testing.T) {
	var online []string
	tr := New(Hooks{
		OnOnline: func(vid string) { online = append(online, vid) },
	})
	tr.Apply([]monitor.Status{{VID: "002", Online: true, LastSeen: time.Now()}})
	if len(online) != 1 || online[0] != "002" {
		t.Fatalf("first online without seed: %v", online)
	}
}

func TestApply_UnseededFirstOfflineNoBye(t *testing.T) {
	var offline []string
	tr := New(Hooks{
		OnOffline: func(vid string) { offline = append(offline, vid) },
	})
	tr.Apply([]monitor.Status{{VID: "003", Online: false}})
	if len(offline) != 0 {
		t.Fatalf("first offline without prior online must not BYE: %v", offline)
	}
}
