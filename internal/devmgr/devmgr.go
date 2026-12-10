// Package devmgr coordinates runtime devices, the MQTT vehicle monitor, the
// presence tracker and the YAML config file for device add/remove.
package devmgr

import (
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"

	"github.com/mviruch/gb28181-relay/internal/config"
	"github.com/mviruch/gb28181-relay/internal/monitor"
	"github.com/mviruch/gb28181-relay/internal/presence"
	"github.com/mviruch/gb28181-relay/internal/sipua"
)

var (
	ErrDuplicateDeviceID = errors.New("duplicate deviceId")
	ErrDuplicateVid      = errors.New("duplicate vid")
	ErrNotFound          = errors.New("device not found")
	ErrInvalid           = errors.New("invalid device")
)

// Manager serializes device membership changes with presence edge handling,
// so a vehicle removed through HTTP cannot be (re)registered by a concurrent
// presence tick that still holds an old monitor snapshot.
type Manager struct {
	mu      sync.Mutex
	cfgPath string
	rt      *sipua.Runtime
	mon     *monitor.Monitor
	tracker *presence.Tracker
	log     *slog.Logger
}

func New(cfgPath string, rt *sipua.Runtime, mon *monitor.Monitor, tracker *presence.Tracker, log *slog.Logger) *Manager {
	if log == nil {
		log = slog.Default()
	}
	return &Manager{cfgPath: cfgPath, rt: rt, mon: mon, tracker: tracker, log: log}
}

// DeviceView is one device plus its registration / vehicle state.
type DeviceView struct {
	Config        config.DeviceConfig
	RegOK         bool
	Registering   bool
	VehicleOnline bool
}

func (m *Manager) List() []DeviceView {
	m.mu.Lock()
	defer m.mu.Unlock()
	sts := m.rt.DeviceStatuses()
	out := make([]DeviceView, 0, len(sts))
	for _, st := range sts {
		out = append(out, DeviceView{
			Config:        st.Config,
			RegOK:         st.RegOK,
			Registering:   st.Registering,
			VehicleOnline: m.mon.Online(sipua.VidKey(st.Config.Vid)),
		})
	}
	return out
}

