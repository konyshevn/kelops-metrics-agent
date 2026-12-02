package checks

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"kelops-metrics-agent/internal/metric"
)

const (
	maxParallel    = 4
	scanEvery      = 30 * time.Second
	maxOutputBytes = 4096
	maxHeaderBytes = 4096
)

// Options holds the run settings.
type Options struct {
	Dir             string
	Host            string
	DefaultInterval time.Duration
	Timeout         time.Duration
	Logf            func(format string, args ...any)
	Now             func() time.Time
}

// Runner finds and runs scripts.
type Runner struct {
	opt Options
}

// NewRunner creates a Runner; unset fields get default values.
func NewRunner(o Options) *Runner {
	if o.Logf == nil {
		o.Logf = log.Printf
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.DefaultInterval <= 0 {
		o.DefaultInterval = time.Minute
	}
	if o.Timeout <= 0 {
		o.Timeout = 10 * time.Second
	}
	return &Runner{opt: o}
}

// Enabled: the scripts directory is set.
func (r *Runner) Enabled() bool { return r.opt.Dir != "" }

// Scan reads the directory and returns the metrics found and the problems (one per file or directory).
func (r *Runner) Scan() ([]Spec, []error) {
	if r.opt.Dir == "" {
		return nil, nil
	}
	dir, err := filepath.Abs(r.opt.Dir)
	if err != nil {
		return nil, []error{fmt.Errorf("checks dir %s: %w", r.opt.Dir, err)}
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		return nil, []error{fmt.Errorf("checks dir: %w", err)}
	}
	if !dirInfo.IsDir() {
		return nil, []error{fmt.Errorf("checks dir %s is not a directory", dir)}
	}
	if err := checkSecure(dir, dirInfo); err != nil {
		return nil, []error{fmt.Errorf("checks dir %s: %w (no checks will run)", dir, err)}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, []error{fmt.Errorf("checks dir: %w", err)}
	}

	var specs []Spec
	var problems []error
	seen := make(map[string]string)
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || strings.HasPrefix(name, ".") || strings.HasSuffix(name, "~") {
			continue
		}
		info, err := e.Info() // does not follow symlinks
		if err != nil {
			continue
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			if isRunnableName(name) {
				problems = append(problems, fmt.Errorf("check %s: symbolic links are not allowed", name))
			}
			continue
		}
		if !isRunnable(name, info) {
			continue // not an executable file: README, notes, disabled checks
		}
		path := filepath.Join(dir, name)
		if err := checkSecure(path, info); err != nil {
			problems = append(problems, fmt.Errorf("check %s: %w", name, err))
			continue
		}

		metricName := strings.ToLower(strings.TrimSuffix(name, filepath.Ext(name)))
		if !metric.ValidName(metricName) {
			problems = append(problems, fmt.Errorf("check %s: file name gives metric name %q, allowed characters are a-z 0-9 _ . -", name, metricName))
			continue
		}
		if prev, dup := seen[metricName]; dup {
			problems = append(problems, fmt.Errorf("check %s: metric name %q is already used by %s", name, metricName, prev))
			continue
		}

		hdr, err := readHeader(path)
		if err != nil {
			problems = append(problems, fmt.Errorf("check %s: %w", name, err))
			continue
		}
		sp := Spec{
			Name: metricName, Path: path, Type: hdr.Type, Unit: hdr.Unit, Title: hdr.Title,
			Interval: hdr.Interval, ModTime: info.ModTime(),
		}
		if sp.Type == "" {
			sp.Type = metric.TypeGauge
		}
		if sp.Interval == 0 {
			sp.Interval = r.opt.DefaultInterval
		}
		seen[metricName] = name
		specs = append(specs, sp)
	}
	return specs, problems
}

func isRunnableName(name string) bool {
	// There is no permission info for links; on Windows the extension matters, on Unix any link is reported.
	return !strings.HasPrefix(name, ".")
}

func readHeader(path string) (Header, error) {
	f, err := os.Open(path)
	if err != nil {
		return Header{}, err
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, maxHeaderBytes))
	if err != nil {
		return Header{}, err
	}
	return ParseHeader(string(buf))
}

