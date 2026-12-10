package gmqt

import (
	"encoding/json"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

var _ Token = &errToken{}

type client struct {
	mqtt.Client
}

type errToken struct {
	err error
}

func adaptHandler(c *client, callback MessageHandler) mqtt.MessageHandler {
	if callback == nil {
		return nil
	}
	return func(_ mqtt.Client, msg mqtt.Message) {
		callback(c, msg)
	}
}

func WithQos(qos byte) PublishOption {
	return func(po *PublishOptions) {
		po.qos = qos
	}
}

func WithRetained(retained bool) PublishOption {
	return func(po *PublishOptions) {
		po.retained = retained
	}
}

// 为了封装这一层啊，没办法
func (c *client) Subscribe(topic string, qos byte, callback MessageHandler) Token {
	return c.Client.Subscribe(topic, qos, adaptHandler(c, callback))
}

func (c *client) SubscribeMultiple(filters map[string]byte, callback MessageHandler) Token {
	return c.Client.SubscribeMultiple(filters, adaptHandler(c, callback))
}

func (c *client) AddRoute(topic string, callback MessageHandler) {
	c.Client.AddRoute(topic, adaptHandler(c, callback))
}

func (c *client) Publish(topic string, qos byte, retained bool, payload interface{}) Token {
	return c.Client.Publish(topic, qos, retained, payload)
}

func (c *client) PublishJson(topic string, data any, opts ...PublishOption) ([]byte, Token) {
	jsonData, err := json.Marshal(data)
	if err != nil {
		return nil, &errToken{
			err: err,
		}
	}

	var opt PublishOptions
	for _, of := range opts {
		of(&opt)
	}

	token := c.Publish(topic, opt.qos, opt.retained, jsonData)
	return jsonData, token
}

func (v *errToken) Wait() bool {
	return true
}

func (v *errToken) WaitTimeout(time.Duration) bool {
	return true
}

func (v *errToken) Done() <-chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}

func (v *errToken) Error() error {
	return v.err
}
