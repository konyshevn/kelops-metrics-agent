package collect

import (
	"errors"
	"testing"
	"time"

	"kelops-metrics-agent/internal/metric"
)

type fakeSource struct {
	cpu    float64
	cpuErr error
	mem    MemStat
	disks  []DiskStat
}

func (f fakeSource) CPUPercent() (float64, error) { return f.cpu, f.cpuErr }
func (f fakeSource) Memory() (MemStat, error)      { return f.mem, nil }
func (f fakeSource) Disks() ([]DiskStat, error)    { return f.disks, nil }

func key(p metric.Point) string {
	if m := p.Labels["mount"]; m != "" {
		return p.Name + "{" + m + "}"
	}
	return p.Name
}

func TestCollect_SystemMetrics(t *testing.T) {
	src := fakeSource{
		cpu: 42.123,
		mem: MemStat{UsedPercent: 68.456, Used: 5_400_000_000, Total: 8_000_000_000},
		disks: []DiskStat{
			{Mount: "/", Device: "/dev/sda1", FSType: "ext4", Total: 100, Free: 31, UsedPercent: 69},
			{Mount: "/data", Device: "/dev/sdb1", FSType: "xfs", Total: 200, Free: 50, UsedPercent: 75},
		},
	}
	s := NewSystem(src, "api-1", nil)
	s.now = func() time.Time { return time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC) }
	points, errs := s.Collect()
	if len(errs) != 0 {
		t.Fatalf("errors: %v", errs)
	}

	got := map[string]metric.Point{}
	for _, p := range points {
		got[key(p)] = p
		if p.Host != "api-1" || p.Type != metric.TypeGauge || p.Time.IsZero() {
			t.Fatalf("common point fields %s: %+v", key(p), p)
		}
	}
	want := map[string]float64{
		"cpu.percent":              42.12,
		"mem.used_percent":         68.46,
		"mem.used_bytes":           5_400_000_000,
		"mem.total_bytes":          8_000_000_000,
		"disk.free_percent{/}":     31,
		"disk.free_bytes{/}":       31,
		"disk.total_bytes{/}":      100,
		"disk.free_percent{/data}": 25,
		"disk.free_bytes{/data}":   50,
		"disk.total_bytes{/data}":  200,
	}
	if len(got) != len(want) {
		t.Fatalf("points %d, expected %d: %v", len(got), len(want), got)
	}
	for k, v := range want {
		if p, ok := got[k]; !ok || p.Value != v {
			t.Fatalf("%s = %v, expected %v", k, got[k].Value, v)
		}
	}
	if got["cpu.percent"].Unit != "%" || got["mem.used_bytes"].Unit != "bytes" {
		t.Fatalf("units: cpu=%q mem=%q", got["cpu.percent"].Unit, got["mem.used_bytes"].Unit)
	}
}

func TestCollect_PartialFailure(t *testing.T) {
	src := fakeSource{cpuErr: errors.New("boom"), mem: MemStat{UsedPercent: 10, Used: 1, Total: 10}}
	points, errs := NewSystem(src, "h", nil).Collect()
	if len(errs) != 1 {
		t.Fatalf("expected one error, got %v", errs)
	}
	for _, p := range points {
		if p.Name == "cpu.percent" {
			t.Fatal("the CPU metric must not be sent when reading fails")
		}
	}
	if len(points) != 3 {
		t.Fatalf("memory must still be collected despite the CPU failure, points: %d", len(points))
	}
}

func TestCollect_ClampsPercent(t *testing.T) {
	src := fakeSource{cpu: 140, mem: MemStat{UsedPercent: -3}}
	points, _ := NewSystem(src, "h", nil).Collect()
	for _, p := range points {
		if p.Unit == "%" && (p.Value < 0 || p.Value > 100) {
			t.Fatalf("percentage out of range: %s = %v", p.Name, p.Value)
		}
	}
}

func TestFilterDisks(t *testing.T) {
	in := []DiskStat{
		{Mount: "/", Device: "/dev/sda1", FSType: "ext4", Total: 100},
		{Mount: "/etc/hosts", Device: "/dev/sda1", FSType: "ext4", Total: 100}, // duplicate of a device
		{Mount: "/data", Device: "/dev/sdb1", FSType: "xfs", Total: 100},
		{Mount: "/dev/shm", Device: "tmpfs", FSType: "tmpfs", Total: 100},
		{Mount: "/snap/core/123", Device: "/dev/loop1", FSType: "ext4", Total: 100},
		{Mount: "/run/user/1000", Device: "x", FSType: "ext4", Total: 100},
		{Mount: "/empty", Device: "/dev/sdc1", FSType: "ext4", Total: 0},
		{Mount: "/boot/efi", Device: "/dev/sda15", FSType: "vfat", Total: 100},
	}

	got := filterDisks(in, nil)
	if len(got) != 2 || got[0].Mount != "/" || got[1].Mount != "/data" {
		t.Fatalf("by default expected [/ /data], got %+v", got)
	}

	got = filterDisks(in, map[string]bool{"/data": true, "/dev/shm": true})
	if len(got) != 2 || got[0].Mount != "/data" || got[1].Mount != "/dev/shm" {
		t.Fatalf("include must take the listed partitions without filtering by type: %+v", got)
	}

	got = filterDisks(in, map[string]bool{"/": true, "/etc/hosts": true})
	if len(got) != 2 {
		t.Fatalf("with an explicit include, duplicates of a device are not merged: %+v", got)
	}
}

func TestFilterDisks_ShortestMountWins(t *testing.T) {
	in := []DiskStat{
		{Mount: "/var/data", Device: "/dev/sdb1", FSType: "ext4", Total: 1},
		{Mount: "/mnt", Device: "/dev/sdb1", FSType: "ext4", Total: 1},
	}
	got := filterDisks(in, nil)
	if len(got) != 1 || got[0].Mount != "/mnt" {
		t.Fatalf("expected /mnt, got %+v", got)
	}
}
