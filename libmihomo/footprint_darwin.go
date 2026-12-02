//go:build darwin && cgo

package libmihomo

/*
#include <mach/mach.h>

// phys_footprint is the number iOS jetsam compares against the per-process
// budget. sing's accounting (smemory.Total) only sees Go + registered
// allocations and drifts below it, which made the watchdog fire too late.
static long long pc_phys_footprint(void) {
	task_vm_info_data_t info;
	mach_msg_type_number_t count = TASK_VM_INFO_COUNT;
	kern_return_t kr = task_info(mach_task_self(), TASK_VM_INFO, (task_info_t)&info, &count);
	if (kr != KERN_SUCCESS) {
		return -1;
	}
	return (long long)info.phys_footprint;
}
*/
import "C"

import smemory "github.com/metacubex/sing/common/memory"

// currentFootprint returns the process phys_footprint when the platform
// exposes it, else sing's estimate.
func currentFootprint() uint64 {
	if fp := int64(C.pc_phys_footprint()); fp > 0 {
		return uint64(fp)
	}
	return smemory.Total()
}
