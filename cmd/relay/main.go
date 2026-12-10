package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-co-op/gocron/v2"
	"github.com/mviruch/gb28181-relay/internal/config"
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

	m := monitor.New()
	vids := make([]string, 0, len(cfg.Devices))
	for _, dev := range cfg.Devices {
		vid := fmt.Sprintf("%03d", dev.Vid)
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

	_, err = s.NewJob(
		gocron.DurationJob(10*time.Second),
		gocron.NewTask(func() {
			statuses := m.List()
			tracker.Apply(statuses)
		}),
	)
	if err != nil {
		log.Error("new job", "err", err)
		os.Exit(1)
	}
	s.Start()

	<-ctx.Done()
	log.Info("gb28181-relay stopped")
}
