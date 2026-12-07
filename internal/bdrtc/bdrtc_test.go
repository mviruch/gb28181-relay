package bdrtc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestStartLiveStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bd/startLiveOneCamera" {
			t.Errorf("path %s", r.URL.Path)
		}
		if r.Method != http.MethodPost {
			t.Errorf("method %s", r.Method)
		}
		q := r.URL.Query()
		if q.Get("identify") != "tok" || q.Get("vin") != "42" || q.Get("cameraType") != "camera_front" {
			t.Errorf("query %s", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"flv":"http://cam/live.flv","rtmp":"rtmp://cam/live"}}`))
	}))
	defer srv.Close()

	Init(srv.URL, "tok")
	live, err := StartLiveStream(context.Background(), 42, CameraFront)
	if err != nil {
		t.Fatal(err)
	}
	if live.Flv != "http://cam/live.flv" {
		t.Fatalf("flv %q", live.Flv)
	}
}

func TestStartLiveStream_APIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"code":1,"msg":"vehicle offline","data":{}}`))
	}))
	defer srv.Close()

	Init(srv.URL, "tok")
	_, err := StartLiveStream(context.Background(), 7, CameraRear)
	if err == nil {
		t.Fatal("expected error")
	}
}
