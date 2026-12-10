package gmqt

import (
	"crypto/tls"
	"fmt"
	"os"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

type ClientOptions struct {
	*mqtt.ClientOptions
	OnConnect             func(Client)
	DefaultPublishHandler MessageHandler
}

type Option = func(opt *ClientOptions)

func BaseOpt() Option {
	return func(opt *ClientOptions) {
		opt.SetKeepAlive(60 * time.Second).
			SetPingTimeout(3 * time.Second).
			SetConnectRetry(true).
			SetAutoReconnect(true)
	}
}

func WithCredentialsProvider(f func() (string, string)) Option {
	return func(opt *ClientOptions) {
		opt.SetCredentialsProvider(f)
	}
}

func WithKeepAlive(k time.Duration) Option {
	return func(opt *ClientOptions) {
		opt.SetKeepAlive(k)
	}
}

func WithPingTimeout(k time.Duration) Option {
	return func(opt *ClientOptions) {
		opt.SetPingTimeout(k)
	}
}

func WithConnectRetry(r bool) Option {
	return func(opt *ClientOptions) {
		opt.SetConnectRetry(r)
	}
}

func WithAutoReconnect(r bool) Option {
	return func(opt *ClientOptions) {
		opt.SetAutoReconnect(r)
	}
}

func WithBroker(broker string) Option {
	return func(opt *ClientOptions) {
		opt.AddBroker(broker)
	}
}

func WithBasicClientID(name string) Option {
	hostname, err := os.Hostname()
	if nil != err {
		fmt.Print("Error: " + err.Error())
		hostname = "unknown"
	}
	mqttId := fmt.Sprintf("moria_go_%s_gmqt_%s_%d", name, hostname, time.Now().UnixNano()/1e6)
	return WithClientID(mqttId)
}

func WithClientID(clientID string) Option {
	return func(opt *ClientOptions) {
		opt.SetClientID(clientID)
	}
}

func WithAuth(username, password string) Option {
	return func(opt *ClientOptions) {
		opt.SetUsername(username).SetPassword(password)
	}
}

func WithOnConnect(f OnConnectHandler) Option {
	return func(opt *ClientOptions) {
		opt.OnConnect = f
	}
}

func WithMessageHandler(f MessageHandler) Option {
	return func(opt *ClientOptions) {
		opt.DefaultPublishHandler = f
	}
}

func WithSSL(t *tls.Config) Option {
	return func(opt *ClientOptions) {
		opt.SetTLSConfig(t)
	}
}

func Connect(opts ...Option) (Client, Token) {
	c_ := &client{}

	opt := &ClientOptions{
		ClientOptions: mqtt.NewClientOptions(),
	}
	for _, o := range opts {
		o(opt)
	}

	if opt.OnConnect != nil {
		opt.ClientOptions.OnConnect = func(c mqtt.Client) {
			opt.OnConnect(c_)
		}
	}
	if opt.DefaultPublishHandler != nil {
		opt.SetDefaultPublishHandler(adaptHandler(c_, opt.DefaultPublishHandler))
	}
	c := mqtt.NewClient(opt.ClientOptions)

	c_.Client = c

	tok := c_.Connect()

	return c_, tok
}
