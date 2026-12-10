package monitor

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/mviruch/gb28181-relay/internal/config"
	"github.com/mviruch/gb28181-relay/internal/gmqt"
)

const (
	topicPrefix  = "remote_control_state_"
	offlineAfter = 2 * time.Minute
)

type Monitor struct {
	mu    sync.RWMutex
	once  sync.Once
	subMu sync.Mutex // 串行动态订阅和重连重订
	vids  map[string]time.Time
	cli   gmqt.Client
	mqtt  config.MQTTConfig
}

// New creates a monitor that connects to the broker in cfg (see Connect).
func New(cfg config.MQTTConfig) *Monitor {
	return &Monitor{vids: make(map[string]time.Time), mqtt: cfg}
}

func (v *Monitor) options() []gmqt.Option {
	opts := []gmqt.Option{
		gmqt.BaseOpt(),
		gmqt.WithBroker(v.mqtt.Broker),
		gmqt.WithBasicClientID("gb28181-relay"),
		gmqt.WithOnConnect(v.onConnect),
		gmqt.WithMessageHandler(v.onMessage),
	}
	if v.mqtt.Username != "" || v.mqtt.Password != "" {
		opts = append(opts, gmqt.WithAuth(v.mqtt.Username, v.mqtt.Password))
	}
	return opts
}

// Connect blocks until the MQTT broker is connected. main refuses to start when
// mqtt.broker is empty, so this does not wait forever on a missing broker.
func (v *Monitor) Connect() {
	v.once.Do(func() {
		v.cli = gmqt.BlockUntilConnected(v.options()...)
	})
}

func (v *Monitor) onConnect(c gmqt.Client) {
	v.subMu.Lock()
	defer v.subMu.Unlock()

	v.mu.Lock()
	topics := v.topicsLocked()
	v.mu.Unlock()

	if len(topics) == 0 {
		return // 空的 SubscribeMultiple 可能把连接弄断
	}
	c.SubscribeMultiple(topics, nil)
}

func (v *Monitor) onMessage(_ gmqt.Client, m gmqt.Message) {
	vid, ok := strings.CutPrefix(m.Topic(), topicPrefix)
	if !ok || vid == "" {
		return
	}
	now := time.Now()
	v.mu.Lock()
	defer v.mu.Unlock()
	if _, exists := v.vids[vid]; !exists {
		return
	}
	v.vids[vid] = now
}

func (v *Monitor) AddVehicle(vid string) error {
	if vid == "" {
		return fmt.Errorf("empty vid")
	}
	v.subMu.Lock()
	defer v.subMu.Unlock()

	v.mu.Lock()
	if _, exists := v.vids[vid]; exists {
		v.mu.Unlock()
		return nil
	}
	v.vids[vid] = time.Time{}
	cli := v.cli
	v.mu.Unlock()

	if cli != nil && cli.IsConnected() {
		cli.SubscribeMultiple(map[string]byte{topicPrefix + vid: 0}, nil)
	}
	return nil
}

func (v *Monitor) RemoveVehicle(vid string) {
	v.subMu.Lock()
	defer v.subMu.Unlock()

	v.mu.Lock()
	_, exists := v.vids[vid]
	delete(v.vids, vid)
	cli := v.cli
	v.mu.Unlock()

	if exists && cli != nil && cli.IsConnected() {
		cli.Unsubscribe(topicPrefix + vid)
	}
}

type Status struct {
	VID      string
	Online   bool
	LastSeen time.Time // 零值：从未收到
}

func (v *Monitor) Online(vid string) bool {
	v.mu.RLock()
	defer v.mu.RUnlock()
	last, ok := v.vids[vid]
	if !ok {
		return false
	}
	return isOnline(last, time.Now())
}

func (v *Monitor) List() []Status {
	now := time.Now()
	v.mu.RLock()
	defer v.mu.RUnlock()
	out := make([]Status, 0, len(v.vids))
	for vid, last := range v.vids {
		out = append(out, Status{VID: vid, Online: isOnline(last, now), LastSeen: last})
	}
	return out
}

func (v *Monitor) topicsLocked() map[string]byte {
	topics := make(map[string]byte, len(v.vids))
	for vid := range v.vids {
		topics[topicPrefix+vid] = 0
	}
	return topics
}

func isOnline(last, now time.Time) bool {
	if last.IsZero() {
		return false
	}
	return now.Sub(last) <= offlineAfter
}
