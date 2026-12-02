//go:build !windows

package checks

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kelops-metrics-agent/internal/metric"
)

func newDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func writeScript(t *testing.T, dir, name, body string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil { // explicit chmod: umask must not affect the test
		t.Fatal(err)
	}
	return path
}

func testRunner(dir string) *Runner {
	return NewRunner(Options{
		Dir: dir, Host: "h1", DefaultInterval: time.Minute, Timeout: 2 * time.Second,
		Logf: func(string, ...any) {},
	})
}

func hasProblem(errs []error, substr string) bool {
	for _, e := range errs {
		if strings.Contains(e.Error(), substr) {
			return true
		}
	}
	return false
}

func TestScanAndRun(t *testing.T) {
	dir := newDir(t)
	writeScript(t, dir, "queue_length.sh", "# kelops: type=counter unit=count interval=30s title=\"Queue\"\necho 42\n", 0o755)
	r := testRunner(dir)

	specs, problems := r.Scan()
	if len(problems) != 0 || len(specs) != 1 {
		t.Fatalf("specs=%v problems=%v", specs, problems)
	}
	sp := specs[0]
	if sp.Name != "queue_length" || sp.Type != metric.TypeCounter || sp.Unit != "count" ||
		sp.Title != "Queue" || sp.Interval != 30*time.Second {
		t.Fatalf("spec: %+v", sp)
	}

	p, err := r.RunSpec(context.Background(), sp)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if p.Value != 42 || p.Name != "queue_length" || p.Host != "h1" || p.Type != metric.TypeCounter || p.Unit != "count" {
		t.Fatalf("point: %+v", p)
	}
}

func TestScan_Defaults(t *testing.T) {
	dir := newDir(t)
	writeScript(t, dir, "Plain.sh", "echo 1\n", 0o755) // the name is lowercased
	specs, problems := testRunner(dir).Scan()
	if len(problems) != 0 || len(specs) != 1 {
		t.Fatalf("specs=%v problems=%v", specs, problems)
	}
	if specs[0].Name != "plain" || specs[0].Type != metric.TypeGauge || specs[0].Interval != time.Minute {
		t.Fatalf("default values: %+v", specs[0])
	}
}

func TestScan_SkipsNonExecutableAndHidden(t *testing.T) {
	dir := newDir(t)
	writeScript(t, dir, "disabled.sh", "echo 1\n", 0o644) // no execute bit: the check is off
	writeScript(t, dir, ".hidden.sh", "echo 1\n", 0o755)
	writeScript(t, dir, "backup.sh~", "echo 1\n", 0o755)
	specs, problems := testRunner(dir).Scan()
	if len(specs) != 0 || len(problems) != 0 {
		t.Fatalf("specs=%v problems=%v", specs, problems)
	}
}

func TestScan_RefusesInsecure(t *testing.T) {
	dir := newDir(t)
	writeScript(t, dir, "open.sh", "echo 1\n", 0o777)
	specs, problems := testRunner(dir).Scan()
	if len(specs) != 0 || !hasProblem(problems, "writable by group or others") {
		t.Fatalf("a file writable by everyone must be rejected: specs=%v problems=%v", specs, problems)
	}

	dir2 := newDir(t)
	writeScript(t, dir2, "ok.sh", "echo 1\n", 0o755)
	if err := os.Chmod(dir2, 0o777); err != nil {
		t.Fatal(err)
	}
	specs, problems = testRunner(dir2).Scan()
	if len(specs) != 0 || !hasProblem(problems, "no checks will run") {
		t.Fatalf("directory writable by everyone: specs=%v problems=%v", specs, problems)
	}
}

func TestScan_RefusesSymlink(t *testing.T) {
	dir := newDir(t)
	target := writeScript(t, newDir(t), "real.sh", "echo 1\n", 0o755)
	if err := os.Symlink(target, filepath.Join(dir, "link.sh")); err != nil {
		t.Skip("symbolic links are not available: ", err)
	}
	specs, problems := testRunner(dir).Scan()
	if len(specs) != 0 || !hasProblem(problems, "symbolic links are not allowed") {
		t.Fatalf("specs=%v problems=%v", specs, problems)
	}
}

