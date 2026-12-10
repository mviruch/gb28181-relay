package gmqt

import (
	"errors"
	"log"
	"time"
)

var (
	ErrTimeout = errors.New("timeout")
)

// 阻塞直到连接成功
func BlockUntilConnected(opts ...Option) Client {
	// 确保开启了重连
	opts = append(opts, func(opt *ClientOptions) {
		opt.SetConnectRetry(true)
	})
	c, tok := Connect(opts...)
	tok.Wait()

	log.Printf("mqtt %v err: %v", c.IsConnected(), tok.Error())

	return c
}

func WaitTimeout(tok Token, duration time.Duration) error {
	if !tok.WaitTimeout(duration) {
		return ErrTimeout
	}

	return tok.Error()
}

func Wait(tok Token) error {
	tok.Wait()

	return tok.Error()
}