// limitedBuffer keeps at most max bytes but always reports a full write,
// so that the process does not block on its output.
type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.buf.Len(); room > 0 {
		if len(p) > room {
			b.buf.Write(p[:room])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string { return b.buf.String() }

// RunSpec runs a script once and returns the metric point.
func (r *Runner) RunSpec(ctx context.Context, sp Spec) (metric.Point, error) {
	runCtx, cancel := context.WithTimeout(ctx, r.opt.Timeout)
	defer cancel()

	started := r.opt.Now()
	cmd := buildCommand(runCtx, sp.Path)
	cmd.Dir = filepath.Dir(sp.Path)
	cmd.WaitDelay = 2 * time.Second
	out := &limitedBuffer{max: maxOutputBytes}
	errOut := &limitedBuffer{max: 2048}
	cmd.Stdout = out
	cmd.Stderr = errOut

	runErr := cmd.Run()
	if runCtx.Err() != nil {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return metric.Point{}, fmt.Errorf("timed out after %s", r.opt.Timeout)
		}
		return metric.Point{}, runCtx.Err()
	}
	if runErr != nil {
		if msg := strings.TrimSpace(errOut.String()); msg != "" {
			return metric.Point{}, fmt.Errorf("%v: %s", runErr, msg)
		}
		return metric.Point{}, runErr
	}

	v, err := ParseOutput(out.String())
	if err != nil {
		return metric.Point{}, err
	}
	if sp.Type == metric.TypeCounter && v < 0 {
		return metric.Point{}, errors.New("counter value cannot be negative")
	}
	return metric.Point{
		Time: started, Name: sp.Name, Value: v, Host: r.opt.Host,
		Type: sp.Type, Unit: sp.Unit, Title: sp.Title,
	}, nil
}

// RunOnce finds and runs all scripts one by one (for --dry-run and --once).
func (r *Runner) RunOnce(ctx context.Context) ([]metric.Point, []error) {
	specs, errs := r.Scan()
	var points []metric.Point
	for _, sp := range specs {
		p, err := r.RunSpec(ctx, sp)
		if err != nil {
			errs = append(errs, fmt.Errorf("check %q: %w", sp.Name, err))
			continue
		}
		points = append(points, p)
	}
	return points, errs
}

type state struct {
	spec    Spec
	next    time.Time
	running bool
	fails   int
}

type job struct {
	st   *state
	spec Spec
}

// Run scans the directory every 30 seconds (new files are picked up without a restart) and runs
// each metric on its schedule. Results are passed to emit. It returns after ctx is cancelled.
func (r *Runner) Run(ctx context.Context, emit func([]metric.Point)) {
	if !r.Enabled() {
		return
	}
	var mu sync.Mutex
	states := make(map[string]*state)
	reported := make(map[string]bool)
	sem := make(chan struct{}, maxParallel)
	var wg sync.WaitGroup
	var lastScan time.Time

	scan := func(now time.Time) {
		specs, problems := r.Scan()
		mu.Lock()
		defer mu.Unlock()
		seen := make(map[string]bool, len(specs))
		for _, sp := range specs {
			seen[sp.Name] = true
			st, ok := states[sp.Name]
			if !ok {
				states[sp.Name] = &state{spec: sp, next: now}
				r.opt.Logf("check %q: found %s, every %s", sp.Name, filepath.Base(sp.Path), sp.Interval)
				continue
			}
			if !st.spec.ModTime.Equal(sp.ModTime) || st.spec.Path != sp.Path {
				st.spec = sp
			}
		}
		for name := range states {
			if !seen[name] {
				delete(states, name)
				r.opt.Logf("check %q: removed", name)
			}
		}
		current := make(map[string]bool, len(problems))
		for _, p := range problems {
			msg := p.Error()
			current[msg] = true
			if !reported[msg] {
				reported[msg] = true
				r.opt.Logf("checks: %s", msg)
			}
		}
		for msg := range reported {
			if !current[msg] {
				delete(reported, msg)
			}
		}
	}

	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			wg.Wait()
			return
		case <-tick.C:
		}

		now := r.opt.Now()
		if now.Sub(lastScan) >= scanEvery {
			lastScan = now
			scan(now)
		}

		var due []job
		mu.Lock()
		for _, st := range states {
			if !st.running && !now.Before(st.next) {
				st.running = true
				st.next = now.Add(st.spec.Interval)
				due = append(due, job{st: st, spec: st.spec})
			}
		}
		mu.Unlock()

		for _, j := range due {
			wg.Add(1)
			go func(j job) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()

				p, err := r.RunSpec(ctx, j.spec)
				mu.Lock()
				j.st.running = false
				var fails, prevFails int
				if err != nil {
					j.st.fails++
					fails = j.st.fails
				} else {
					prevFails = j.st.fails
					j.st.fails = 0
				}
				mu.Unlock()

				if ctx.Err() != nil {
					return
				}
				if err != nil {
					if fails == 1 || fails%20 == 0 {
						r.opt.Logf("check %q failed (%d in a row): %v", j.spec.Name, fails, err)
					}
					return
				}
				if prevFails > 0 {
					r.opt.Logf("check %q works again", j.spec.Name)
				}
				emit([]metric.Point{p})
			}(j)
		}
	}
}
