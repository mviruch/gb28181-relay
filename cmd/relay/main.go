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
	for _, dev := range cfg.Devices {
		m.AddVehicle(fmt.Sprintf("%03d", dev.Vid))
	}
	m.Connect()

	go func() {
		if err := rt.Start(ctx); err != nil && err != context.Canceled {
			log.Error("runtime stopped", "err", err)
			os.Exit(1)
		}
	}()

	s, err := gocron.NewScheduler(
		gocron.WithLocation(time.Local), // 设置时区
		gocron.WithLogger(log),
		gocron.WithGlobalJobOptions(gocron.WithContext(ctx)),
	)
	s.NewJob(gocron.DurationJob(time.Second*10), gocron.NewTask(job))
	s.Start()

	log.Info("gb28181-relay stopped")
}

func job() {

}