// Add validates dev, persists it to the config file, then adds it to the live
// set, the monitor and the presence tracker (seeded offline). It never sends
// REGISTER: if the vehicle is already online, the next presence tick sees the
// offline → online edge and registers.
func (m *Manager) Add(dev config.DeviceConfig) (DeviceView, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if dev.DeviceID == "" {
		return DeviceView{}, fmt.Errorf("%w: deviceId is required", ErrInvalid)
	}
	if m.rt.HasDevice(dev.DeviceID) {
		return DeviceView{}, fmt.Errorf("%w: %s", ErrDuplicateDeviceID, dev.DeviceID)
	}
	if dev.Vid <= 0 {
		return DeviceView{}, fmt.Errorf("%w: vid is required", ErrInvalid)
	}
	if m.rt.HasVid(dev.Vid) {
		return DeviceView{}, fmt.Errorf("%w: %d", ErrDuplicateVid, dev.Vid)
	}

	// Platforms come from the file on disk so manual platform edits are honored.
	fileCfg, err := config.Load(m.cfgPath)
	if err != nil {
		return DeviceView{}, fmt.Errorf("read config: %w", err)
	}
	if err := fileCfg.ResolveDevice(&dev); err != nil {
		return DeviceView{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if err := config.ValidateDevice(&dev, 0); err != nil {
		return DeviceView{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	for _, fd := range fileCfg.Devices {
		if fd.DeviceID == dev.DeviceID {
			return DeviceView{}, fmt.Errorf("%w: %s (in config file)", ErrDuplicateDeviceID, dev.DeviceID)
		}
		if fd.Vid == dev.Vid {
			return DeviceView{}, fmt.Errorf("%w: %d (in config file)", ErrDuplicateVid, dev.Vid)
		}
	}

	if err := config.AppendDeviceToFile(m.cfgPath, dev); err != nil {
		return DeviceView{}, fmt.Errorf("persist config: %w", err)
	}
	if err := m.rt.AddDevice(dev); err != nil {
		return DeviceView{}, err
	}
	vidKey := sipua.VidKey(dev.Vid)
	m.tracker.Seed(vidKey) // offline seed before the monitor can report it
	if err := m.mon.AddVehicle(vidKey); err != nil {
		m.log.Warn("monitor add vehicle", "vid", vidKey, "err", err)
	}
	return DeviceView{Config: dev, VehicleOnline: m.mon.Online(vidKey)}, nil
}

// Remove persists removal first; only if the file write succeeds is the device
// removed from monitor, tracker and runtime (unregister if regOK, BYE media).
func (m *Manager) Remove(deviceID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.rt.HasDevice(deviceID) {
		return fmt.Errorf("%w: %s", ErrNotFound, deviceID)
	}
	var vid int
	for _, d := range m.rt.DeviceConfigs() {
		if d.DeviceID == deviceID {
			vid = d.Vid
		}
	}
	found, err := config.RemoveDeviceFromFile(m.cfgPath, deviceID)
	if err != nil {
		return fmt.Errorf("persist config: %w", err)
	}
	if !found {
		m.log.Warn("device not in config file; removing from runtime only", "deviceId", deviceID)
	}
	vidKey := sipua.VidKey(vid)
	m.mon.RemoveVehicle(vidKey)
	m.tracker.Remove(vidKey)
	m.rt.RemoveDevice(deviceID)
	return nil
}

// CheckPresence runs one presence tick: compare monitor statuses with the
// tracker and fire online/offline hooks on edges.
func (m *Manager) CheckPresence() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tracker.Apply(m.mon.List())
}

var (
	ErrDuplicatePlatform = errors.New("duplicate platform id")
	ErrPlatformNotFound  = errors.New("platform not found")
	ErrPlatformInvalid   = errors.New("invalid platform")
	ErrPlatformInUse     = errors.New("platform in use")
)

// Platforms lists platforms[] from the config file on disk (with defaults
// applied), i.e. the same set POST /api/devices resolves against.
func (m *Manager) Platforms() ([]config.PlatformConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	fileCfg, err := config.Load(m.cfgPath)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	return fileCfg.Platforms, nil
}

// AddPlatform validates p and appends it to platforms[] in the config file.
// Running devices are not touched.
func (m *Manager) AddPlatform(p config.PlatformConfig) (config.PlatformConfig, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	config.ApplyPlatformDefaults(&p)
	if err := config.ValidatePlatform(&p); err != nil {
		return config.PlatformConfig{}, fmt.Errorf("%w: %v", ErrPlatformInvalid, err)
	}
	fileCfg, err := config.Load(m.cfgPath)
	if err != nil {
		return config.PlatformConfig{}, fmt.Errorf("read config: %w", err)
	}
	if _, ok := fileCfg.Platform(p.ID); ok {
		return config.PlatformConfig{}, fmt.Errorf("%w: %s", ErrDuplicatePlatform, p.ID)
	}
	if err := config.AppendPlatformToFile(m.cfgPath, p); err != nil {
		return config.PlatformConfig{}, fmt.Errorf("persist config: %w", err)
	}
	return p, nil
}

// RemovePlatform deletes an unreferenced platform from platforms[] in the
// config file. If any device (in the file or running) references it, it
// returns ErrPlatformInUse and the list of those deviceIds; nothing is removed.
func (m *Manager) RemovePlatform(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	fileCfg, err := config.Load(m.cfgPath)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	if _, ok := fileCfg.Platform(id); !ok {
		return fmt.Errorf("%w: %s", ErrPlatformNotFound, id)
	}
	refs := map[string]struct{}{}
	for _, d := range fileCfg.Devices {
		if d.Platform == id {
			refs[d.DeviceID] = struct{}{}
		}
	}
	for _, d := range m.rt.DeviceConfigs() {
		if d.Platform == id {
			refs[d.DeviceID] = struct{}{}
		}
	}
	if len(refs) > 0 {
		ids := make([]string, 0, len(refs))
		for d := range refs {
			ids = append(ids, d)
		}
		sort.Strings(ids)
		return fmt.Errorf("%w: platform %s is referenced by devices: %s", ErrPlatformInUse, id, strings.Join(ids, ", "))
	}
	found, err := config.RemovePlatformFromFile(m.cfgPath, id)
	if err != nil {
		return fmt.Errorf("persist config: %w", err)
	}
	if !found {
		return fmt.Errorf("%w: %s", ErrPlatformNotFound, id)
	}
	return nil
}
