package api

import (
	"os"
	"runtime"
	"strconv"
	"strings"

	"captchabypass/internal/httpx"
)

// cgroupStats reports live cgroup v2 counters: what the container really
// consumes. Docker stats on a laptop measures a different machine, these files
// are the same numbers the host bills against.
func cgroupStats() map[string]any {
	stats := map[string]any{
		"cpu_count":  runtime.NumCPU(),
		"goroutines": runtime.NumGoroutine(),
		"heap_bytes": heapBytes(),
	}
	if raw := readFile("/sys/fs/cgroup/cpu.stat"); raw != "" {
		cpu := map[string]int64{}
		for _, line := range strings.Split(raw, "\n") {
			key, value, ok := strings.Cut(line, " ")
			if !ok || key == "" {
				continue
			}
			if n, err := strconv.ParseInt(value, 10, 64); err == nil {
				cpu[key] = n
			}
		}
		stats["cpu"] = cpu
	}
	if raw := readFile("/sys/fs/cgroup/cpu.max"); raw != "" {
		stats["cpu_max"] = raw
		fields := strings.Fields(raw)
		if len(fields) == 2 {
			if quota, err := strconv.ParseInt(fields[0], 10, 64); err == nil {
				if period, err := strconv.ParseInt(fields[1], 10, 64); err == nil && period > 0 {
					stats["cores_limit"] = float64(quota) / float64(period)
				}
			}
		}
	}
	for key, path := range map[string]string{
		"mem_current": "/sys/fs/cgroup/memory.current",
		"mem_peak":    "/sys/fs/cgroup/memory.peak",
		"mem_max":     "/sys/fs/cgroup/memory.max",
	} {
		if raw := readFile(path); raw != "" {
			if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
				stats[key] = n
			}
		}
	}
	return stats
}

// connectionGroups reports how many idle-connection pools are cached.
func connectionGroups() int { return httpx.Len() }

func heapBytes() uint64 {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

func readFile(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}
