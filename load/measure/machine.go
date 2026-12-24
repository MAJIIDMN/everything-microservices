package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Machine is the state of this laptop. A run on battery or a hot processor is another experiment, and
// afterwards nobody would remember it.
type Machine struct {
	OnBattery   bool    `json:"on_battery"`
	Hottest     float64 `json:"hottest_celsius"`
	Throttled   int     `json:"throttled"` // how often a core was slowed down because of its heat, since the start of the computer
	Load        float64 `json:"load"`      // of the last minute
	FreeMB      int     `json:"free_mb"`
	OtherWork   int     `json:"other_containers"` // that run and do not belong to the measurements
	Governor    string  `json:"governor"`
	Description string  `json:"description"`
}

func read(path string) string {
	content, _ := os.ReadFile(path) // a value that this computer does not have stays empty
	return strings.TrimSpace(string(content))
}

func number(text string) float64 {
	value, _ := strconv.ParseFloat(text, 64)
	return value
}

// field returns the text behind a name in a file such as /proc/meminfo.
func field(path, name string) string {
	for line := range strings.Lines(read(path)) {
		if key, value, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(key) == name {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func machine(ctx context.Context) Machine {
	var m Machine
	mains, _ := filepath.Glob("/sys/class/power_supply/A*/online")
	for _, path := range mains {
		m.OnBattery = read(path) == "0"
	}
	zones, _ := filepath.Glob("/sys/class/thermal/thermal_zone*/temp")
	for _, path := range zones {
		m.Hottest = max(m.Hottest, number(read(path))/1000)
	}
	cores, _ := filepath.Glob("/sys/devices/system/cpu/cpu*/thermal_throttle/core_throttle_count")
	for _, path := range cores {
		m.Throttled += int(number(read(path)))
	}
	m.Load = number(strings.Split(read("/proc/loadavg")+" ", " ")[0])
	m.FreeMB = int(number(strings.TrimSuffix(field("/proc/meminfo", "MemAvailable"), " kB")) / 1024)
	names, _ := docker(ctx, "ps", "--format", "{{.Names}}")
	for name := range strings.Lines(names) {
		if !strings.HasPrefix(name, "everything-ms-load-") {
			m.OtherWork++
		}
	}
	m.Governor = read("/sys/devices/system/cpu/cpu0/cpufreq/scaling_governor")
	version, _ := docker(ctx, "version", "--format", "{{.Server.Version}}")
	m.Description = field("/proc/cpuinfo", "model name") + ", Linux " + read("/proc/sys/kernel/osrelease") + ", Docker " + strings.TrimSpace(version)
	return m
}
