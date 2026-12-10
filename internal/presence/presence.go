package presence

import (
	"sync"

	"github.com/mviruch/gb28181-relay/internal/monitor"
)

// Hooks are called once per state edge (not while the state stays the same).
type Hooks struct {
	OnOnline  func(vid string)
	OnOffline func(vid string)
}

// Tracker remembers the last known online flag per vehicle and fires Hooks
// only on transitions. Unknown vehicles are seeded as offline so the first
// offline observation is a no-op and the first online observation registers.
// Tracker is safe for concurrent use. Hooks run synchronously inside Apply;
// they must not call back into the Tracker.
type Tracker struct {
	mu    sync.Mutex
	last  map[string]bool
	hooks Hooks
}

func New(hooks Hooks) *Tracker {
	return &Tracker{
		last:  make(map[string]bool),
		hooks: hooks,
	}
}

// Seed marks vids as currently offline without firing hooks.
func (t *Tracker) Seed(vids ...string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, vid := range vids {
		if vid == "" {
			continue
		}
		if _, ok := t.last[vid]; !ok {
			t.last[vid] = false
		}
	}
}

// Apply compares current statuses to the last known state and fires hooks
// only when the online flag flips.
func (t *Tracker) Apply(statuses []monitor.Status) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, st := range statuses {
		prev, seen := t.last[st.VID]
		if !seen {
			t.last[st.VID] = st.Online
			if st.Online {
				if t.hooks.OnOnline != nil {
					t.hooks.OnOnline(st.VID)
				}
			}
			continue
		}
		if prev == st.Online {
			continue
		}
		t.last[st.VID] = st.Online
		if st.Online {
			if t.hooks.OnOnline != nil {
				t.hooks.OnOnline(st.VID)
			}
			continue
		}
		if t.hooks.OnOffline != nil {
			t.hooks.OnOffline(st.VID)
		}
	}
}

// Remove forgets vid. A later observation of the same vid is treated as new
// (and only fires OnOnline if it is online and was not seeded offline first).
func (t *Tracker) Remove(vid string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.last, vid)
}
