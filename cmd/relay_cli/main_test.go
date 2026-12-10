package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// fakeRelay 按 gb28181-relay httpapi 的响应格式模拟接口。
type fakeRelay struct {
	mu        sync.Mutex
	devices   map[string]device
	passwords map[string]string
	platforms map[string]platform
	lastBody  []byte
	lastPath  string
}

func newFakeRelay() *fakeRelay {
	return &fakeRelay{
		devices:   map[string]device{},
		passwords: map[string]string{},
		platforms: map[string]platform{
			"p1": {ID: "p1", Host: "192.168.1.10", Port: 5060, ServerID: "34020000002000000001", Domain: "3402000000", Transport: "udp", Expires: 3600, Keepalive: 60},
		},
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func (f *fakeRelay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	f.lastBody = body
	f.lastPath = r.URL.EscapedPath()
	p := r.URL.EscapedPath()
	switch {
	case p == "/api/devices" && r.Method == http.MethodGet:
		out := make([]device, 0, len(f.devices))
		for _, d := range f.devices {
			out = append(out, d)
		}
		writeJSON(w, 200, map[string]any{"devices": out})
	case p == "/api/devices" && r.Method == http.MethodPost:
		var b deviceBody
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&b); err != nil {
			writeErr(w, 400, "invalid JSON: "+err.Error())
			return
		}
		if b.DeviceID == "" {
			writeErr(w, 400, "invalid device: deviceId is required")
			return
		}
		if _, ok := f.platforms[b.Platform]; !ok {
			writeErr(w, 400, "invalid device: unknown platform "+b.Platform)
			return
		}
		if b.Vid <= 0 || len(b.Channels) == 0 {
			writeErr(w, 400, "invalid device")
			return
		}
		if _, ok := f.devices[b.DeviceID]; ok {
			writeErr(w, 409, "duplicate deviceId: "+b.DeviceID)
			return
		}
		d := device{DeviceID: b.DeviceID, Platform: b.Platform, Vid: b.Vid, Name: b.Name, Username: b.Username, Channels: b.Channels, Registering: true}
		f.devices[b.DeviceID] = d
		f.passwords[b.DeviceID] = b.Password
		writeJSON(w, 201, d)
	case strings.HasPrefix(p, "/api/devices/") && r.Method == http.MethodDelete:
		id := strings.TrimPrefix(p, "/api/devices/")
		if _, ok := f.devices[id]; !ok {
			writeErr(w, 404, "device not found: "+id)
			return
		}
		delete(f.devices, id)
		writeJSON(w, 200, map[string]string{"deleted": id})
	case p == "/api/platforms" && r.Method == http.MethodGet:
		out := make([]platform, 0, len(f.platforms))
		for _, x := range f.platforms {
			out = append(out, x)
		}
		writeJSON(w, 200, map[string]any{"platforms": out})
	case p == "/api/platforms" && r.Method == http.MethodPost:
		var b platformBody
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&b); err != nil {
			writeErr(w, 400, "invalid JSON: "+err.Error())
			return
		}
		if b.ID == "" || b.Host == "" || b.ServerID == "" {
			writeErr(w, 400, "invalid platform: id, host, serverId are required")
			return
		}
		if _, ok := f.platforms[b.ID]; ok {
			writeErr(w, 409, "duplicate platform: "+b.ID)
			return
		}
		x := platform{ID: b.ID, Host: b.Host, Port: 5060, ServerID: b.ServerID, Domain: b.Domain, Transport: "udp", Expires: 3600, Keepalive: 60}
		if b.Port != nil {
			x.Port = *b.Port
		}
		if b.Transport != "" {
			x.Transport = b.Transport
		}
		if b.Expires != nil {
			x.Expires = *b.Expires
		}
		if b.Keepalive != nil {
			x.Keepalive = *b.Keepalive
		}
		f.platforms[b.ID] = x
		writeJSON(w, 201, x)
	case strings.HasPrefix(p, "/api/platforms/") && r.Method == http.MethodDelete:
		id := strings.TrimPrefix(p, "/api/platforms/")
		if _, ok := f.platforms[id]; !ok {
			writeErr(w, 404, "platform not found: "+id)
			return
		}
		for _, d := range f.devices {
			if d.Platform == id {
				writeErr(w, 409, "platform in use: "+id+" referenced by "+d.DeviceID)
				return
			}
		}
		delete(f.platforms, id)
		writeJSON(w, 200, map[string]string{"deleted": id})
	default:
		writeErr(w, 404, "404 page not found")
	}
}