func TestScan_BadAndDuplicateNames(t *testing.T) {
	dir := newDir(t)
	writeScript(t, dir, "my check.sh", "echo 1\n", 0o755)
	writeScript(t, dir, "a.sh", "echo 1\n", 0o755)
	writeScript(t, dir, "a.py", "echo 1\n", 0o755)
	specs, problems := testRunner(dir).Scan()
	if len(specs) != 1 || specs[0].Name != "a" {
		t.Fatalf("specs=%v", specs)
	}
	if !hasProblem(problems, "allowed characters") || !hasProblem(problems, "already used") {
		t.Fatalf("problems=%v", problems)
	}
}

func TestScan_BadHeaderSkipsCheck(t *testing.T) {
	dir := newDir(t)
	writeScript(t, dir, "m.sh", "# kelops: type=histogram\necho 1\n", 0o755)
	specs, problems := testRunner(dir).Scan()
	if len(specs) != 0 || !hasProblem(problems, "unsupported type") {
		t.Fatalf("specs=%v problems=%v", specs, problems)
	}
}

func TestScan_DisabledWhenNoDir(t *testing.T) {
	r := testRunner("")
	if r.Enabled() {
		t.Fatal("checks are off without a directory")
	}
	if specs, problems := r.Scan(); specs != nil || problems != nil {
		t.Fatalf("specs=%v problems=%v", specs, problems)
	}
}

func TestRunSpec_Failures(t *testing.T) {
	dir := newDir(t)
	r := testRunner(dir)
	cases := []struct {
		name string
		body string
		typ  string
		want string
	}{
		{"not a number", "echo hello\n", "", "not a number"},
		{"empty output", "true\n", "", "empty output"},
		{"non-zero exit code", "echo oops >&2\nexit 3\n", "", "oops"},
		{"negative counter", "echo -5\n", metric.TypeCounter, "cannot be negative"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := writeScript(t, dir, "x.sh", c.body, 0o755)
			_, err := r.RunSpec(context.Background(), Spec{Name: "x", Path: path, Type: c.typ})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error = %v, expected substring %q", err, c.want)
			}
		})
	}
}

func TestRunSpec_Timeout(t *testing.T) {
	dir := newDir(t)
	r := NewRunner(Options{Dir: dir, Host: "h", Timeout: time.Second, Logf: func(string, ...any) {}})
	path := writeScript(t, dir, "slow.sh", "sleep 30\necho 1\n", 0o755)

	start := time.Now()
	_, err := r.RunSpec(context.Background(), Spec{Name: "slow", Path: path})
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("error = %v, expected timed out", err)
	}
	if elapsed := time.Since(start); elapsed > 6*time.Second {
		t.Fatalf("the process was not killed in time: %s", elapsed)
	}
}

func TestRunOnce(t *testing.T) {
	dir := newDir(t)
	writeScript(t, dir, "good.sh", "echo 5\n", 0o755)
	writeScript(t, dir, "bad.sh", "echo nope\n", 0o755)
	points, errs := testRunner(dir).RunOnce(context.Background())
	if len(points) != 1 || points[0].Name != "good" || points[0].Value != 5 {
		t.Fatalf("points=%v", points)
	}
	if !hasProblem(errs, `check "bad"`) {
		t.Fatalf("errs=%v", errs)
	}
}

func TestRun_EmitsPointsAndStops(t *testing.T) {
	dir := newDir(t)
	writeScript(t, dir, "ticker.sh", "echo 7\n", 0o755)
	r := testRunner(dir)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan []metric.Point, 4)
	done := make(chan struct{})
	go func() {
		r.Run(ctx, func(ps []metric.Point) { got <- ps })
		close(done)
	}()

	select {
	case ps := <-got:
		if len(ps) != 1 || ps[0].Name != "ticker" || ps[0].Value != 7 {
			t.Fatalf("points: %+v", ps)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("the metric was not emitted within 6 seconds")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after the context was cancelled")
	}
}
