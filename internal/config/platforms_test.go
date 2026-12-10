package config

import (
	"strings"
	"testing"
)

const platCfg = `
mqtt:
  broker: "tcp://127.0.0.1:1883"

bdrtc:
  address: "http://b"
  token: "t"
zlm:
  api: "http://z"
platforms:
  - id: "p1"
    host: "10.0.0.1"
    serverId: "34020000002000000001"
    password: "shared"
  - id: "p2"
    host: "10.0.0.2"
    port: 15060
    serverId: "35020000002000000001"
    transport: "tcp"
devices:
  - deviceId: "D1"
    platform: "p1"
    vid: 1
    channels:
      - channelId: "c"
        camera: camera_front
  - deviceId: "D2"
    platform: "p2"
    vid: 2
    username: "u2"
    password: "override"
    channels:
      - channelId: "c"
        camera: camera_front
`

func TestParse_ResolvesPlatform(t *testing.T) {
	cfg, err := Parse([]byte(platCfg))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTP.Addr != DefaultHTTPAddr {
		t.Fatalf("http default: %q", cfg.HTTP.Addr)
	}
	d1, d2 := cfg.Devices[0], cfg.Devices[1]
	if d1.SIP.Host != "10.0.0.1" || d1.SIP.Port != 5060 || d1.SIP.Domain != "3402000000" ||
		d1.SIP.Transport != "udp" || d1.SIP.Expires != 3600 || d1.SIP.Keepalive != 60 ||
		d1.SIP.Username != "D1" || d1.SIP.Password != "shared" {
		t.Fatalf("d1 resolved: %+v", d1.SIP)
	}
	if d2.SIP.Host != "10.0.0.2" || d2.SIP.Port != 15060 || d2.SIP.Transport != "tcp" ||
		d2.SIP.Username != "u2" || d2.SIP.Password != "override" {
		t.Fatalf("d2 resolved: %+v", d2.SIP)
	}
}

func TestParse_UnknownPlatform(t *testing.T) {
	src := strings.Replace(platCfg, `platform: "p2"`, `platform: "nope"`, 1)
	if _, err := Parse([]byte(src)); err == nil || !strings.Contains(err.Error(), "unknown platform") {
		t.Fatalf("want unknown platform error, got %v", err)
	}
}

func TestParse_LegacyInlineSIPRejected(t *testing.T) {
	src := strings.Replace(platCfg, `    platform: "p1"`, "    sip:\n      host: x", 1)
	if _, err := Parse([]byte(src)); err == nil || !strings.Contains(err.Error(), "no longer supported") {
		t.Fatalf("want legacy sip error, got %v", err)
	}
}

func TestParse_DuplicateVid(t *testing.T) {
	src := strings.Replace(platCfg, "    vid: 2\n", "    vid: 1\n", 1)
	if _, err := Parse([]byte(src)); err == nil || !strings.Contains(err.Error(), "duplicate vid") {
		t.Fatalf("want duplicate vid error, got %v", err)
	}
}

func TestExampleConfigLoads(t *testing.T) {
	if _, err := Load("../../config.example.yaml"); err != nil {
		t.Fatal(err)
	}
}

func TestParse_MQTTBrokerRequired(t *testing.T) {
	for _, repl := range []string{"", "mqtt:\n", "mqtt:\n  broker: \"\"\n", "mqtt:\n  broker: \"  \"\n"} {
		src := strings.Replace(platCfg, "mqtt:\n  broker: \"tcp://127.0.0.1:1883\"\n", repl, 1)
		if src == platCfg {
			t.Fatal("fixture mqtt block not replaced")
		}
		if _, err := Parse([]byte(src)); err == nil || !strings.Contains(err.Error(), "mqtt.broker is required") {
			t.Fatalf("repl %q: want mqtt.broker required, got %v", repl, err)
		}
	}
}

func TestParse_MQTTAuthOptional(t *testing.T) {
	cfg, err := Parse([]byte(platCfg))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MQTT.Broker != "tcp://127.0.0.1:1883" || cfg.MQTT.Username != "" || cfg.MQTT.Password != "" {
		t.Fatalf("mqtt: %+v", cfg.MQTT)
	}
	src := strings.Replace(platCfg, "  broker: \"tcp://127.0.0.1:1883\"\n", "  broker: \"tcp://127.0.0.1:1883\"\n  username: \"u\"\n  password: \"p\"\n", 1)
	cfg, err = Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MQTT.Username != "u" || cfg.MQTT.Password != "p" {
		t.Fatalf("mqtt auth: %+v", cfg.MQTT)
	}
}
