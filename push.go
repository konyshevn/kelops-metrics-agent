package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"kelops-metrics-agent/internal/config"
	"kelops-metrics-agent/internal/metric"
	"kelops-metrics-agent/internal/sender"
)

// labelFlags collects the repeatable --label key=value flags.
type labelFlags map[string]string

func (l *labelFlags) String() string { return "" }

func (l *labelFlags) Set(v string) error {
	key, val, ok := strings.Cut(v, "=")
	if !ok || strings.TrimSpace(key) == "" {
		return fmt.Errorf("expected key=value, got %q", v)
	}
	if *l == nil {
		*l = make(labelFlags)
	}
	(*l)[strings.TrimSpace(key)] = val
	return nil
}

// runPush sends one metric: kelops-metrics-agent push [flags] <name> <value>.
// The key, endpoint and host are taken from the agent config.
func runPush(args []string) int {
	fs := flag.NewFlagSet("push", flag.ContinueOnError)
	configPath := fs.String("config", config.DefaultPath(), "path to the YAML config")
	typ := fs.String("type", "", "gauge or counter (default: decided later by the catalog)")
	unit := fs.String("unit", "", "unit hint, for example ms or bytes")
	title := fs.String("title", "", "display name hint")
	host := fs.String("host", "", "host name (default: from the config)")
	var labels labelFlags
	fs.Var(&labels, "label", "label key=value (can be repeated)")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: kelops-metrics-agent push [flags] <name> <value>")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 2 {
		fs.Usage()
		return 2
	}

	name := strings.ToLower(strings.TrimSpace(fs.Arg(0)))
	if !metric.ValidName(name) {
		fmt.Fprintf(os.Stderr, "error: invalid metric name %q (allowed: a-z 0-9 _ . -)\n", name)
		return 2
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(fs.Arg(1)), 64)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: value must be a number, got %q\n", fs.Arg(1))
		return 2
	}

	cfg, err := config.Load(*configPath, config.LoadOptions{RequireServer: true})
	if err != nil {
		fmt.Fprintf(os.Stderr, "config: %v\n", err)
		return 1
	}
	pointHost := cfg.Host
	if strings.TrimSpace(*host) != "" {
		pointHost = strings.TrimSpace(*host)
	}

	p := metric.Point{
		Time: time.Now(), Name: name, Value: value, Host: pointHost,
		Type: strings.ToLower(strings.TrimSpace(*typ)), Labels: labels, Unit: *unit, Title: *title,
	}
	snd := sender.New(sender.Options{
		Endpoint:  cfg.Endpoint,
		APIKey:    cfg.APIKey,
		ProjectID: cfg.ProjectID,
		Timeout:   cfg.Timeout,
		UserAgent: "kelops-metrics-agent/" + version + " push",
	})
	ctx, cancel := context.WithTimeout(context.Background(), cfg.Timeout+5*time.Second)
	defer cancel()

	accepted, rejected, msg, err := snd.SendNow(ctx, []metric.Point{p})
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	if rejected > 0 {
		fmt.Fprintf(os.Stderr, "rejected: %s\n", msg)
		return 1
	}
	fmt.Printf("ok: %d accepted\n", accepted)
	return 0
}
