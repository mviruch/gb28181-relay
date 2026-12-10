package sipua

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"github.com/mviruch/gb28181-relay/internal/bdrtc"
	"github.com/mviruch/gb28181-relay/internal/config"
	"github.com/mviruch/gb28181-relay/internal/session"
	"github.com/mviruch/gb28181-relay/internal/zlm"
)

// Runtime is the shared SIP UAS/UAC for all configured devices.
type Runtime struct {
	cfg     *config.Config
	log     *slog.Logger
	zlm     *zlm.Client
	sess    *session.Manager
	ua      *sipgo.UserAgent
	client  *sipgo.Client
	server  *sipgo.Server
	dialog  *sipgo.DialogServerCache
	devices map[string]*DeviceUA // deviceId -> ua
	mu      sync.RWMutex

	lifeMu  sync.RWMutex
	lifeCtx context.Context // process lifetime; register loops started later derive from it

	dlgMu   sync.Mutex
	dialogs map[string]*trackedDialog // callID -> dialog

}

// NewRuntime wires SIP stack + per-device UAs.
func NewRuntime(cfg *config.Config, log *slog.Logger) (*Runtime, error) {
	if log == nil {
		log = slog.Default()
	}
	bdrtc.Init(cfg.BDRtc.Address, cfg.BDRtc.Token)
	z := zlm.New(cfg.ZLM.API, cfg.ZLM.Secret, cfg.ZLM.VHost, cfg.ZLM.App)
	ua, err := sipgo.NewUA(
		sipgo.WithUserAgent("gb28181-relay"),
		sipgo.WithUserAgentHostname(cfg.Listen.PublicHost),
	)
	if err != nil {
		return nil, err
	}
	client, err := sipgo.NewClient(ua,
		sipgo.WithClientHostname(cfg.Listen.PublicHost),
		sipgo.WithClientPort(cfg.Listen.Port),
		sipgo.WithClientNAT(),
	)
	if err != nil {
		_ = ua.Close()
		return nil, err
	}
	server, err := sipgo.NewServer(ua)
	if err != nil {
		_ = ua.Close()
		return nil, err
	}
	contact := sip.ContactHeader{
		Address: sip.Uri{Host: cfg.Listen.PublicHost, Port: cfg.Listen.Port},
	}
	r := &Runtime{
		cfg:     cfg,
		log:     log,
		zlm:     z,
		sess:    session.NewManager(z, log),
		ua:      ua,
		client:  client,
		server:  server,
		dialog:  sipgo.NewDialogServerCache(client, contact),
		devices: make(map[string]*DeviceUA),
		dialogs: make(map[string]*trackedDialog),
	}
	for _, dcfg := range cfg.Devices {
		d := newDeviceUA(dcfg, cfg.Listen.PublicHost, cfg.Listen.Port, client, log)
		r.devices[dcfg.DeviceID] = d
	}
	r.server.OnMessage(r.onMessage)
	r.server.OnInvite(r.onInvite)
	r.server.OnAck(r.onAck)
	r.server.OnBye(r.onBye)
	return r, nil
}

// Start listens for SIP. Devices are NOT registered here — call
// DeviceOnline after the vehicle MQTT presence becomes online.
func (r *Runtime) Start(ctx context.Context) error {
	addr := r.cfg.ListenAddr()
	transports := map[string]struct{}{}
	r.lifeMu.Lock()
	r.lifeCtx = ctx
	r.lifeMu.Unlock()

	for _, p := range r.cfg.Platforms {
		transports[strings.ToLower(p.Transport)] = struct{}{}
	}
	for _, d := range r.DeviceConfigs() {
		transports[strings.ToLower(d.SIP.Transport)] = struct{}{}
	}
	if len(transports) == 0 {
		transports["udp"] = struct{}{}
	}
	for t := range transports {
		network := t
		go func() {
			r.log.Info("SIP listen", "network", network, "addr", addr)
			if err := r.server.ListenAndServe(ctx, network, addr); err != nil && ctx.Err() == nil {
				r.log.Error("SIP listen ended", "network", network, "err", err)
			}
		}()
	}
	<-ctx.Done()
	r.mu.RLock()
	devs := make([]*DeviceUA, 0, len(r.devices))
	for _, d := range r.devices {
		devs = append(devs, d)
	}
	r.mu.RUnlock()
	for _, d := range devs {
		d.StopRegister(true) // process exit: unregister if we had registered
	}
	r.sess.CloseAll(context.Background())
	return ctx.Err()
}

// Close releases the UA.
func (r *Runtime) Close() error {
	if r.ua != nil {
		return r.ua.Close()
	}
	return nil
}

type trackedDialog struct {
	deviceID string
	callID   string
	dlg      *sipgo.DialogServerSession
}

