package config

import (
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// Config is the top-level YAML configuration.
type Config struct {
	BDRtc  BDRtcConfig  `yaml:"bdrtc"`
	Listen ListenConfig `yaml:"listen"`
	HTTP   HTTPConfig   `yaml:"http"`
	ZLM    ZLMConfig    `yaml:"zlm"`
	MQTT   MQTTConfig   `yaml:"mqtt"`

	Platforms []PlatformConfig `yaml:"platforms"`
	Devices   []DeviceConfig   `yaml:"devices"`
}

// HTTPConfig is the device-management HTTP API listener (no auth).
type HTTPConfig struct {
	Addr string `yaml:"addr"` // default 0.0.0.0:18080
}

// MQTTConfig is the broker used by the vehicle-online monitor.
type MQTTConfig struct {
	Broker   string `yaml:"broker"`             // e.g. tcp://127.0.0.1:1883; required
	Username string `yaml:"username,omitempty"` // optional; auth is used if username or password is set
	Password string `yaml:"password,omitempty"` // optional
}

// DefaultHTTPAddr is used when http.addr is empty.
const DefaultHTTPAddr = "0.0.0.0:18080"

// PlatformConfig is an upper GB28181 platform shared by one or more devices.
type PlatformConfig struct {
	ID        string `yaml:"id"`
	Host      string `yaml:"host"`      // upper platform SIP host
	Port      int    `yaml:"port"`      // default 5060
	ServerID  string `yaml:"serverId"`  // REGISTER Request-URI user
	Domain    string `yaml:"domain"`    // default first 10 chars of serverId
	Transport string `yaml:"transport"` // udp | tcp, default udp
	Expires   int    `yaml:"expires"`   // REGISTER expires seconds, default 3600
	Keepalive int    `yaml:"keepalive"` // Keepalive interval seconds, default 60
	Password  string `yaml:"password"`  // shared digest password; a device may override
}

// BDRtcConfig is the HTTP API used to open a vehicle camera and obtain an FLV URL.
type BDRtcConfig struct {
	Address string `yaml:"address"`
	Token   string `yaml:"token"`
}

type ListenConfig struct {
	Host       string `yaml:"host"`       // bind address, e.g. 0.0.0.0
	Port       int    `yaml:"port"`       // SIP listen port
	PublicHost string `yaml:"publicHost"` // advertised Contact/SDP host
}

type ZLMConfig struct {
	API    string `yaml:"api"`    // e.g. http://127.0.0.1:80
	Secret string `yaml:"secret"` // ZLM HTTP API secret
	VHost  string `yaml:"vhost"`  // default __defaultVhost__
	App    string `yaml:"app"`    // media app name, default gb28181
}

type DeviceConfig struct {
	DeviceID string          `yaml:"deviceId" json:"deviceId"`
	Platform string          `yaml:"platform" json:"platform"` // platforms[].id
	Vid      int             `yaml:"vid" json:"vid"`
	Name     string          `yaml:"name,omitempty" json:"name,omitempty"`
	Username string          `yaml:"username,omitempty" json:"username,omitempty"` // digest user; empty => deviceId
	Password string          `yaml:"password,omitempty" json:"password,omitempty"` // overrides platforms[].password
	Channels []ChannelConfig `yaml:"channels" json:"channels"`

	// SIP is the resolved runtime SIP config (platform + device credentials). Not serialized.
	SIP DeviceSIPConfig `yaml:"-" json:"-"`
}

type DeviceSIPConfig struct {
	Host       string `yaml:"host"`
	Port       int    `yaml:"port"`
	ServerID   string `yaml:"serverId"`
	Domain     string `yaml:"domain"`
	Username   string `yaml:"username"` // digest user; empty => deviceId
	Password   string `yaml:"password"`
	Transport  string `yaml:"transport"`  // udp | tcp
	Expires    int    `yaml:"expires"`    // REGISTER expires seconds
	Keepalive  int    `yaml:"keepalive"`  // Keepalive MESSAGE interval seconds
	RegisterID string `yaml:"registerId"` // deprecated/ignored; REGISTER Request-URI is always serverId@domain
}

type ChannelConfig struct {
	ChannelID string `yaml:"channelId" json:"channelId"`
	Name      string `yaml:"name,omitempty" json:"name,omitempty"`
	// Camera is the bdrtc cameraType: camera_front | camera_left | camera_right | camera_rear.
	// The FLV URL is fetched at INVITE time, not stored here.
	Camera string `yaml:"camera" json:"camera"`
}

// Load reads and validates a YAML config file.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(raw)
}

