//go:build linux

package devops

import (
	"os"
	"runtime"
	"syscall"
)

func numCPU() int { return runtime.NumCPU() }

func diskUsage() []map[string]any {
	paths := []string{"/"}
	if d := os.Getenv("DATA_DIR"); d != "" {
		paths = append(paths, d)
	}
	var out []map[string]any
	for _, p := range paths {
		var st syscall.Statfs_t
		if err := syscall.Statfs(p, &st); err != nil {
			out = append(out, map[string]any{"path": p, "error": err.Error()})
			continue
		}
		total := st.Blocks * uint64(st.Bsize)
		free := st.Bavail * uint64(st.Bsize)
		used := 0.0
		if total > 0 {
			used = float64(total-free) * 100 / float64(total)
		}
		out = append(out, map[string]any{"path": p, "total_bytes": total, "free_bytes": free, "used_percent": used})
	}
	return out
}
