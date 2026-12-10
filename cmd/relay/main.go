package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-co-op/gocron/v2"
	"github.com/mviruch/gb28181-relay/internal/config"
	"github.com/mviruch/gb28181-relay/internal/devmgr"
	"github.com/mviruch/gb28181-relay/internal/httpapi"
	"github.com/mviruch/gb28181-relay/internal/monitor"
	"github.com/mviruch/gb28181-relay/internal/presence"
	"github.com/mviruch/gb28181-relay/internal/sipua"
)

func main() {
	cfgPath := flag.String("config", "config.yaml", "path to YAML config")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		AddSource: true,
		Level:     slog.LevelInfo,
	}))
	slog.SetDefault(log)

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Error("load config", "err", err)
		os.Exit(1)
	}

	rt, err := sipua.NewRuntime(cfg, log)
	if err != nil {
		log.Error("init sip runtime", "err", err)
		os.Exit(1)
	}
	defer rt.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	log.Info("gb28181-relay starting",
		"listen", cfg.ListenAddr(),
		"publicHost", cfg.Listen.PublicHost,
		"devices", len(cfg.Devices),
		"zlm", cfg.ZLM.API,
	)

	m := monitor.New(cfg.MQTT)
	vids := make([]string, 0, len(cfg.Devices))
	for _, dev := range cfg.Devices {
		vid := sipua.VidKey(dev.Vid)
		if err := m.AddVehicle(vid); err != nil {
			log.Error("add vehicle", "vid", vid, "err", err)
			os.Exit(1)
		}
		vids = append(vids, vid)
	}
	m.Connect()

	tracker := presence.New(presence.Hooks{
		OnOnline: func(vid string) {
			log.Info("vehicle online → REGISTER", "vid", vid)
			rt.DeviceOnline(ctx, vid)
		},
		OnOffline: func(vid string) {
			log.Info("vehicle offline → BYE", "vid", vid)
			rt.DeviceOffline(vid)
		},
	})
	tracker.Seed(vids...)

	go func() {
		if err := rt.Start(ctx); err != nil && err != context.Canceled {
			log.Error("runtime stopped", "err", err)
			stop()
		}
	}()

	s, err := gocron.NewScheduler(
		gocron.WithLocation(time.Local),
		gocron.WithLogger(log),
		gocron.WithGlobalJobOptions(gocron.WithContext(ctx)),
	)
	if err != nil {
		log.Error("new scheduler", "err", err)
		os.Exit(1)
	}
	defer func() { _ = s.Shutdown() }()

	mgr := devmgr.New(*cfgPath, rt, m, tracker, log)
	rt.SetLifetime(ctx)

	_, err = s.NewJob(
		gocron.DurationJob(10*time.Second),
		gocron.NewTask(func() {
			mgr.CheckPresence()
		}),
	)
	if err != nil {
		log.Error("new job", "err", err)
		os.Exit(1)
	}
	s.Start()

	httpSrv := &http.Server{
		Addr:              cfg.HTTP.Addr,
		Handler:           httpapi.New(mgr, log).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	ln, err := net.Listen("tcp", cfg.HTTP.Addr)
	if err != nil {
		log.Error("http api listen", "addr", cfg.HTTP.Addr, "err", err)
		os.Exit(1)
	}
	go func() {
		log.Info("http api listen", "addr", ln.Addr().String())
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("http api stopped", "err", err)
		}
	}()
	defer func() {
		shCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shCtx)
	}()

	<-ctx.Done()
	log.Info("gb28181-relay stopped")
}