func resetFlags() {
	baseURL = defaultURL
	devDeviceID, devPlatform, devName, devUsername, devPassword, devFile = "", "", "", "", "", ""
	devVid = 0
	devChannels = nil
	platID, platHost, platServerID, platDomain, platTransport, platPassword, platFile = "", "", "", "", "", "", ""
	platPort, platExpires, platKeepalive = 0, 0, 0
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, fs := range []*pflag.FlagSet{c.Flags(), c.PersistentFlags()} {
			fs.VisitAll(func(f *pflag.Flag) {
				if sv, ok := f.Value.(pflag.SliceValue); ok {
					_ = sv.Replace(nil)
					f.Changed = false
					return
				}
				_ = f.Value.Set(f.DefValue)
				f.Changed = false
			})
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(rootCmd)
}

func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	resetFlags()
	var out bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&out)
	rootCmd.SetArgs(args)
	err := rootCmd.Execute()
	return out.String(), err
}

func startFake(t *testing.T) (*fakeRelay, string) {
	t.Helper()
	f := newFakeRelay()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv.URL
}

func TestDeviceLifecycle(t *testing.T) {
	f, u := startFake(t)

	out, err := run(t, "--url", u, "device", "list")
	if err != nil || !strings.Contains(out, "(empty)") {
		t.Fatalf("empty list: out=%q err=%v", out, err)
	}

	out, err = run(t, "--url", u, "device", "add",
		"--device-id", "34020000001320000001", "--platform", "p1", "--vid", "10001",
		"--name", "relay-cam-1", "--username", "u1", "--password", "s3cret-dev",
		"--channel", "34020000001320000001,camera_front,ch1-flv",
		"--channel", "34020000001320000002,camera_rear")
	if err != nil {
		t.Fatalf("add: %v out=%q", err, out)
	}
	if !strings.Contains(out, "added deviceId=34020000001320000001") {
		t.Fatalf("add output: %q", out)
	}
	if strings.Contains(out, "s3cret-dev") {
		t.Fatalf("password leaked to output: %q", out)
	}
	if f.passwords["34020000001320000001"] != "s3cret-dev" {
		t.Fatalf("password not sent: %q", f.passwords["34020000001320000001"])
	}
	var sent deviceBody
	if err := json.Unmarshal(f.lastBody, &sent); err != nil {
		t.Fatal(err)
	}
	if len(sent.Channels) != 2 || sent.Channels[0].Name != "ch1-flv" || sent.Channels[1].Camera != "camera_rear" || sent.Channels[1].Name != "" {
		t.Fatalf("channels sent: %+v", sent.Channels)
	}

	out, err = run(t, "--url", u, "device", "list")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"deviceId", "vehicleOnline", "34020000001320000001", "relay-cam-1", "34020000001320000001:camera_front,34020000001320000002:camera_rear"} {
		if !strings.Contains(out, want) {
			t.Fatalf("list missing %q: %q", want, out)
		}
	}

	// duplicate -> 409
	_, err = run(t, "--url", u, "device", "add", "--device-id", "34020000001320000001", "--platform", "p1", "--vid", "1", "--channel", "c,camera_left")
	if err == nil || !strings.Contains(err.Error(), "409") || !strings.Contains(err.Error(), "duplicate deviceId") {
		t.Fatalf("dup: %v", err)
	}

	// delete by positional
	out, err = run(t, "--url", u, "device", "delete", "34020000001320000001")
	if err != nil || !strings.Contains(out, "deleted deviceId=34020000001320000001") {
		t.Fatalf("delete: out=%q err=%v", out, err)
	}
	// delete again -> 404, by flag
	_, err = run(t, "--url", u, "device", "delete", "--device-id", "34020000001320000001")
	if err == nil || !strings.Contains(err.Error(), "404") || !strings.Contains(err.Error(), "device not found") {
		t.Fatalf("404: %v", err)
	}
}

