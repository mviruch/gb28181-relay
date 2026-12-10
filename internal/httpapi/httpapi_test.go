package httpapi

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mviruch/gb28181-relay/internal/config"
	"github.com/mviruch/gb28181-relay/internal/devmgr"
	"github.com/mviruch/gb28181-relay/internal/monitor"
	"github.com/mviruch/gb28181-relay/internal/presence"
	"github.com/mviruch/gb28181-relay/internal/sipua"
)

const baseCfg = `# header comment
mqtt:
  broker: "tcp://127.0.0.1:1883"
  username: "mu"
  password: "mqtt-secret"

bdrtc:
  address: "http://b"
  token: "t"

zlm:
  api: "http://z"

platforms:
  - id: "p1"
    host: "10.0.0.1"
    serverId: "34020000002000000001"
    password: "platform-secret"

# devices comment
devices:
  - deviceId: "D1"
    platform: "p1"
    vid: 1
    channels:
      - channelId: "c1"
        camera: camera_front
`

type env struct {
	srv *httptest.Server
	mgr *devmgr.Manager
	mon *monitor.Monitor
	rt  *sipua.Runtime
	cfg string
}

func setup(t *testing.T) *env {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(baseCfg), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := sipua.NewRuntime(cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	mon := monitor.New(cfg.MQTT)
	_ = mon.AddVehicle(sipua.VidKey(1))
	tr := presence.New(presence.Hooks{})
	tr.Seed(sipua.VidKey(1))
	mgr := devmgr.New(path, rt, mon, tr, log)
	srv := httptest.NewServer(New(mgr, log).Handler())
	t.Cleanup(srv.Close)
	return &env{srv: srv, mgr: mgr, mon: mon, rt: rt, cfg: path}
}

func do(t *testing.T, method, url, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func TestList_HasStatusNoPassword(t *testing.T) {
	e := setup(t)
	code, body := do(t, "GET", e.srv.URL+"/api/devices", "")
	if code != 200 {
		t.Fatalf("code %d body %s", code, body)
	}
	if strings.Contains(strings.ToLower(body), "password") || strings.Contains(body, "platform-secret") {
		t.Fatalf("password leaked: %s", body)
	}
	var out struct {
		Devices []map[string]any `json:"devices"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Devices) != 1 {
		t.Fatalf("devices: %s", body)
	}
	d := out.Devices[0]
	for _, k := range []string{"deviceId", "platform", "vid", "regOK", "registering", "vehicleOnline"} {
		if _, ok := d[k]; !ok {
			t.Fatalf("missing %s in %s", k, body)
		}
	}
	if d["platform"] != "p1" || d["regOK"] != false || d["registering"] != false {
		t.Fatalf("unexpected: %s", body)
	}
}

const newDev = `{"deviceId":"D2","platform":"p1","vid":12,"name":"cam2","channels":[{"channelId":"c1","camera":"camera_rear"}]}`

func TestAdd_AppearsInListMonitorAndFile(t *testing.T) {
	e := setup(t)
	code, body := do(t, "POST", e.srv.URL+"/api/devices", newDev)
	if code != 201 {
		t.Fatalf("code %d body %s", code, body)
	}
	_, body = do(t, "GET", e.srv.URL+"/api/devices", "")
	if !strings.Contains(body, `"deviceId":"D2"`) {
		t.Fatalf("list missing D2: %s", body)
	}
	found := false
	for _, st := range e.mon.List() {
		if st.VID == "012" {
			found = true
		}
	}
	if !found {
		t.Fatalf("monitor missing 012: %+v", e.mon.List())
	}
	if id, ok := e.rt.DeviceIDByVid("012"); !ok || id != "D2" {
		t.Fatalf("DeviceIDByVid 012 → %q %v", id, ok)
	}
	cfg, err := config.Load(e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Devices) != 2 || cfg.Devices[1].DeviceID != "D2" || cfg.Devices[1].SIP.Password != "platform-secret" {
		t.Fatalf("reload: %+v", cfg.Devices)
	}
	raw, _ := os.ReadFile(e.cfg)
	for _, keep := range []string{"# header comment", "# devices comment", "platforms:"} {
		if !strings.Contains(string(raw), keep) {
			t.Fatalf("lost %q:\n%s", keep, raw)
		}
	}
}

func TestAdd_DuplicateRejected(t *testing.T) {
	e := setup(t)
	if code, body := do(t, "POST", e.srv.URL+"/api/devices", newDev); code != 201 {
		t.Fatalf("first add: %d %s", code, body)
	}
	if code, _ := do(t, "POST", e.srv.URL+"/api/devices", newDev); code != 409 {
		t.Fatalf("dup deviceId: want 409 got %d", code)
	}
	dupVid := `{"deviceId":"D3","platform":"p1","vid":12,"channels":[{"channelId":"c1","camera":"camera_rear"}]}`
	if code, _ := do(t, "POST", e.srv.URL+"/api/devices", dupVid); code != 409 {
		t.Fatalf("dup vid: want 409 got %d", code)
	}
	badPlat := `{"deviceId":"D4","platform":"nope","vid":4,"channels":[{"channelId":"c1","camera":"camera_rear"}]}`
	if code, _ := do(t, "POST", e.srv.URL+"/api/devices", badPlat); code != 400 {
		t.Fatalf("unknown platform: want 400 got %d", code)
	}
	legacy := `{"deviceId":"D5","vid":5,"sip":{"host":"x"},"channels":[{"channelId":"c1","camera":"camera_rear"}]}`
	if code, _ := do(t, "POST", e.srv.URL+"/api/devices", legacy); code != 400 {
		t.Fatalf("legacy sip body: want 400 got %d", code)
	}
}

func TestDelete_RemovesFromListAndFile(t *testing.T) {
	e := setup(t)
	if code, body := do(t, "POST", e.srv.URL+"/api/devices", newDev); code != 201 {
		t.Fatalf("add: %d %s", code, body)
	}
	if code, body := do(t, "DELETE", e.srv.URL+"/api/devices/D2", ""); code != 200 {
		t.Fatalf("delete: %d %s", code, body)
	}
	_, body := do(t, "GET", e.srv.URL+"/api/devices", "")
	if strings.Contains(body, `"D2"`) {
		t.Fatalf("D2 still listed: %s", body)
	}
	for _, st := range e.mon.List() {
		if st.VID == "012" {
			t.Fatal("monitor still has 012")
		}
	}
	cfg, err := config.Load(e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Devices) != 1 || cfg.Devices[0].DeviceID != "D1" {
		t.Fatalf("reload: %+v", cfg.Devices)
	}
	if code, _ := do(t, "DELETE", e.srv.URL+"/api/devices/D2", ""); code != 404 {
		t.Fatalf("second delete: want 404 got %d", code)
	}

	// delete the last device → file must still load
	if code, body := do(t, "DELETE", e.srv.URL+"/api/devices/D1", ""); code != 200 {
		t.Fatalf("delete last: %d %s", code, body)
	}
	cfg, err = config.Load(e.cfg)
	if err != nil {
		t.Fatalf("load after deleting last device: %v", err)
	}
	if len(cfg.Devices) != 0 {
		t.Fatalf("want empty, got %+v", cfg.Devices)
	}
}

func TestDelete_PersistFailureLeavesMemoryUnchanged(t *testing.T) {
	e := setup(t)
	if err := os.Remove(e.cfg); err != nil {
		t.Fatal(err)
	}
	code, _ := do(t, "DELETE", e.srv.URL+"/api/devices/D1", "")
	if code != 500 {
		t.Fatalf("want 500 got %d", code)
	}
	if !e.rt.HasDevice("D1") {
		t.Fatal("device removed from memory although persist failed")
	}
}

func TestAdd_PersistFailureLeavesMemoryUnchanged(t *testing.T) {
	e := setup(t)
	if err := os.Remove(e.cfg); err != nil {
		t.Fatal(err)
	}
	code, _ := do(t, "POST", e.srv.URL+"/api/devices", newDev)
	if code != 500 {
		t.Fatalf("want 500 got %d", code)
	}
	if e.rt.HasDevice("D2") {
		t.Fatal("memory changed although persist failed")
	}
}

func readCfg(t *testing.T, e *env) string {
	t.Helper()
	b, err := os.ReadFile(e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const newPlat = `{"id":"p2","host":"10.0.0.2","port":15060,"serverId":"35020000002000000001","transport":"tcp","password":"p2-secret"}`

func TestPlatforms_ListNoPassword(t *testing.T) {
	e := setup(t)
	code, body := do(t, "GET", e.srv.URL+"/api/platforms", "")
	if code != 200 {
		t.Fatalf("code %d body %s", code, body)
	}
	if strings.Contains(strings.ToLower(body), "password") || strings.Contains(body, "platform-secret") {
		t.Fatalf("password leaked: %s", body)
	}
	var out struct {
		Platforms []map[string]any `json:"platforms"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Platforms) != 1 || out.Platforms[0]["id"] != "p1" {
		t.Fatalf("platforms: %s", body)
	}
	for _, k := range []string{"id", "host", "port", "serverId", "domain", "transport", "expires", "keepalive"} {
		if _, ok := out.Platforms[0][k]; !ok {
			t.Fatalf("missing %s in %s", k, body)
		}
	}
	if out.Platforms[0]["port"] != float64(5060) || out.Platforms[0]["domain"] != "3402000000" {
		t.Fatalf("defaults not applied: %s", body)
	}
}

func TestPlatforms_AddAppearsInListFileAndUsableByDevice(t *testing.T) {
	e := setup(t)
	code, body := do(t, "POST", e.srv.URL+"/api/platforms", newPlat)
	if code != 201 {
		t.Fatalf("code %d body %s", code, body)
	}
	if strings.Contains(body, "secret") || strings.Contains(strings.ToLower(body), "password") {
		t.Fatalf("password leaked: %s", body)
	}
	if !strings.Contains(body, `"domain":"3502000000"`) {
		t.Fatalf("domain default missing: %s", body)
	}
	_, body = do(t, "GET", e.srv.URL+"/api/platforms", "")
	if !strings.Contains(body, `"id":"p2"`) {
		t.Fatalf("list missing p2: %s", body)
	}
	raw := readCfg(t, e)
	for _, keep := range []string{"# header comment", "# devices comment", `password: "p2-secret"`, `id: "p1"`} {
		if !strings.Contains(raw, keep) {
			t.Fatalf("lost/missing %q:\n%s", keep, raw)
		}
	}
	cfg, err := config.Load(e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Platforms) != 2 || cfg.Platforms[1].ID != "p2" || cfg.Platforms[1].Transport != "tcp" {
		t.Fatalf("reload: %+v", cfg.Platforms)
	}
	// a device added afterwards can reference the new platform
	dev := `{"deviceId":"D9","platform":"p2","vid":9,"channels":[{"channelId":"c1","camera":"camera_rear"}]}`
	if code, body := do(t, "POST", e.srv.URL+"/api/devices", dev); code != 201 {
		t.Fatalf("device on new platform: %d %s", code, body)
	}
	cfg, _ = config.Load(e.cfg)
	if cfg.Devices[len(cfg.Devices)-1].SIP.Host != "10.0.0.2" {
		t.Fatalf("device not resolved against p2: %+v", cfg.Devices)
	}
}

func TestPlatforms_AddDuplicateAndInvalid(t *testing.T) {
	e := setup(t)
	before := readCfg(t, e)
	dup := `{"id":"p1","host":"h","serverId":"34020000002000000001"}`
	if code, _ := do(t, "POST", e.srv.URL+"/api/platforms", dup); code != 409 {
		t.Fatalf("dup: want 409 got %d", code)
	}
	for _, bad := range []string{
		`{"host":"h","serverId":"s1234567890"}`,
		`{"id":"p3","serverId":"s1234567890"}`,
		`{"id":"p3","host":"h"}`,
		`{"id":"p3","host":"h","serverId":"s1234567890","transport":"sctp"}`,
		`{"id":"p3","host":"h","serverId":"s1234567890","port":"5060"}`,
		`not json`,
	} {
		if code, body := do(t, "POST", e.srv.URL+"/api/platforms", bad); code != 400 {
			t.Fatalf("bad %s: want 400 got %d %s", bad, code, body)
		}
	}
	if readCfg(t, e) != before {
		t.Fatal("file changed on rejected add")
	}
}

func TestPlatforms_DeleteUnreferenced(t *testing.T) {
	e := setup(t)
	if code, body := do(t, "POST", e.srv.URL+"/api/platforms", newPlat); code != 201 {
		t.Fatalf("add: %d %s", code, body)
	}
	if code, body := do(t, "DELETE", e.srv.URL+"/api/platforms/p2", ""); code != 200 {
		t.Fatalf("delete: %d %s", code, body)
	}
	_, body := do(t, "GET", e.srv.URL+"/api/platforms", "")
	if strings.Contains(body, `"p2"`) {
		t.Fatalf("p2 still listed: %s", body)
	}
	raw := readCfg(t, e)
	if strings.Contains(raw, "p2") {
		t.Fatalf("p2 still in file:\n%s", raw)
	}
	for _, keep := range []string{"# header comment", "# devices comment", `id: "p1"`, `deviceId: "D1"`} {
		if !strings.Contains(raw, keep) {
			t.Fatalf("lost %q:\n%s", keep, raw)
		}
	}
	if code, _ := do(t, "DELETE", e.srv.URL+"/api/platforms/p2", ""); code != 404 {
		t.Fatalf("second delete: want 404 got %d", code)
	}
}

func TestPlatforms_DeleteReferencedRejected(t *testing.T) {
	e := setup(t)
	before := readCfg(t, e)
	code, body := do(t, "DELETE", e.srv.URL+"/api/platforms/p1", "")
	if code != 409 {
		t.Fatalf("want 409 got %d %s", code, body)
	}
	if !strings.Contains(body, "D1") {
		t.Fatalf("409 should name referencing device: %s", body)
	}
	if readCfg(t, e) != before {
		t.Fatal("file changed on rejected delete")
	}
	if !e.rt.HasDevice("D1") {
		t.Fatal("device removed")
	}
}

// mqttSection returns the top-level mqtt: block (key line plus indented lines).
func mqttSection(raw string) string {
	lines := strings.Split(raw, "\n")
	for i, l := range lines {
		if l != "mqtt:" {
			continue
		}
		j := i + 1
		for j < len(lines) && (lines[j] == "" || strings.HasPrefix(lines[j], " ")) {
			j++
		}
		return strings.Join(lines[i:j], "\n")
	}
	return ""
}

// Adding and deleting devices/platforms through HTTP must leave mqtt: byte-identical
// and a fresh config.Load (what a restart does) must see both the change and mqtt.
func TestPersist_KeepsMQTTSection(t *testing.T) {
	e := setup(t)
	want := mqttSection(readCfg(t, e))
	if !strings.Contains(want, "mqtt-secret") {
		t.Fatalf("fixture has no mqtt section: %q", want)
	}
	check := func(step string) {
		t.Helper()
		if got := mqttSection(readCfg(t, e)); got != want {
			t.Fatalf("%s: mqtt section changed:\nbefore %q\nafter  %q", step, want, got)
		}
		cfg, err := config.Load(e.cfg)
		if err != nil {
			t.Fatalf("%s: reload: %v", step, err)
		}
		if cfg.MQTT.Broker != "tcp://127.0.0.1:1883" || cfg.MQTT.Username != "mu" || cfg.MQTT.Password != "mqtt-secret" {
			t.Fatalf("%s: mqtt after reload: %+v", step, cfg.MQTT)
		}
	}
	steps := []struct {
		name, method, path, body string
		want                     int
	}{
		{"add device", "POST", "/api/devices", newDev, 201},
		{"add platform", "POST", "/api/platforms", newPlat, 201},
		{"delete device", "DELETE", "/api/devices/D2", "", 200},
		{"delete platform", "DELETE", "/api/platforms/p2", "", 200},
	}
	for _, st := range steps {
		if code, body := do(t, st.method, e.srv.URL+st.path, st.body); code != st.want {
			t.Fatalf("%s: %d %s", st.name, code, body)
		}
		check(st.name)
	}
	cfg, err := config.Load(e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Devices) != 1 || len(cfg.Platforms) != 1 {
		t.Fatalf("final: devices=%d platforms=%d", len(cfg.Devices), len(cfg.Platforms))
	}
}

// A device/platform added through HTTP is in the -config file and loads on restart.
func TestPersist_AddedDeviceAndPlatformSurviveReload(t *testing.T) {
	e := setup(t)
	if code, body := do(t, "POST", e.srv.URL+"/api/platforms", newPlat); code != 201 {
		t.Fatalf("add platform: %d %s", code, body)
	}
	dev := `{"deviceId":"D9","platform":"p2","vid":9,"channels":[{"channelId":"c1","camera":"camera_rear"}]}`
	if code, body := do(t, "POST", e.srv.URL+"/api/devices", dev); code != 201 {
		t.Fatalf("add device: %d %s", code, body)
	}
	cfg, err := config.Load(e.cfg) // same call main uses at startup
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Platform("p2"); !ok {
		t.Fatalf("p2 not in reloaded config: %+v", cfg.Platforms)
	}
	found := false
	for _, d := range cfg.Devices {
		if d.DeviceID == "D9" && d.Platform == "p2" && d.SIP.Host == "10.0.0.2" {
			found = true
		}
	}
	if !found {
		t.Fatalf("D9 not in reloaded config: %+v", cfg.Devices)
	}
}