// Parse parses and validates YAML config bytes.
func Parse(raw []byte) (*Config, error) {
	if err := rejectLegacyDeviceSIP(raw); err != nil {
		return nil, err
	}
	var cfg Config
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("parse yaml: %w", err)
	}
	cfg.applyDefaults()
	if err := cfg.ResolveDevices(); err != nil {
		return nil, err
	}
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// rejectLegacyDeviceSIP fails fast on the old devices[].sip inline form, which
// would otherwise be silently ignored (platform fields would be missing).
func rejectLegacyDeviceSIP(raw []byte) error {
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil // reported by the main unmarshal
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil
	}
	root := doc.Content[0]
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value != "devices" || root.Content[i+1].Kind != yaml.SequenceNode {
			continue
		}
		for _, it := range root.Content[i+1].Content {
			if it.Kind != yaml.MappingNode {
				continue
			}
			for j := 0; j+1 < len(it.Content); j += 2 {
				if it.Content[j].Value == "sip" {
					return fmt.Errorf("devices[].sip (line %d) is no longer supported: move platform fields to platforms[] and reference it with devices[].platform", it.Content[j].Line)
				}
			}
		}
	}
	return nil
}

func (c *Config) applyDefaults() {
	if c.Listen.Host == "" {
		c.Listen.Host = "0.0.0.0"
	}
	if c.Listen.Port == 0 {
		c.Listen.Port = 5060
	}
	if c.Listen.PublicHost == "" {
		if c.Listen.Host != "0.0.0.0" && c.Listen.Host != "::" {
			c.Listen.PublicHost = c.Listen.Host
		} else {
			c.Listen.PublicHost = "127.0.0.1"
		}
	}
	if c.HTTP.Addr == "" {
		c.HTTP.Addr = DefaultHTTPAddr
	}
	if c.ZLM.VHost == "" {
		c.ZLM.VHost = "__defaultVhost__"
	}
	if c.ZLM.App == "" {
		c.ZLM.App = "gb28181"
	}
	for i := range c.Platforms {
		applyPlatformDefaults(&c.Platforms[i])
	}
}

func applyPlatformDefaults(p *PlatformConfig) {
	if p.Port == 0 {
		p.Port = 5060
	}
	if p.Transport == "" {
		p.Transport = "udp"
	}
	p.Transport = strings.ToLower(p.Transport)
	if p.Expires <= 0 {
		p.Expires = 3600
	}
	if p.Keepalive <= 0 {
		p.Keepalive = 60
	}
	if p.Domain == "" && len(p.ServerID) >= 10 {
		p.Domain = p.ServerID[:10]
	}
}

// Platform returns the platform with the given id.
func (c *Config) Platform(id string) (PlatformConfig, bool) {
	for _, p := range c.Platforms {
		if p.ID == id {
			return p, true
		}
	}
	return PlatformConfig{}, false
}

// ResolveDevice fills d.SIP (runtime) and device defaults from the referenced platform.
// Device password overrides the platform password; username defaults to deviceId.
func (c *Config) ResolveDevice(d *DeviceConfig) error {
	if d.Platform == "" {
		return fmt.Errorf("device %q: platform is required", d.DeviceID)
	}
	p, ok := c.Platform(d.Platform)
	if !ok {
		return fmt.Errorf("device %q: unknown platform %q", d.DeviceID, d.Platform)
	}
	applyPlatformDefaults(&p)
	user := d.Username
	if user == "" {
		user = d.DeviceID
	}
	pass := d.Password
	if pass == "" {
		pass = p.Password
	}
	d.SIP = DeviceSIPConfig{
		Host:      p.Host,
		Port:      p.Port,
		ServerID:  p.ServerID,
		Domain:    p.Domain,
		Username:  user,
		Password:  pass,
		Transport: p.Transport,
		Expires:   p.Expires,
		Keepalive: p.Keepalive,
	}
	if d.Name == "" {
		d.Name = d.DeviceID
	}
	for j := range d.Channels {
		if d.Channels[j].Name == "" {
			d.Channels[j].Name = d.Channels[j].ChannelID
		}
	}
	return nil
}

// ResolveDevices resolves every device against platforms[].
func (c *Config) ResolveDevices() error {
	for i := range c.Devices {
		if err := c.ResolveDevice(&c.Devices[i]); err != nil {
			return err
		}
	}
	return nil
}