func TestDeviceAddFile(t *testing.T) {
	f, u := startFake(t)
	dir := t.TempDir()
	good := filepath.Join(dir, "dev.json")
	raw := `{"deviceId":"d2","platform":"p1","vid":7,"password":"file-pw","channels":[{"channelId":"c1","camera":"camera_left"}]}`
	if err := os.WriteFile(good, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := run(t, "--url", u, "device", "add", "--file", good)
	if err != nil || !strings.Contains(out, "added deviceId=d2") {
		t.Fatalf("file add: out=%q err=%v", out, err)
	}
	if string(f.lastBody) != raw {
		t.Fatalf("body not passed verbatim: %q", f.lastBody)
	}
	if strings.Contains(out, "file-pw") {
		t.Fatalf("password leaked: %q", out)
	}

	_, err = run(t, "--url", u, "device", "add", "--file", good, "--device-id", "x")
	if err == nil || !strings.Contains(err.Error(), "--file 不能和 --device-id") {
		t.Fatalf("file+flag: %v", err)
	}
	_, err = run(t, "--url", u, "device", "add", "--file", good, "--channel", "c,camera_left")
	if err == nil || !strings.Contains(err.Error(), "--file 不能和 --channel") {
		t.Fatalf("file+channel: %v", err)
	}

	bad := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(bad, []byte("{not json"), 0o600)
	_, err = run(t, "--url", u, "device", "add", "--file", bad)
	if err == nil || !strings.Contains(err.Error(), "不是合法 JSON") {
		t.Fatalf("bad json: %v", err)
	}
}

func TestDeviceAddLocalValidation(t *testing.T) {
	_, u := startFake(t)
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"device", "add"}, "缺少 --device-id"},
		{[]string{"device", "add", "--device-id", "d"}, "缺少 --platform"},
		{[]string{"device", "add", "--device-id", "d", "--platform", "p1"}, "--vid 必须 > 0"},
		{[]string{"device", "add", "--device-id", "d", "--platform", "p1", "--vid", "1"}, "缺少 --channel"},
		{[]string{"device", "add", "--device-id", "d", "--platform", "p1", "--vid", "1", "--channel", "c,front"}, "camera 只能是"},
		{[]string{"device", "add", "--device-id", "d", "--platform", "p1", "--vid", "1", "--channel", "onlyid"}, "格式应为"},
	}
	for _, c := range cases {
		_, err := run(t, append([]string{"--url", u}, c.args...)...)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: got %v, want %q", c.args, err, c.want)
		}
	}
}

