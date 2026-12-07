package bdrtc

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-resty/resty/v2"
)

const (
	CameraFront CameraDirection = "camera_front"
	CameraLeft  CameraDirection = "camera_left"
	CameraRight CameraDirection = "camera_right"
	CameraRear  CameraDirection = "camera_rear"
)

var (
	mu    sync.Mutex
	r     *resty.Client
	token string
)

type CameraDirection string

type LiveStream struct {
	Flv  string `json:"flv"`
	Rtmp string `json:"rtmp"`
}

// Init configures the bdrtc HTTP client. Call once at startup before StartLiveStream.
func Init(address, identify string) {
	mu.Lock()
	defer mu.Unlock()
	token = identify
	r = resty.New().
		SetBaseURL(strings.TrimRight(address, "/")).
		SetTimeout(15 * time.Second)
	slog.Info("bdrtc client", "address", strings.TrimRight(address, "/"))
}

// StartLiveStream asks bdrtc to open one camera and returns its play URLs.
func StartLiveStream(ctx context.Context, vid int, dir CameraDirection) (LiveStream, error) {
	mu.Lock()
	client := r
	identify := token
	mu.Unlock()
	if client == nil {
		return LiveStream{}, fmt.Errorf("bdrtc: not initialized")
	}

	var resp struct {
		Code int        `json:"code"`
		Msg  string     `json:"msg"`
		Data LiveStream `json:"data"`
	}

	slog.Info("bdrtc startLiveOneCamera", "vid", vid, "camera", dir)

	response, err := client.R().SetQueryParams(map[string]string{
		"identify":   identify,
		"vin":        strconv.Itoa(vid),
		"cameraType": string(dir),
	}).SetContext(ctx).SetResult(&resp).Post("/bd/startLiveOneCamera")
	if err != nil {
		// 可能车辆没开机、没权限，或网络失败。
		slog.Error("bdrtc startLiveOneCamera", "vid", vid, "camera", dir, "err", err)
		return LiveStream{}, fmt.Errorf("startLiveOneCamera: %w", err)
	}
	if response.IsError() {
		return LiveStream{}, fmt.Errorf("startLiveOneCamera: http %d", response.StatusCode())
	}
	if resp.Code != 0 {
		return LiveStream{}, fmt.Errorf("startLiveOneCamera code: %d, msg: %s", resp.Code, resp.Msg)
	}
	if resp.Data.Flv == "" {
		return LiveStream{}, fmt.Errorf("startLiveOneCamera: empty flv")
	}

	slog.Info("bdrtc live", "vid", vid, "camera", dir, "flv", resp.Data.Flv)
	return resp.Data, nil
}
