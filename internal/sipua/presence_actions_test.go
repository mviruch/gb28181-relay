package sipua

import (
	"context"
	"log/slog"
	"os"
	"testing"

	"github.com/mviruch/gb28181-relay/internal/config"
	"github.com/mviruch/gb28181-relay/internal/session"
	"github.com/mviruch/gb28181-relay/internal/zlm"
)

func testRuntime(t *testing.T) *Runtime {
	t.Helper()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	cfg := &config.Config{
		Devices: []config.DeviceConfig{
			{DeviceID: "34020000001320000001", Vid: 1},
			{DeviceID: "34020000001320000002", Vid: 12},
		},
	}
	r := &Runtime{
		cfg:     cfg,
		log:     log,
		sess:    session.NewManager(zlm.New("http://127.0.0.1:9", "", "__defaultVhost__", "gb28181"), log),
		devices: map[string]*DeviceUA{},
		dialogs: map[string]*trackedDialog{},
	}
	for _, d := range cfg.Devices {
		r.devices[d.DeviceID] = &DeviceUA{
			cfg: d,
			log: log.With("deviceId", d.DeviceID),
		}
	}
	return r
}

func TestDeviceIDByVid(t *testing.T) {
	r := testRuntime(t)
	id, ok := r.DeviceIDByVid("001")
	if !ok || id != "34020000001320000001" {
		t.Fatalf("001 → %q ok=%v", id, ok)
	}
	id, ok = r.DeviceIDByVid("012")
	if !ok || id != "34020000001320000002" {
		t.Fatalf("012 → %q ok=%v", id, ok)
	}
	if _, ok := r.DeviceIDByVid("999"); ok {
		t.Fatal("unknown vid should miss")
	}
}

func TestByeDevice_NoDialogSkipsWithoutPanic(t *testing.T) {
	r := testRuntime(t)
	r.ByeDevice(context.Background(), "34020000001320000001")
}
