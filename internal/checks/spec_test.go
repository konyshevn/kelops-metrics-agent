package checks

import (
	"strings"
	"testing"
	"time"
)

func TestParseHeader(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    Header
		wantErr string
	}{
		{"no kelops line", "#!/bin/bash\necho 1\n", Header{}, ""},
		{"bash", "#!/bin/bash\n# kelops: type=counter unit=ms interval=30s\necho 1\n",
			Header{Type: "counter", Unit: "ms", Interval: 30 * time.Second}, ""},
		{"quoted title", "# kelops: title=\"Response time\" unit=ms\n", Header{Title: "Response time", Unit: "ms"}, ""},
		{"powershell", "# kelops: type=gauge\nWrite-Output 1\n", Header{Type: "gauge"}, ""},
		{"bat REM", "@echo off\nREM kelops: unit=count\n", Header{Unit: "count"}, ""},
		{"bat ::", ":: kelops: interval=1m\n", Header{Interval: time.Minute}, ""},
		{"js comment", "// kelops: type=GAUGE\n", Header{Type: "gauge"}, ""},
		{"not a comment", "kelops: type=counter\n", Header{}, ""},
		{"beyond the first lines", strings.Repeat("\n", 12) + "# kelops: type=counter\n", Header{}, ""},
		{"unknown type", "# kelops: type=histogram\n", Header{}, "unsupported type"},
		{"unknown key", "# kelops: color=red\n", Header{}, "unknown key"},
		{"no equals sign", "# kelops: counter\n", Header{}, "expected key=value"},
		{"bad interval", "# kelops: interval=fast\n", Header{}, "invalid interval"},
		{"interval too small", "# kelops: interval=1s\n", Header{}, "interval must be between"},
		{"unclosed quote", "# kelops: title=\"abc\n", Header{}, "unclosed quote"},
		{"long unit", "# kelops: unit=" + strings.Repeat("u", 33) + "\n", Header{}, "unit is longer"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := ParseHeader(c.content)
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("error = %v, expected substring %q", err, c.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("error: %v", err)
			}
			if got != c.want {
				t.Fatalf("header = %+v, expected %+v", got, c.want)
			}
		})
	}
}

func TestParseOutput(t *testing.T) {
	ok := map[string]float64{
		"42":          42,
		"42\n":        42,
		"  412.5\r\n": 412.5,
		"-3":          -3,
		"0":           0,
		"1e3":         1000,
		"\ufeff7":     7,
	}
	for in, want := range ok {
		got, err := ParseOutput(in)
		if err != nil || got != want {
			t.Fatalf("ParseOutput(%q) = %v, %v; expected %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "  \n", "hello", "12 items", "1\n2", "NaN", "Inf", "-Inf", "1,5"} {
		if _, err := ParseOutput(in); err == nil {
			t.Fatalf("ParseOutput(%q) must return an error", in)
		}
	}
}
