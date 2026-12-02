// Package metric holds the shared metric point model used by all parts of the agent.
package metric

import (
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	TypeGauge   = "gauge"
	TypeCounter = "counter"
)

// MaxNameLen is the metric name length limit on the ingest side.
const MaxNameLen = 200

// Point is one metric point before sending. Value is always a finite number.
type Point struct {
	Time   time.Time
	Name   string
	Value  float64
	Host   string
	Type   string
	Labels map[string]string
	Unit   string
	Title  string
}

// ValidName checks a name against the ingest rules: a-z 0-9 _ . - , up to 200 bytes.
func ValidName(s string) bool {
	if s == "" || len(s) > MaxNameLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '.' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

// String prints a point in a form convenient for --dry-run: name{k=v} = value unit  [type].
func (p Point) String() string {
	var b strings.Builder
	b.WriteString(p.Name)
	if len(p.Labels) > 0 {
		keys := make([]string, 0, len(p.Labels))
		for k := range p.Labels {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(k)
			b.WriteByte('=')
			b.WriteString(p.Labels[k])
		}
		b.WriteByte('}')
	}
	b.WriteString(" = ")
	b.WriteString(strconv.FormatFloat(p.Value, 'f', -1, 64))
	if p.Unit != "" {
		b.WriteByte(' ')
		b.WriteString(p.Unit)
	}
	typ := p.Type
	if typ == "" {
		typ = TypeGauge
	}
	b.WriteString("  [")
	b.WriteString(typ)
	b.WriteByte(']')
	return b.String()
}
