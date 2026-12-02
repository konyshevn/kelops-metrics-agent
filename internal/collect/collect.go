// Package collect collects system metrics: CPU, memory, disks.
package collect

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"kelops-metrics-agent/internal/metric"
)

// MemStat is the state of RAM.
type MemStat struct {
	UsedPercent float64
	Used        uint64
	Total       uint64
}

// DiskStat is the state of one partition.
type DiskStat struct {
	Mount       string
	Device      string
	FSType      string
	Total       uint64
	Free        uint64
	UsedPercent float64
}

// Source is the source of raw OS data (replaced in tests).
type Source interface {
	// CPUPercent returns CPU load in percent since the previous call.
	CPUPercent() (float64, error)
	Memory() (MemStat, error)
	Disks() ([]DiskStat, error)
}

// System collects system metric points.
type System struct {
	src     Source
	host    string
	include map[string]bool
	now     func() time.Time
}

// NewSystem creates a collector. If includeMounts is not empty, only those partitions are collected.
func NewSystem(src Source, host string, includeMounts []string) *System {
	inc := make(map[string]bool, len(includeMounts))
	for _, m := range includeMounts {
		if m = strings.TrimSpace(m); m != "" {
			inc[m] = true
		}
	}
	return &System{src: src, host: host, include: inc, now: time.Now}
}

// Prime takes the first CPU sample: load is computed as the difference between two calls.
func (s *System) Prime() {
	_, _ = s.src.CPUPercent()
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

func clampPercent(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

// Collect returns the points that could be collected and errors for those that could not.
func (s *System) Collect() ([]metric.Point, []error) {
	now := s.now()
	var points []metric.Point
	var errs []error

	add := func(name string, v float64, unit string, labels map[string]string) {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return
		}
		points = append(points, metric.Point{
			Time: now, Name: name, Value: v, Host: s.host,
			Type: metric.TypeGauge, Labels: labels, Unit: unit,
		})
	}

	if v, err := s.src.CPUPercent(); err != nil {
		errs = append(errs, fmt.Errorf("cpu: %w", err))
	} else {
		add("cpu.percent", round2(clampPercent(v)), "%", nil)
	}

	if m, err := s.src.Memory(); err != nil {
		errs = append(errs, fmt.Errorf("memory: %w", err))
	} else {
		add("mem.used_percent", round2(clampPercent(m.UsedPercent)), "%", nil)
		add("mem.used_bytes", float64(m.Used), "bytes", nil)
		add("mem.total_bytes", float64(m.Total), "bytes", nil)
	}

	disks, err := s.src.Disks()
	if err != nil {
		errs = append(errs, fmt.Errorf("disk: %w", err))
	}
	for _, d := range filterDisks(disks, s.include) {
		add("disk.free_percent", round2(clampPercent(100-d.UsedPercent)), "%", map[string]string{"mount": d.Mount})
		add("disk.free_bytes", float64(d.Free), "bytes", map[string]string{"mount": d.Mount})
		add("disk.total_bytes", float64(d.Total), "bytes", map[string]string{"mount": d.Mount})
	}
	return points, errs
}

var excludedFS = map[string]bool{
	"tmpfs": true, "devtmpfs": true, "overlay": true, "squashfs": true, "iso9660": true,
	"proc": true, "sysfs": true, "cgroup": true, "cgroup2": true, "efivarfs": true,
	"ramfs": true, "autofs": true, "fuse.lxcfs": true,
}

var excludedMountPrefixes = []string{"/snap/", "/var/lib/docker/", "/var/lib/containers/", "/run/", "/boot/efi"}

func excluded(d DiskStat) bool {
	if excludedFS[strings.ToLower(d.FSType)] {
		return true
	}
	for _, p := range excludedMountPrefixes {
		if strings.HasPrefix(d.Mount, p) {
			return true
		}
	}
	return false
}

// filterDisks drops system and empty partitions and duplicate mounts of one device (keeping the mount
// point with the shortest path), and sorts the result. If include is not empty, only the listed
// partitions are taken, without deduplication: the user chose them explicitly.
func filterDisks(in []DiskStat, include map[string]bool) []DiskStat {
	var picked []DiskStat
	for _, d := range in {
		if d.Total == 0 || len(d.Mount) > 128 {
			continue
		}
		if len(include) > 0 {
			if !include[d.Mount] {
				continue
			}
		} else if excluded(d) {
			continue
		}
		picked = append(picked, d)
	}

	if len(include) > 0 {
		sort.Slice(picked, func(i, j int) bool { return picked[i].Mount < picked[j].Mount })
		return picked
	}

	byDevice := make(map[string]int)
	var res []DiskStat
	for _, d := range picked {
		if d.Device == "" {
			res = append(res, d)
			continue
		}
		if i, ok := byDevice[d.Device]; ok {
			if len(d.Mount) < len(res[i].Mount) {
				res[i] = d
			}
			continue
		}
		byDevice[d.Device] = len(res)
		res = append(res, d)
	}
	sort.Slice(res, func(i, j int) bool { return res[i].Mount < res[j].Mount })
	return res
}
