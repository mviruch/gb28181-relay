package config

import (
	"gopkg.in/yaml.v3"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sample = `# top comment

mqtt:
  broker: "tcp://127.0.0.1:1883"

bdrtc:
  address: "http://127.0.0.1:8088"
  token: "t"

zlm:
  api: "http://127.0.0.1:80"

platforms:
  - id: "p1"
    host: "10.0.0.1"
    serverId: "34020000002000000001"
    password: "pw"

# devices section
devices:
  # doc for A
  - deviceId: "A"
    platform: "p1"
    vid: 1
    channels:
      - channelId: "c1"
        camera: camera_front

  # doc for B
  - deviceId: "B"
    platform: "p1"
    vid: 2
    channels:
      - channelId: "c1"
        camera: camera_rear

other:
  k: v
`

func newDev(id string, vid int) DeviceConfig {
	return DeviceConfig{DeviceID: id, Platform: "p1", Vid: vid, Channels: []ChannelConfig{{ChannelID: "c1", Camera: "camera_front"}}}
}

func edit(t *testing.T, src string, fn func(f *devicesFile)) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := loadDevicesFile(p)
	if err != nil {
		t.Fatal(err)
	}
	fn(f)
	return string(f.bytes())
}

func TestAppendDevice_KeepsCommentsAndFollowingSections(t *testing.T) {
	out := edit(t, sample, func(f *devicesFile) {
		if err := f.AppendDevice(newDev("C", 3)); err != nil {
			t.Fatal(err)
		}
	})
	want := strings.Replace(sample, "        camera: camera_rear\n\nother:", `        camera: camera_rear
  - deviceId: "C"
    platform: "p1"
    vid: 3
    channels:
      - channelId: "c1"
        camera: camera_front

other:`, 1)
	norm := func(s string) string { return strings.ReplaceAll(s, `"camera_front"`, "camera_front") }
	if norm(out) != norm(want) {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
	cfg, err := Parse([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Devices) != 3 || cfg.Devices[2].DeviceID != "C" || cfg.Devices[2].SIP.Host != "10.0.0.1" {
		t.Fatalf("reload: %+v", cfg.Devices)
	}
}

func TestRemoveDevice_MiddleAndLast(t *testing.T) {
	out := edit(t, sample, func(f *devicesFile) {
		if !f.RemoveItem("deviceId", "A") {
			t.Fatal("A not found")
		}
	})
	if strings.Contains(out, `deviceId: "A"`) {
		t.Fatalf("A still present:\n%s", out)
	}
	for _, keep := range []string{"# top comment", "# devices section", "# doc for A", "# doc for B", `deviceId: "B"`, "other:\n  k: v"} {
		if !strings.Contains(out, keep) {
			t.Fatalf("lost %q:\n%s", keep, out)
		}
	}
	out2 := edit(t, out, func(f *devicesFile) {
		if !f.RemoveItem("deviceId", "B") {
			t.Fatal("B not found")
		}
	})
	cfg, err := Parse([]byte(out2))
	if err != nil {
		t.Fatalf("empty devices must load: %v\n%s", err, out2)
	}
	if len(cfg.Devices) != 0 {
		t.Fatalf("want 0 devices, got %d\n%s", len(cfg.Devices), out2)
	}
	if !strings.Contains(out2, "other:\n  k: v") {
		t.Fatalf("lost other:\n%s", out2)
	}
}

func TestAppendDevice_EmptyAndFlowAndMissing(t *testing.T) {
	for _, src := range []string{
		"zlm:\n  api: x\ndevices: []\n",
		"zlm:\n  api: x\ndevices:\n",
		"zlm:\n  api: x\n",
	} {
		out := edit(t, src, func(f *devicesFile) {
			if err := f.AppendDevice(newDev("A", 1)); err != nil {
				t.Fatal(err)
			}
		})
		var doc struct {
			Devices []DeviceConfig `yaml:"devices"`
		}
		if err := yaml.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatalf("src %q: %v\n%s", src, err, out)
		}
		if len(doc.Devices) != 1 || doc.Devices[0].DeviceID != "A" {
			t.Fatalf("src %q: got %+v\n%s", src, doc.Devices, out)
		}
	}
}

func TestAppendRemove_ExampleConfig(t *testing.T) {
	out := edit(t, func() string {
		b, _ := os.ReadFile("../../config.example.yaml")
		return string(b)
	}(), func(f *devicesFile) {
		if err := f.AppendDevice(DeviceConfig{DeviceID: "34020000001320000002", Platform: "p1", Vid: 10002, Channels: []ChannelConfig{{ChannelID: "x", Name: "后", Camera: "camera_rear"}}}); err != nil {
			t.Fatal(err)
		}
	})
	t.Log("\n" + out)
	out2 := edit(t, out, func(f *devicesFile) {
		if !f.RemoveItem("deviceId", "34020000001320000001") || !f.RemoveItem("deviceId", "34020000001320000002") {
			t.Fatal("remove failed")
		}
	})
	t.Log("\n" + out2)
	if _, err := Parse([]byte(out2)); err != nil {
		t.Fatal(err)
	}
}