// DeviceIDByVid returns the deviceId for a monitor vid key ("%03d").
// It reads the live device set, so devices added/removed at runtime are reflected.
func (r *Runtime) DeviceIDByVid(vidKey string) (string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for id, d := range r.devices {
		if VidKey(d.cfg.Vid) == vidKey {
			return id, true
		}
	}
	return "", false
}

// VidKey is the monitor / presence key for a vehicle id.
func VidKey(vid int) string {
	return fmt.Sprintf("%03d", vid)
}

// DeviceOnline starts REGISTER for the device mapped from monitor vid key.
// The register loop is bound to the process lifetime context, not ctx.
func (r *Runtime) DeviceOnline(_ context.Context, vidKey string) {
	dev := r.deviceByVid(vidKey)
	if dev == nil {
		r.log.Warn("online: unknown vid", "vid", vidKey)
		return
	}
	dev.StartRegister(r.lifetime())
}

// SetLifetime sets the process lifetime context used for REGISTER loops of
// devices that come online (or are added) later. Call before serving HTTP.
func (r *Runtime) SetLifetime(ctx context.Context) {
	r.lifeMu.Lock()
	r.lifeCtx = ctx
	r.lifeMu.Unlock()
}

func (r *Runtime) lifetime() context.Context {
	r.lifeMu.RLock()
	defer r.lifeMu.RUnlock()
	if r.lifeCtx != nil {
		return r.lifeCtx
	}
	return context.Background()
}

// DeviceOffline sends SIP BYE on all active INVITE dialogs for the device.
// It does not unregister. If there is no media dialog, it logs and skips.
// REGISTER keepalive is stopped without Expires:0 so we do not pretend BYE is unregister.
func (r *Runtime) DeviceOffline(vidKey string) {
	dev := r.deviceByVid(vidKey)
	if dev == nil {
		r.log.Warn("offline: unknown vid", "vid", vidKey)
		return
	}
	dev.StopRegister(false)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r.ByeDevice(ctx, dev.cfg.DeviceID)
}

func (r *Runtime) deviceByVid(vidKey string) *DeviceUA {
	deviceID, ok := r.DeviceIDByVid(vidKey)
	if !ok {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.devices[deviceID]
}

func (r *Runtime) trackDialog(deviceID, callID string, dlg *sipgo.DialogServerSession) {
	if callID == "" || dlg == nil {
		return
	}
	r.dlgMu.Lock()
	defer r.dlgMu.Unlock()
	r.dialogs[callID] = &trackedDialog{deviceID: deviceID, callID: callID, dlg: dlg}
}

func (r *Runtime) untrackDialog(callID string) {
	r.dlgMu.Lock()
	defer r.dlgMu.Unlock()
	delete(r.dialogs, callID)
}

// ByeDevice sends outbound SIP BYE for every tracked INVITE dialog of deviceID,
// then cleans the media session. No dialog → skip + log (cannot invent a BYE).
func (r *Runtime) ByeDevice(ctx context.Context, deviceID string) {
	r.dlgMu.Lock()
	list := make([]*trackedDialog, 0)
	for _, td := range r.dialogs {
		if td.deviceID == deviceID {
			list = append(list, td)
		}
	}
	r.dlgMu.Unlock()

	if len(list) == 0 {
		r.log.Info("offline BYE skipped: no active INVITE dialog", "deviceId", deviceID)
		return
	}
	for _, td := range list {
		if err := td.dlg.Bye(ctx); err != nil {
			r.log.Warn("outbound BYE failed", "deviceId", deviceID, "callId", td.callID, "err", err)
		} else {
			r.log.Info("outbound BYE sent", "deviceId", deviceID, "callId", td.callID)
		}
		_ = td.dlg.Close()
		r.untrackDialog(td.callID)
		r.sess.Remove(ctx, td.callID)
	}
}

// lookupByRequestURI resolves the DeviceUA for an inbound MESSAGE/INVITE.
//
// Prefer deviceId (Request-URI user, then To user). channelId may repeat across
// devices, so there is no global channel→device map: a channel-only URI is
// accepted only when exactly one configured device owns that channelId.
// Ambiguous channelIds (shared by ≥2 devices) yield no match — never a silent
// wrong-device bind. Platforms should INVITE/MESSAGE sip:{deviceId}@… (or put
// the deviceId in To); channel-only Request-URI is best-effort when unique.
func (r *Runtime) lookupByRequestURI(req *sip.Request) (*DeviceUA, string) {
	user := req.Recipient.User
	r.mu.RLock()
	defer r.mu.RUnlock()

	if d, ok := r.devices[user]; ok {
		return d, user
	}
	if to := req.To(); to != nil {
		if d, ok := r.devices[to.Address.User]; ok {
			return d, to.Address.User
		}
	}

	if d, ok := r.findUniqueDeviceByChannel(user); ok {
		return d, user
	}
	if to := req.To(); to != nil && to.Address.User != user {
		if d, ok := r.findUniqueDeviceByChannel(to.Address.User); ok {
			return d, to.Address.User
		}
	}
	return nil, user
}

// findUniqueDeviceByChannel returns the single device that owns channelID.
// Caller must hold r.mu (at least RLock). Zero or multiple owners → false.
func (r *Runtime) findUniqueDeviceByChannel(channelID string) (*DeviceUA, bool) {
	if channelID == "" {
		return nil, false
	}
	var match *DeviceUA
	for _, d := range r.devices {
		if _, ok := r.findChannel(d, channelID); ok {
			if match != nil {
				r.log.Warn("ambiguous channelId across devices; refusing silent bind",
					"channelId", channelID,
					"deviceA", match.cfg.DeviceID,
					"deviceB", d.cfg.DeviceID,
				)
				return nil, false
			}
			match = d
		}
	}
	if match == nil {
		return nil, false
	}
	return match, true
}

func (r *Runtime) findChannel(dev *DeviceUA, channelID string) (config.ChannelConfig, bool) {
	for _, ch := range dev.cfg.Channels {
		if ch.ChannelID == channelID {
			return ch, true
		}
	}
	// Some platforms INVITE the deviceId when it equals the only channel.
	if channelID == dev.cfg.DeviceID && len(dev.cfg.Channels) == 1 {
		return dev.cfg.Channels[0], true
	}
	return config.ChannelConfig{}, false
}

func respond(tx sip.ServerTransaction, req *sip.Request, code int, reason string, body []byte, extra ...sip.Header) {
	res := sip.NewResponseFromRequest(req, code, reason, body)
	for _, h := range extra {
		res.AppendHeader(h)
	}
	if err := tx.Respond(res); err != nil {
		slog.Default().Warn("respond failed", "code", code, "err", err)
	}
}

func headerParams(k, v string) sip.HeaderParams {
	p := sip.NewParams()
	p.Add(k, v)
	return p
}

// DeviceConfigs returns a snapshot of the live device configs, sorted by deviceId.
func (r *Runtime) DeviceConfigs() []config.DeviceConfig {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]config.DeviceConfig, 0, len(r.devices))
	for _, d := range r.devices {
		out = append(out, d.cfg)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DeviceID < out[j].DeviceID })
	return out
}

