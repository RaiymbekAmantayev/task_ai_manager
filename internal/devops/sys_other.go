//go:build !linux

package devops

import "runtime"

func numCPU() int { return runtime.NumCPU() }

// diskUsage is only implemented on Linux (the production target).
func diskUsage() []map[string]any {
	return []map[string]any{{"path": "/", "error": "disk usage is available on Linux only"}}
}
