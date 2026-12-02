//go:build !(darwin && cgo)

package libmihomo

import smemory "github.com/metacubex/sing/common/memory"

// currentFootprint falls back to sing's estimate on platforms without the
// mach task_info API (Linux/Windows builds, tests).
func currentFootprint() uint64 {
	return smemory.Total()
}
