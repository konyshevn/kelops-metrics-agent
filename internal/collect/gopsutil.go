package collect

import (
	"errors"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/mem"
)

// GopsutilSource reads OS data through gopsutil (Linux, Windows, macOS).
type GopsutilSource struct{}

func (GopsutilSource) CPUPercent() (float64, error) {
	v, err := cpu.Percent(0, false)
	if err != nil {
		return 0, err
	}
	if len(v) == 0 {
		return 0, errors.New("no cpu data")
	}
	return v[0], nil
}

func (GopsutilSource) Memory() (MemStat, error) {
	vm, err := mem.VirtualMemory()
	if err != nil {
		return MemStat{}, err
	}
	return MemStat{UsedPercent: vm.UsedPercent, Used: vm.Used, Total: vm.Total}, nil
}

func (GopsutilSource) Disks() ([]DiskStat, error) {
	parts, err := disk.Partitions(false)
	if err != nil {
		return nil, err
	}
	out := make([]DiskStat, 0, len(parts))
	for _, p := range parts {
		u, err := disk.Usage(p.Mountpoint)
		if err != nil {
			continue // partition is unavailable (for example an empty drive): skip it
		}
		out = append(out, DiskStat{
			Mount: p.Mountpoint, Device: p.Device, FSType: p.Fstype,
			Total: u.Total, Free: u.Free, UsedPercent: u.UsedPercent,
		})
	}
	return out, nil
}
