// kelops-metrics-agent collects system metrics (CPU, memory, disks) and metrics from user
// scripts and sends them to Kelops via POST /api/v1/telemetry.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"kelops-metrics-agent/internal/checks"
	"kelops-metrics-agent/internal/collect"
	"kelops-metrics-agent/internal/config"
	"kelops-metrics-agent/internal/metric"
	"kelops-metrics-agent/internal/sender"
)

// version is set at build time: -ldflags "-X main.version=0.1.0".
var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "push" {
		os.Exit(runPush(os.Args[2:]))
	}
	os.Exit(run())
}

// throttle keeps one and the same error from filling the log: a repeat is logged at most once every 10 minutes.
type throttle struct {
	mu   sync.Mutex
	last map[string]time.Time
}

func (t *throttle) allow(key string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.last == nil {
		t.last = make(map[string]time.Time)
	}
	now := time.Now()
	if prev, ok := t.last[key]; ok && now.Sub(prev) < 10*time.Minute {
		return false
	}
	t.last[key] = now
	return true
}

func run() int {
	fs := flag.NewFlagSet("kelops-metrics-agent", flag.ContinueOnError)
	configPath := fs.String("config", config.DefaultPath(), "path to the YAML config")
	dryRun := fs.Bool("dry-run", false, "collect everything once, print it and send nothing")
	once := fs.Bool("once", false, "collect everything once, send it and exit")
	showVersion := fs.Bool("version", false, "print the version and exit")
	if err := fs.Parse(os.Args[1:]); err != nil {
		return 2
	}
	if *showVersion {
		fmt.Println("kelops-metrics-agent", version)
		return 0
	}

	cfg, err := config.Load(*configPath, config.LoadOptions{RequireServer: !*dryRun})
	if err != nil {
		log.Printf("config: %v", err)
		return 1
	}
	if w := config.PermissionWarning(*configPath); w != "" {
		log.Print(w)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	sys := collect.NewSystem(collect.GopsutilSource{}, cfg.Host, cfg.Disk.IncludeMounts)
	runner := checks.NewRunner(checks.Options{
		Dir:             cfg.Checks.Dir,
		Host:            cfg.Host,
		DefaultInterval: cfg.Checks.DefaultInterval,
		Timeout:         cfg.Checks.Timeout,
	})

	if *dryRun {
		return dryRunOnce(ctx, cfg, sys, runner)
	}

	if cfg.LogFile != "" {
		closeLog, err := openLogFile(cfg.LogFile)
		if err != nil {
			log.Printf("log_file: %v", err)
			return 1
		}
		defer closeLog()
	}

	snd := sender.New(sender.Options{
		Endpoint:  cfg.Endpoint,
		APIKey:    cfg.APIKey,
		ProjectID: cfg.ProjectID,
		Timeout:   cfg.Timeout,
		MaxAge:    cfg.Buffer,
		UserAgent: "kelops-metrics-agent/" + version,
	})

	if *once {
		return sendOnce(ctx, cfg, sys, runner, snd)
	}

	log.Printf("kelops-metrics-agent %s started: host=%s endpoint=%s interval=%s checks_dir=%q",
		version, cfg.Host, cfg.Endpoint, cfg.Interval, cfg.Checks.Dir)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); snd.Run(ctx) }()
	go func() {
		defer wg.Done()
		runner.Run(ctx, func(points []metric.Point) { snd.Add(points...) })
	}()

	var th throttle
	collectSystem := func() {
		points, errs := sys.Collect()
		for _, e := range errs {
			if th.allow(e.Error()) {
				log.Printf("collect: %v", e)
			}
		}
		snd.Add(points...)
	}

	sys.Prime()
	// First data a couple of seconds after start, without waiting for a full interval.
	first := time.NewTimer(2 * time.Second)
	ticker := time.NewTicker(cfg.Interval)
	defer ticker.Stop()
loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case <-first.C:
			collectSystem()
		case <-ticker.C:
			collectSystem()
		}
	}
	first.Stop()

	wg.Wait()
	// Before exiting, try to send what is left in the queue.
	flushCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := snd.Flush(flushCtx); err != nil {
		log.Printf("shutdown: %d points were not sent: %v", snd.Pending(), err)
	}
	log.Print("kelops-metrics-agent stopped")
	return 0
}

// collectAll does one full collection: system metrics and scripts.
func collectAll(ctx context.Context, sys *collect.System, runner *checks.Runner) ([]metric.Point, []error) {
	sys.Prime()
	select {
	case <-time.After(time.Second): // CPU load is the difference between two samples
	case <-ctx.Done():
		return nil, []error{ctx.Err()}
	}
	points, errs := sys.Collect()
	cp, cerrs := runner.RunOnce(ctx)
	return append(points, cp...), append(errs, cerrs...)
}

func dryRunOnce(ctx context.Context, cfg *config.File, sys *collect.System, runner *checks.Runner) int {
	fmt.Printf("host: %s\nendpoint: %s (dry run: nothing is sent)\n", cfg.Host, cfg.Endpoint)
	if runner.Enabled() {
		fmt.Printf("checks dir: %s\n", cfg.Checks.Dir)
	} else {
		fmt.Println("checks dir: not set (custom metrics are off)")
	}
	fmt.Println()
	points, errs := collectAll(ctx, sys, runner)
	for _, p := range points {
		fmt.Println(p.String())
	}
	for _, e := range errs {
		fmt.Fprintln(os.Stderr, "error:", e)
	}
	fmt.Printf("\n%d metrics, %d errors\n", len(points), len(errs))
	if len(errs) > 0 {
		return 1
	}
	return 0
}

func sendOnce(ctx context.Context, cfg *config.File, sys *collect.System, runner *checks.Runner, snd *sender.Sender) int {
	points, errs := collectAll(ctx, sys, runner)
	for _, e := range errs {
		log.Printf("collect: %v", e)
	}
	snd.Add(points...)
	flushCtx, cancel := context.WithTimeout(ctx, cfg.Timeout*3)
	defer cancel()
	if err := snd.Flush(flushCtx); err != nil {
		log.Printf("send: %v", err)
		return 1
	}
	log.Printf("sent %d metrics", len(points))
	if len(errs) > 0 {
		return 1
	}
	return 0
}