func TestPlatformLifecycle(t *testing.T) {
	f, u := startFake(t)

	out, err := run(t, "--url", u, "platform", "list")
	if err != nil || !strings.Contains(out, "p1") || !strings.Contains(out, "34020000002000000001") {
		t.Fatalf("list: out=%q err=%v", out, err)
	}

	out, err = run(t, "--url", u, "platform", "add", "--id", "p2", "--host", "10.0.0.2", "--server-id", "34020000002000000002", "--password", "plat-pw")
	if err != nil || !strings.Contains(out, "added id=p2") {
		t.Fatalf("add: out=%q err=%v", out, err)
	}
	if strings.Contains(out, "plat-pw") {
		t.Fatalf("password leaked: %q", out)
	}
	// 未给的数字字段不发送，让 relay 填默认
	var m map[string]any
	_ = json.Unmarshal(f.lastBody, &m)
	for _, k := range []string{"port", "expires", "keepalive", "transport", "domain"} {
		if _, ok := m[k]; ok {
			t.Errorf("unexpected field %s in body %s", k, f.lastBody)
		}
	}
	if !strings.Contains(out, "5060") || !strings.Contains(out, "3600") {
		t.Fatalf("defaults not shown from response: %q", out)
	}

	out, err = run(t, "--url", u, "platform", "add", "--id", "p3", "--host", "10.0.0.3", "--server-id", "s3", "--port", "5070", "--transport", "tcp", "--expires", "1800", "--keepalive", "30", "--domain", "dom")
	if err != nil || !strings.Contains(out, "5070") || !strings.Contains(out, "tcp") {
		t.Fatalf("add p3: out=%q err=%v", out, err)
	}

	_, err = run(t, "--url", u, "platform", "add", "--id", "p4", "--host", "h", "--server-id", "s", "--transport", "sctp")
	if err == nil || !strings.Contains(err.Error(), "udp|tcp") {
		t.Fatalf("transport: %v", err)
	}

	// duplicate 409
	_, err = run(t, "--url", u, "platform", "add", "--id", "p2", "--host", "h", "--server-id", "s")
	if err == nil || !strings.Contains(err.Error(), "409") {
		t.Fatalf("dup: %v", err)
	}

	// in use 409
	_, err = run(t, "--url", u, "device", "add", "--device-id", "d1", "--platform", "p2", "--vid", "5", "--channel", "c1,camera_front")
	if err != nil {
		t.Fatal(err)
	}
	_, err = run(t, "--url", u, "platform", "delete", "p2")
	if err == nil || !strings.Contains(err.Error(), "409") || !strings.Contains(err.Error(), "platform in use") {
		t.Fatalf("in use: %v", err)
	}

	// 404 by flag
	_, err = run(t, "--url", u, "platform", "delete", "--id", "nope")
	if err == nil || !strings.Contains(err.Error(), "404") || !strings.Contains(err.Error(), "platform not found") {
		t.Fatalf("404: %v", err)
	}

	// ok
	out, err = run(t, "--url", u, "platform", "delete", "--id", "p3")
	if err != nil || !strings.Contains(out, "deleted id=p3") {
		t.Fatalf("delete p3: out=%q err=%v", out, err)
	}

	// missing / conflicting id
	_, err = run(t, "--url", u, "platform", "delete")
	if err == nil || !strings.Contains(err.Error(), "缺少 id") {
		t.Fatalf("missing: %v", err)
	}
	_, err = run(t, "--url", u, "platform", "delete", "a", "--id", "b")
	if err == nil || !strings.Contains(err.Error(), "不一致") {
		t.Fatalf("conflict: %v", err)
	}
}

func TestPlatformAddFile(t *testing.T) {
	_, u := startFake(t)
	p := filepath.Join(t.TempDir(), "p.json")
	_ = os.WriteFile(p, []byte(`{"id":"p9","host":"h","serverId":"s"}`), 0o600)
	out, err := run(t, "--url", u, "platform", "add", "--file", p)
	if err != nil || !strings.Contains(out, "added id=p9") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	_, err = run(t, "--url", u, "platform", "add", "--file", p, "--port", "1")
	if err == nil || !strings.Contains(err.Error(), "--file 不能和 --port") {
		t.Fatalf("file+port: %v", err)
	}
}

func TestConnectionFailure(t *testing.T) {
	srv := httptest.NewServer(newFakeRelay())
	u := srv.URL
	srv.Close()
	_, err := run(t, "--url", u, "device", "list")
	if err == nil || !strings.Contains(err.Error(), "连接 relay 失败") {
		t.Fatalf("conn: %v", err)
	}
}

func TestTrailingSlashURLAndEscapedID(t *testing.T) {
	f, u := startFake(t)
	_, err := run(t, "--url", u+"/", "platform", "list")
	if err != nil {
		t.Fatal(err)
	}
	if f.lastPath != "/api/platforms" {
		t.Fatalf("path %q", f.lastPath)
	}
	_, _ = run(t, "--url", u, "device", "delete", "a/b c")
	if f.lastPath != "/api/devices/a%2Fb%20c" {
		t.Fatalf("escaped path %q", f.lastPath)
	}
}

func TestHelp(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"device", "--help"}, {"device", "add", "--help"}, {"device", "delete", "--help"}, {"platform", "list", "--help"}, {"platform", "add", "--help"}, {"platform", "delete", "--help"}} {
		out, err := run(t, args...)
		if err != nil || !strings.Contains(out, "Usage:") {
			t.Errorf("%v: err=%v out=%q", args, err, out)
		}
	}
}