// DeviceStatus is the runtime registration state of one device.
type DeviceStatus struct {
	Config      config.DeviceConfig
	RegOK       bool // last REGISTER attempt succeeded (not cleared when the vehicle goes offline)
	Registering bool // REGISTER loop running
}

// DeviceStatuses returns registration state for all live devices, sorted by deviceId.
func (r *Runtime) DeviceStatuses() []DeviceStatus {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]DeviceStatus, 0, len(r.devices))
	for _, d := range r.devices {
		out = append(out, DeviceStatus{
			Config:      d.cfg,
			RegOK:       d.regOK.Load(),
			Registering: d.IsRegistering(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Config.DeviceID < out[j].Config.DeviceID })
	return out
}

// HasDevice reports whether deviceID is live.
func (r *Runtime) HasDevice(deviceID string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.devices[deviceID]
	return ok
}

// HasVid reports whether a live device uses vid.
func (r *Runtime) HasVid(vid int) bool {
	_, ok := r.DeviceIDByVid(VidKey(vid))
	return ok
}

// AddDevice adds a resolved device to the live set. It does NOT register;
// registration happens when the vehicle presence goes offline → online.
func (r *Runtime) AddDevice(dev config.DeviceConfig) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.devices[dev.DeviceID]; ok {
		return fmt.Errorf("duplicate deviceId %q", dev.DeviceID)
	}
	for _, d := range r.devices {
		if d.cfg.Vid == dev.Vid {
			return fmt.Errorf("duplicate vid %d (used by device %s)", dev.Vid, d.cfg.DeviceID)
		}
	}
	r.devices[dev.DeviceID] = newDeviceUA(dev, r.cfg.Listen.PublicHost, r.cfg.Listen.Port, r.client, r.log)
	r.log.Info("device added", "deviceId", dev.DeviceID, "vid", VidKey(dev.Vid), "platform", dev.Platform)
	return nil
}

// RemoveDevice removes a device from the live set. If it ever registered
// successfully, REGISTER Expires:0 is sent; active INVITE dialogs get BYE and
// their media is cleaned. Returns false if deviceID is unknown.
func (r *Runtime) RemoveDevice(deviceID string) bool {
	r.mu.Lock()
	dev, ok := r.devices[deviceID]
	if ok {
		delete(r.devices, deviceID)
	}
	r.mu.Unlock()
	if !ok {
		return false
	}
	dev.StopRegister(true)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r.ByeDevice(ctx, deviceID)
	r.log.Info("device removed", "deviceId", deviceID, "vid", VidKey(dev.cfg.Vid))
	return true
}
