// Package config reads the agent YAML config. Conventions follow kelops-ingest: environment
// variables are not used, unknown keys are an error, durations are written with a unit (30s).
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// DefaultEndpoint is used when endpoint is not set in the config.
const DefaultEndpoint = "https://ingest.kelops.dev/api/v1/telemetry"

// telemetryPath is appended to an endpoint given without a path (https://ingest.example.com).
const telemetryPath = "/api/v1/telemetry"

// File is the model of the configuration file.
type File struct {
	Endpoint  string        `yaml:"endpoint"`
	APIKey    string        `yaml:"api_key"`
	ProjectID string        `yaml:"project_id"`
	Host      string        `yaml:"host"`
	Interval  time.Duration `yaml:"interval"`
	Timeout   time.Duration `yaml:"timeout"`
	Buffer    time.Duration `yaml:"buffer"`
	LogFile   string        `yaml:"log_file"`
	Disk      Disk          `yaml:"disk"`
	Checks    Checks        `yaml:"checks"`
}

// Disk holds the settings of disk metric collection.
type Disk struct {
	IncludeMounts []string `yaml:"include_mounts"`
}

// Checks holds the settings of custom metrics (scripts in a directory).
type Checks struct {
	Dir             string        `yaml:"dir"`
	DefaultInterval time.Duration `yaml:"default_interval"`
	Timeout         time.Duration `yaml:"timeout"`
}

// LoadOptions controls how strict validation is.
type LoadOptions struct {
	// RequireServer: api_key is required and the file must exist.
	// It is off for --dry-run so you can see what the agent collects before configuring it.
	RequireServer bool
}

// Defaults returns the default values.
func Defaults() File {
	return File{
		Interval: 30 * time.Second,
		Timeout:  10 * time.Second,
		Buffer:   10 * time.Minute,
		Checks: Checks{
			DefaultInterval: 60 * time.Second,
			Timeout:         10 * time.Second,
		},
	}
}

// DefaultPath returns the default config path for the current OS: /etc/kelops/metrics-agent.yaml on
// Unix, and next to the executable on Windows, so everything lives in one directory.
func DefaultPath() string {
	exeDir := "."
	if exe, err := os.Executable(); err == nil {
		exeDir = filepath.Dir(exe)
	}
	return defaultPath(runtime.GOOS, exeDir)
}

func defaultPath(goos, exeDir string) string {
	if goos == "windows" {
		return filepath.Join(exeDir, "metrics-agent.yaml")
	}
	return "/etc/kelops/metrics-agent.yaml"
}

// Load reads and validates the config. Keys missing from the file keep their default values.
func Load(path string, opts LoadOptions) (*File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) && !opts.RequireServer {
			data = nil
		} else {
			return nil, fmt.Errorf("cannot read %s: %w", path, err)
		}
	}

	cfg := Defaults()
	if len(bytes.TrimSpace(data)) > 0 {
		dec := yaml.NewDecoder(bytes.NewReader(data))
		dec.KnownFields(true)
		if err := dec.Decode(&cfg); err != nil && !errors.Is(err, io.EOF) {
			if strings.Contains(err.Error(), "time.Duration") {
				return nil, fmt.Errorf("invalid %s: %w (durations need a unit, for example 30s or 5m)", path, err)
			}
			return nil, fmt.Errorf("invalid %s: %w", path, err)
		}
	}
	if err := cfg.validate(opts); err != nil {
		return nil, fmt.Errorf("invalid %s: %w", path, err)
	}

	// Relative paths in the config are relative to the config file, not to the working directory:
	// the agent runs as a service, where the working directory is arbitrary.
	baseDir := filepath.Dir(path)
	if abs, err := filepath.Abs(path); err == nil {
		baseDir = filepath.Dir(abs)
	}
	cfg.Checks.Dir = resolveRelative(cfg.Checks.Dir, baseDir)
	cfg.LogFile = resolveRelative(cfg.LogFile, baseDir)
	return &cfg, nil
}

func resolveRelative(p, baseDir string) string {
	p = strings.TrimSpace(p)
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(baseDir, p)
}

func inRange(name string, v, min, max time.Duration) error {
	if v < min || v > max {
		return fmt.Errorf("%s must be between %s and %s, got %s (write a unit, for example 30s)", name, min, max, v)
	}
	return nil
}

func (c *File) validate(opts LoadOptions) error {
	c.Endpoint = strings.TrimSpace(c.Endpoint)
	c.APIKey = strings.TrimSpace(c.APIKey)
	c.ProjectID = strings.TrimSpace(c.ProjectID)

	// endpoint is optional: empty means the default, and an address without a path
	// (https://ingest.example.com) gets the standard /api/v1/telemetry path.
	if c.Endpoint == "" {
		c.Endpoint = DefaultEndpoint
	}
	u, err := url.Parse(c.Endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("endpoint must be a full http(s) URL, got %q", c.Endpoint)
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = telemetryPath
		c.Endpoint = u.String()
	}

	if opts.RequireServer && c.APIKey == "" {
		return errors.New("api_key is required")
	}

	if c.ProjectID != "" {
		if len(c.ProjectID) > 128 {
			return errors.New("project_id is longer than 128 characters")
		}
		for i := 0; i < len(c.ProjectID); i++ {
			ch := c.ProjectID[i]
			ok := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_'
			if !ok {
				return errors.New("project_id may contain only A-Z a-z 0-9 - _")
			}
		}
	}

	c.LogFile = strings.TrimSpace(c.LogFile)

	c.Host = strings.TrimSpace(c.Host)
	if c.Host == "" {
		h, err := os.Hostname()
		if err != nil {
			return fmt.Errorf("cannot detect hostname, set host in the config: %w", err)
		}
		c.Host = strings.TrimSpace(h)
	}
	if c.Host == "" {
		return errors.New("host is empty: set host in the config")
	}
	if len(c.Host) > 128 {
		return errors.New("host is longer than 128 bytes")
	}
	if !utf8.ValidString(c.Host) {
		return errors.New("host is not valid UTF-8")
	}
	for _, r := range c.Host {
		if r < 0x20 || r == 0x7f {
			return errors.New("host contains control characters")
		}
	}

	if err := inRange("interval", c.Interval, 10*time.Second, 5*time.Minute); err != nil {
		return err
	}
	if err := inRange("timeout", c.Timeout, time.Second, time.Minute); err != nil {
		return err
	}
	if err := inRange("buffer", c.Buffer, time.Minute, time.Hour); err != nil {
		return err
	}
	if err := inRange("checks.default_interval", c.Checks.DefaultInterval, 10*time.Second, time.Hour); err != nil {
		return err
	}
	if err := inRange("checks.timeout", c.Checks.Timeout, time.Second, 5*time.Minute); err != nil {
		return err
	}
	return nil
}

// PermissionWarning returns a warning if the config with the API key is readable by other users
// (Unix only). An empty string means everything is fine.
func PermissionWarning(path string) string {
	if runtime.GOOS == "windows" {
		return ""
	}
	info, err := os.Stat(path)
	if err != nil {
		return ""
	}
	if perm := info.Mode().Perm(); perm&0o007 != 0 {
		return fmt.Sprintf("warning: %s is readable by other users (mode %04o) and contains the API key; run: chmod 640 %s", path, perm, path)
	}
	return ""
}
