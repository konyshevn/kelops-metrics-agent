package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "metrics-agent.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const minimal = "endpoint: https://ingest.example.com/api/v1/telemetry\napi_key: klp_test\nhost: web-1\n"

func TestLoad_Defaults(t *testing.T) {
	cfg, err := Load(writeConfig(t, minimal), LoadOptions{RequireServer: true})
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	if cfg.Interval != 30*time.Second || cfg.Timeout != 10*time.Second || cfg.Buffer != 10*time.Minute {
		t.Fatalf("default values: %+v", cfg)
	}
	if cfg.Checks.DefaultInterval != time.Minute || cfg.Checks.Timeout != 10*time.Second || cfg.Checks.Dir != "" {
		t.Fatalf("default checks: %+v", cfg.Checks)
	}
	if cfg.Host != "web-1" {
		t.Fatalf("host = %q", cfg.Host)
	}
}

func TestLoad_Overrides(t *testing.T) {
	cfg, err := Load(writeConfig(t, minimal+"interval: 1m\nproject_id: my-project\ndisk:\n  include_mounts: [\"/\", \"/data\"]\nchecks:\n  dir: /etc/kelops/checks.d\n  default_interval: 2m\n"), LoadOptions{RequireServer: true})
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	if cfg.Interval != time.Minute || cfg.ProjectID != "my-project" || cfg.Checks.Dir != "/etc/kelops/checks.d" ||
		cfg.Checks.DefaultInterval != 2*time.Minute || len(cfg.Disk.IncludeMounts) != 2 {
		t.Fatalf("config: %+v", cfg)
	}
}

func TestLoad_HostDefaultsToHostname(t *testing.T) {
	cfg, err := Load(writeConfig(t, "endpoint: https://x.example.com/t\napi_key: k\n"), LoadOptions{RequireServer: true})
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	if cfg.Host == "" {
		t.Fatal("host must be detected from the machine name")
	}
}

func TestLoad_Invalid(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{"endpoint is not http", "endpoint: ftp://x\napi_key: k\nhost: h\n", "endpoint must be a full http(s) URL"},
		{"endpoint without a scheme", "endpoint: ingest.example.com\napi_key: k\nhost: h\n", "endpoint must be a full http(s) URL"},
		{"no api_key", "endpoint: https://x.example.com/t\nhost: h\n", "api_key is required"},
		{"unknown key", minimal + "bogus: 1\n", "bogus"},
		{"interval too small", minimal + "interval: 5s\n", "interval must be between"},
		{"interval without a unit", minimal + "interval: 30\n", "durations need a unit"},
		{"bad project_id", minimal + "project_id: \"a b\"\n", "project_id may contain only"},
		{"host too long", "endpoint: https://x.example.com/t\napi_key: k\nhost: " + strings.Repeat("h", 129) + "\n", "host is longer"},
		{"checks.timeout too large", minimal + "checks:\n  timeout: 1h\n", "checks.timeout must be between"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Load(writeConfig(t, c.content), LoadOptions{RequireServer: true})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error = %v, expected substring %q", err, c.want)
			}
		})
	}
}

func TestLoad_DryRunWorksWithoutConfig(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope.yaml")
	if _, err := Load(missing, LoadOptions{RequireServer: false}); err != nil {
		t.Fatalf("a missing file is fine for --dry-run: %v", err)
	}
	if _, err := Load(missing, LoadOptions{RequireServer: true}); err == nil {
		t.Fatal("a missing file must be an error for a real run")
	}
}

func TestLoad_EndpointIsOptional(t *testing.T) {
	cfg, err := Load(writeConfig(t, "api_key: k\nhost: h\n"), LoadOptions{RequireServer: true})
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	if cfg.Endpoint != DefaultEndpoint {
		t.Fatalf("endpoint = %q, expected the default %q", cfg.Endpoint, DefaultEndpoint)
	}
}

func TestLoad_EndpointWithoutPathGetsTelemetryPath(t *testing.T) {
	cases := map[string]string{
		"https://ingest.example.com":                 "https://ingest.example.com/api/v1/telemetry",
		"https://ingest.example.com/":                "https://ingest.example.com/api/v1/telemetry",
		"http://10.0.0.5:8080":                       "http://10.0.0.5:8080/api/v1/telemetry",
		"https://ingest.example.com/custom/path":     "https://ingest.example.com/custom/path",
		"https://ingest.example.com/api/v1/telemetry": "https://ingest.example.com/api/v1/telemetry",
	}
	for in, want := range cases {
		cfg, err := Load(writeConfig(t, "endpoint: "+in+"\napi_key: k\nhost: h\n"), LoadOptions{RequireServer: true})
		if err != nil {
			t.Fatalf("%s: error: %v", in, err)
		}
		if cfg.Endpoint != want {
			t.Fatalf("%s: endpoint = %q, expected %q", in, cfg.Endpoint, want)
		}
	}
}

func TestLoad_RelativePathsResolveAgainstConfigDir(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.yaml")
	body := minimal + "log_file: agent.log\nchecks:\n  dir: checks.d\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path, LoadOptions{RequireServer: true})
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	if cfg.Checks.Dir != filepath.Join(dir, "checks.d") || cfg.LogFile != filepath.Join(dir, "agent.log") {
		t.Fatalf("paths: checks.dir=%q log_file=%q", cfg.Checks.Dir, cfg.LogFile)
	}
}

func TestLoad_AbsolutePathsAreKept(t *testing.T) {
	abs := filepath.Join(t.TempDir(), "elsewhere")
	cfg, err := Load(writeConfig(t, minimal+"log_file: "+filepath.Join(abs, "a.log")+"\nchecks:\n  dir: "+abs+"\n"), LoadOptions{RequireServer: true})
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	if cfg.Checks.Dir != abs || cfg.LogFile != filepath.Join(abs, "a.log") {
		t.Fatalf("paths: checks.dir=%q log_file=%q", cfg.Checks.Dir, cfg.LogFile)
	}
}

func TestLoad_EmptyPathsStayEmpty(t *testing.T) {
	cfg, err := Load(writeConfig(t, minimal), LoadOptions{RequireServer: true})
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	if cfg.Checks.Dir != "" || cfg.LogFile != "" {
		t.Fatalf("custom checks and the log file are off by default: %+v", cfg)
	}
}

func TestDefaultPath(t *testing.T) {
	if got := defaultPath("linux", "/usr/local/bin"); got != "/etc/kelops/metrics-agent.yaml" {
		t.Fatalf("linux: %q", got)
	}
	dir := filepath.Join("some", "install", "dir")
	if got, want := defaultPath("windows", dir), filepath.Join(dir, "metrics-agent.yaml"); got != want {
		t.Fatalf("windows: %q, expected %q (next to the executable)", got, want)
	}
}

func TestExampleConfigIsValid(t *testing.T) {
	// Users copy config.example.yaml, so it must always parse.
	cfg, err := Load(filepath.Join("..", "..", "config.example.yaml"), LoadOptions{RequireServer: true})
	if err != nil {
		t.Fatalf("config.example.yaml: %v", err)
	}
	if cfg.Endpoint != DefaultEndpoint {
		t.Fatalf("endpoint is commented out in the example, so the default must apply: %q", cfg.Endpoint)
	}
}