func (c *Config) validate() error {
	if c.BDRtc.Address == "" {
		return fmt.Errorf("bdrtc.address is required")
	}
	if c.BDRtc.Token == "" {
		return fmt.Errorf("bdrtc.token is required")
	}
	if c.ZLM.API == "" {
		return fmt.Errorf("zlm.api is required")
	}
	if strings.TrimSpace(c.MQTT.Broker) == "" {
		return fmt.Errorf("mqtt.broker is required")
	}
	seenPlat := map[string]struct{}{}
	for i, p := range c.Platforms {
		if p.ID == "" {
			return fmt.Errorf("platforms[%d].id is required", i)
		}
		if _, ok := seenPlat[p.ID]; ok {
			return fmt.Errorf("duplicate platform id %q", p.ID)
		}
		seenPlat[p.ID] = struct{}{}
		if p.Host == "" {
			return fmt.Errorf("platforms[%d] (%s).host is required", i, p.ID)
		}
		if p.ServerID == "" {
			return fmt.Errorf("platforms[%d] (%s).serverId is required", i, p.ID)
		}
		if p.Transport != "udp" && p.Transport != "tcp" {
			return fmt.Errorf("platforms[%d] (%s).transport must be udp|tcp", i, p.ID)
		}
	}
	// devices[] may be empty: all devices can be removed through the HTTP API.
	seenDev := map[string]struct{}{}
	seenVid := map[int]struct{}{}
	for i := range c.Devices {
		if err := ValidateDevice(&c.Devices[i], i); err != nil {
			return err
		}
		d := c.Devices[i]
		if _, ok := seenDev[d.DeviceID]; ok {
			return fmt.Errorf("duplicate deviceId %q", d.DeviceID)
		}
		seenDev[d.DeviceID] = struct{}{}
		if _, ok := seenVid[d.Vid]; ok {
			return fmt.Errorf("duplicate vid %d", d.Vid)
		}
		seenVid[d.Vid] = struct{}{}
	}
	return nil
}

// ValidateDevice checks one resolved device (platform reference must already be resolved).
func ValidateDevice(d *DeviceConfig, i int) error {
	if d.DeviceID == "" {
		return fmt.Errorf("devices[%d].deviceId is required", i)
	}
	if d.Vid <= 0 {
		return fmt.Errorf("devices[%d].vid is required", i)
	}
	if d.SIP.Password == "" {
		return fmt.Errorf("devices[%d] (%s): password is required (platforms[%s].password or devices[].password)", i, d.DeviceID, d.Platform)
	}
	if len(d.Channels) == 0 {
		return fmt.Errorf("devices[%d].channels must not be empty", i)
	}
	// channelId uniqueness is per-device only; the same channelId may appear
	// under different devices (SIP routing prefers deviceId, see sipua.lookupByRequestURI).
	seenCh := map[string]struct{}{}
	for j, ch := range d.Channels {
		if ch.ChannelID == "" {
			return fmt.Errorf("devices[%d].channels[%d].channelId is required", i, j)
		}
		if !validCamera(ch.Camera) {
			return fmt.Errorf("devices[%d].channels[%d].camera must be camera_front|camera_left|camera_right|camera_rear", i, j)
		}
		if _, ok := seenCh[ch.ChannelID]; ok {
			return fmt.Errorf("devices[%d]: duplicate channelId %q", i, ch.ChannelID)
		}
		seenCh[ch.ChannelID] = struct{}{}
	}
	return nil
}

func validCamera(s string) bool {
	switch s {
	case "camera_front", "camera_left", "camera_right", "camera_rear":
		return true
	default:
		return false
	}
}

// ListenAddr returns host:port for SIP bind.
func (c *Config) ListenAddr() string {
	return fmt.Sprintf("%s:%d", c.Listen.Host, c.Listen.Port)
}

// ApplyPlatformDefaults fills port/transport/expires/keepalive/domain defaults
// for one platform (same rules as Load).
func ApplyPlatformDefaults(p *PlatformConfig) { applyPlatformDefaults(p) }

// ValidatePlatform checks one platform's own fields (id, host, serverId,
// transport). Defaults should be applied first.
func ValidatePlatform(p *PlatformConfig) error {
	if p.ID == "" {
		return fmt.Errorf("platform id is required")
	}
	if p.Host == "" {
		return fmt.Errorf("platform %q: host is required", p.ID)
	}
	if p.ServerID == "" {
		return fmt.Errorf("platform %q: serverId is required", p.ID)
	}
	if p.Transport != "udp" && p.Transport != "tcp" {
		return fmt.Errorf("platform %q: transport must be udp|tcp", p.ID)
	}
	return nil
}
