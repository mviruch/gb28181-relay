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
	mon := monitor.New()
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
