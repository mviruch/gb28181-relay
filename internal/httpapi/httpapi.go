// Package httpapi exposes device management over HTTP (no auth).
//
//	GET    /api/devices
//	POST   /api/devices
//	DELETE /api/devices/{deviceId}
package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/mviruch/gb28181-relay/internal/config"
	"github.com/mviruch/gb28181-relay/internal/devmgr"
)

type Server struct {
	mgr *devmgr.Manager
	log *slog.Logger
}

func New(mgr *devmgr.Manager, log *slog.Logger) *Server {
	if log == nil {
		log = slog.Default()
	}
	return &Server{mgr: mgr, log: log}
}

func (s *Server) Handler() http.Handler {
	// Release mode: no startup debug banner (gin.New has no access logger either).
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	// Match net/http ServeMux routing: no trailing-slash redirect, 405 for a
	// known path with the wrong method, and keep encoded slashes (%2F) inside
	// one path segment.
	r.RedirectTrailingSlash = false
	r.HandleMethodNotAllowed = true
	r.UseEscapedPath = true
	r.GET("/api/devices", s.list)
	r.POST("/api/devices", s.add)
	r.DELETE("/api/devices/:deviceId", s.remove)
	return r
}

// deviceDTO mirrors the YAML device fields. Passwords are never returned.
type deviceDTO struct {
	DeviceID string                 `json:"deviceId"`
	Platform string                 `json:"platform"`
	Vid      int                    `json:"vid"`
	Name     string                 `json:"name,omitempty"`
	Username string                 `json:"username,omitempty"`
	Channels []config.ChannelConfig `json:"channels"`

	RegOK         bool `json:"regOK"`
	Registering   bool `json:"registering"`
	VehicleOnline bool `json:"vehicleOnline"`
}

func toDTO(v devmgr.DeviceView) deviceDTO {
	chs := v.Config.Channels
	if chs == nil {
		chs = []config.ChannelConfig{}
	}
	return deviceDTO{
		DeviceID:      v.Config.DeviceID,
		Platform:      v.Config.Platform,
		Vid:           v.Config.Vid,
		Name:          v.Config.Name,
		Username:      v.Config.Username,
		Channels:      chs,
		RegOK:         v.RegOK,
		Registering:   v.Registering,
		VehicleOnline: v.VehicleOnline,
	}
}

// writeJSON uses encoding/json directly (not gin's c.JSON) so the body bytes,
// including the trailing newline, stay identical to the previous implementation.
func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func (s *Server) list(c *gin.Context) {
	w := c.Writer
	views := s.mgr.List()
	out := make([]deviceDTO, 0, len(views))
	for _, v := range views {
		out = append(out, toDTO(v))
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": out})
}

func (s *Server) add(c *gin.Context) {
	w := c.Writer
	var dev config.DeviceConfig
	dec := json.NewDecoder(io.LimitReader(c.Request.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&dev); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	view, err := s.mgr.Add(dev)
	if err != nil {
		switch {
		case errors.Is(err, devmgr.ErrDuplicateDeviceID), errors.Is(err, devmgr.ErrDuplicateVid):
			writeErr(w, http.StatusConflict, err.Error())
		case errors.Is(err, devmgr.ErrInvalid):
			writeErr(w, http.StatusBadRequest, err.Error())
		default:
			s.log.Error("http add device", "deviceId", dev.DeviceID, "err", err)
			writeErr(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	s.log.Info("http device added", "deviceId", dev.DeviceID)
	writeJSON(w, http.StatusCreated, toDTO(view))
}

func (s *Server) remove(c *gin.Context) {
	w := c.Writer
	id := c.Param("deviceId")
	if id == "" {
		writeErr(w, http.StatusBadRequest, "deviceId is required")
		return
	}
	if err := s.mgr.Remove(id); err != nil {
		if errors.Is(err, devmgr.ErrNotFound) {
			writeErr(w, http.StatusNotFound, err.Error())
			return
		}
		s.log.Error("http remove device", "deviceId", id, "err", err)
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.log.Info("http device removed", "deviceId", id)
	writeJSON(w, http.StatusOK, map[string]string{"deleted": id})
}

// ListenAndServe runs the HTTP server until it fails. Call Shutdown via the returned server.
func ListenAndServe(srv *http.Server) error {
	err := srv.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return fmt.Errorf("http api: %w", err)
}
