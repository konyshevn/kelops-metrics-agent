// Package checks runs user scripts and turns their output into metrics.
//
// Contract: one executable file in the directory = one metric. The file name without the extension
// becomes the metric name. The script prints one number to stdout and exits with code 0.
// Optional metric settings go in a comment line near the top of the file:
//
//	# kelops: type=counter unit=ms interval=30s title="Response time"
package checks

import (
	"bufio"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"kelops-metrics-agent/internal/metric"
)

const (
	headerLines = 10
	maxUnitLen  = 32
	maxTitleLen = 128
	minInterval = 10 * time.Second
	maxInterval = time.Hour
)

// Header holds the metric settings from the `kelops:` line at the top of a script.
type Header struct {
	Type     string
	Unit     string
	Title    string
	Interval time.Duration // 0 = not set, the default from the config is used
}

// Spec is a metric found in the directory.
type Spec struct {
	Name     string
	Path     string
	Type     string
	Unit     string
	Title    string
	Interval time.Duration
	ModTime  time.Time
}

// stripComment removes the comment prefix (#, //, ::, REM) and returns the rest of the line.
func stripComment(line string) (string, bool) {
	for _, p := range []string{"#", "//", "::", "REM ", "rem "} {
		if strings.HasPrefix(line, p) {
			return strings.TrimSpace(line[len(p):]), true
		}
	}
	return "", false
}

// ParseHeader looks for a `kelops:` line in the first lines of the content. No line: an empty Header.
func ParseHeader(content string) (Header, error) {
	sc := bufio.NewScanner(strings.NewReader(content))
	n := 0
	for n < headerLines && sc.Scan() {
		n++
		body, ok := stripComment(strings.TrimSpace(sc.Text()))
		if !ok || !strings.HasPrefix(body, "kelops:") {
			continue
		}
		return parseDirective(strings.TrimSpace(strings.TrimPrefix(body, "kelops:")))
	}
	return Header{}, nil
}

// tokenize splits a string on spaces; values in double quotes may contain spaces.
func tokenize(s string) ([]string, error) {
	var toks []string
	var cur strings.Builder
	inQuote, has := false, false
	for _, r := range s {
		switch {
		case r == '"':
			inQuote = !inQuote
			has = true
		case (r == ' ' || r == '\t') && !inQuote:
			if has {
				toks = append(toks, cur.String())
				cur.Reset()
				has = false
			}
		default:
			cur.WriteRune(r)
			has = true
		}
	}
	if inQuote {
		return nil, errors.New("unclosed quote in kelops: line")
	}
	if has {
		toks = append(toks, cur.String())
	}
	return toks, nil
}

func parseDirective(s string) (Header, error) {
	toks, err := tokenize(s)
	if err != nil {
		return Header{}, err
	}
	var h Header
	for _, tok := range toks {
		key, val, ok := strings.Cut(tok, "=")
		if !ok {
			return Header{}, fmt.Errorf("kelops: expected key=value, got %q", tok)
		}
		switch strings.ToLower(key) {
		case "type":
			v := strings.ToLower(val)
			if v != metric.TypeGauge && v != metric.TypeCounter {
				return Header{}, fmt.Errorf("kelops: unsupported type %q (use gauge or counter)", val)
			}
			h.Type = v
		case "unit":
			if len(val) > maxUnitLen {
				return Header{}, fmt.Errorf("kelops: unit is longer than %d bytes", maxUnitLen)
			}
			h.Unit = val
		case "title":
			if len(val) > maxTitleLen {
				return Header{}, fmt.Errorf("kelops: title is longer than %d bytes", maxTitleLen)
			}
			h.Title = val
		case "interval":
			d, err := time.ParseDuration(val)
			if err != nil {
				return Header{}, fmt.Errorf("kelops: invalid interval %q (example: 30s)", val)
			}
			if d < minInterval || d > maxInterval {
				return Header{}, fmt.Errorf("kelops: interval must be between %s and %s", minInterval, maxInterval)
			}
			h.Interval = d
		default:
			return Header{}, fmt.Errorf("kelops: unknown key %q (allowed: type, unit, title, interval)", key)
		}
	}
	return h, nil
}

// ParseOutput parses a script's output: after trimming whitespace exactly one finite number must remain.
func ParseOutput(out string) (float64, error) {
	s := strings.TrimSpace(strings.TrimPrefix(out, "\ufeff"))
	if s == "" {
		return 0, errors.New("empty output")
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		if len(s) > 60 {
			s = s[:60] + "..."
		}
		return 0, fmt.Errorf("output is not a number: %q", s)
	}
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, errors.New("output is not a finite number")
	}
	return v, nil
}
