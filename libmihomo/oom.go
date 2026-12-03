package libmihomo

import (
	"context"
	"runtime"
	runtimeDebug "runtime/debug"
	"runtime/metrics"
	"runtime/pprof"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/metacubex/mihomo/log"
)

// OOM watchdog for the Network Extension process.
//
// iOS jetsam compares a process' phys_footprint against an undocumented
// per-process budget. Swift estimates that budget as
// resident + os_proc_available_memory() at tunnel start and passes it through
// SetMemoryLimit. On iOS, cap that estimate at 48 MiB: the device reports
// resident + os_proc_available_memory ≈ 52 MiB, and at 40 MiB the extension was
// tripping its own trigger and closing every connection during normal browsing,
// which the user experiences as the tunnel dropping by itself. The Go side then:
//
//  1. Configure a soft runtime memory limit before the trigger point so GC
//     starts working harder before jetsam.
//  2. Poll phys_footprint inside the extension process; this keeps the guard
//     independent of Swift dispatch-source delivery.
//  3. On critical pressure, return unused memory to the kernel and measure
//     again before dropping tracked connections.

const (
	defaultMemoryLimit  = 48 * 1024 * 1024
	defaultMemorySafety = 5 * 1024 * 1024
	tunnelGCPercent     = 50

	oomFastPoll = 100 * time.Millisecond
	oomWarnPoll = 1 * time.Second
	oomSlowPoll = 10 * time.Second
)

type oomPressure uint8

const (
	oomPressureNormal oomPressure = iota
	oomPressureWarning
	oomPressureCritical
)

type oomPolicy struct {
	limit     uint64
	safety    uint64
	warnAt    uint64
	triggerAt uint64
}

type oomWatchdog struct {
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	wake   chan struct{}

	policyMu sync.RWMutex
	policy   oomPolicy

	state atomic.Uint32 // oomPressure

	previousMemoryLimit int64
	previousGCPercent   int
	lastLoggedLimit     uint64
	lastLoggedGo        int64
}

var (
	memoryLimitMu sync.Mutex
	killer        atomic.Pointer[oomWatchdog]
	memoryLimit   int64 // 0 means use defaultMemoryLimit
)

// SetMemoryLimit configures the per-process memory budget (bytes) used by the
// OOM watchdog. Pass 0 to use the default of 40 MiB. iOS estimates are capped
// at that default. Calls made while the watchdog is running take effect immediately.
func SetMemoryLimit(limit int64) {
	if limit < 0 {
		limit = 0
	}
	memoryLimitMu.Lock()
	defer memoryLimitMu.Unlock()
	memoryLimit = limit

	policy := newOOMPolicy(limit, runtime.GOOS)
	memBudget.Store(int64(policy.limit))
	if watchdog := killer.Load(); watchdog != nil {
		watchdog.updatePolicy(policy)
	}
}

// MemoryUsage returns the process phys_footprint in bytes. It is the same
// value iOS jetsam compares to the per-process memory budget.
func MemoryUsage() int64 {
	return int64(currentFootprint())
}

// NotifyMemoryPressure asks the watchdog to check the current process footprint
// immediately when the OS delivers a warning or critical pressure event.
func NotifyMemoryPressure() {
	if watchdog := killer.Load(); watchdog != nil {
		select {
		case watchdog.wake <- struct{}{}:
		default:
		}
	}
}

func startOOMKiller() {
	memoryLimitMu.Lock()
	defer memoryLimitMu.Unlock()
	if killer.Load() != nil {
		return
	}

	policy := newOOMPolicy(memoryLimit, runtime.GOOS)
	watchdog := newOOMWatchdog(policy)
	goLimit := policy.goMemoryLimit(currentFootprint(), goMemoryUsage())
	watchdog.previousMemoryLimit = runtimeDebug.SetMemoryLimit(goLimit)
	watchdog.previousGCPercent = runtimeDebug.SetGCPercent(tunnelGCPercent)
	killer.Store(watchdog)
	memBudget.Store(int64(policy.limit))
	log.Infoln("[OOM] watchdog armed: limit=%dMB warn=%dMB trigger=%dMB Go=%dMB",
		policy.limit/1024/1024,
		policy.warnAt/1024/1024,
		policy.triggerAt/1024/1024,
		goLimit/1024/1024,
	)

	go watchdog.run()
}

func stopOOMKiller() {
	memoryLimitMu.Lock()
	defer memoryLimitMu.Unlock()
	watchdog := killer.Swap(nil)
	if watchdog == nil {
		return
	}
	watchdog.stop()
	runtimeDebug.SetMemoryLimit(watchdog.previousMemoryLimit)
	runtimeDebug.SetGCPercent(watchdog.previousGCPercent)
}

func newOOMWatchdog(policy oomPolicy) *oomWatchdog {
	ctx, cancel := context.WithCancel(context.Background())
	watchdog := &oomWatchdog{
		ctx:    ctx,
		cancel: cancel,
		done:   make(chan struct{}),
		wake:   make(chan struct{}, 1),
		policy: policy,
	}
	watchdog.state.Store(uint32(oomPressureNormal))
	return watchdog
}

func (w *oomWatchdog) stop() {
	w.cancel()
	<-w.done
}

func (w *oomWatchdog) updatePolicy(policy oomPolicy) {
	w.policyMu.Lock()
	w.policy = policy
	w.policyMu.Unlock()
	goLimit := policy.goMemoryLimit(currentFootprint(), goMemoryUsage())
	runtimeDebug.SetMemoryLimit(goLimit)
	if w.lastLoggedLimit == policy.limit && w.lastLoggedGo == goLimit {
		return
	}
	w.lastLoggedLimit, w.lastLoggedGo = policy.limit, goLimit
	log.Infoln("[OOM] watchdog budget updated: limit=%dMB warn=%dMB trigger=%dMB Go=%dMB",
		policy.limit/1024/1024,
		policy.warnAt/1024/1024,
		policy.triggerAt/1024/1024,
		goLimit/1024/1024,
	)
}

func (w *oomWatchdog) currentPolicy() oomPolicy {
	w.policyMu.RLock()
	defer w.policyMu.RUnlock()
	return w.policy
}

func (w *oomWatchdog) run() {
	defer close(w.done)

	timer := time.NewTimer(oomFastPoll)
	defer timer.Stop()

	interval := oomFastPoll
	var lastTrace time.Time
	for {
		select {
		case <-w.ctx.Done():
			return
		case <-timer.C:
		case <-w.wake:
		}
		footprint := currentFootprint()
		pressure := w.evaluate(w.currentPolicy(), footprint)
		interval = nextOOMInterval(interval, pressure)
		// Growth curve for leak hunting: footprint, Go heap and goroutine count
		// together distinguish "live objects piling up" from "GC not running".
		if time.Since(lastTrace) >= 5*time.Second {
			lastTrace = time.Now()
			var ms runtime.MemStats
			runtime.ReadMemStats(&ms)
			log.Infoln("[MEM] footprint=%dMB go=%dMB heap=%dMB goroutines=%d conns=%d",
				footprint/1024/1024,
				goMemoryUsage()/1024/1024,
				ms.HeapAlloc/1024/1024,
				runtime.NumGoroutine(),
				openConnectionCount(),
			)
			// 拆开看：heap 内的对象 vs 运行时开销（span/栈/GC 元数据），
			// 这两类的处理方式完全不同。
			log.Infoln("[MEM2] inuse=%dMB idle=%dMB released=%dMB stack=%dMB span=%dMB gc=%dMB other=%dMB",
				ms.HeapInuse/1024/1024,
				ms.HeapIdle/1024/1024,
				ms.HeapReleased/1024/1024,
				ms.StackInuse/1024/1024,
				ms.MSpanInuse/1024/1024,
				ms.GCSys/1024/1024,
				ms.OtherSys/1024/1024,
			)
		}
		timer.Reset(interval)
	}
}

func (w *oomWatchdog) evaluate(policy oomPolicy, usage uint64) oomPressure {
	previous := oomPressure(w.state.Load())
	next := policy.classify(previous, usage)
	if next == oomPressureCritical && previous != oomPressureCritical {
		next = respondToMemoryPressure(policy, usage)
	}
	w.state.Store(uint32(next))
	return next
}

func newOOMPolicy(limit int64, platform string) oomPolicy {
	if limit <= 0 {
		limit = defaultMemoryLimit
	}
	if platform == "ios" {
		limit = min(limit, defaultMemoryLimit)
	}
	budget := uint64(limit)
	safety := uint64(defaultMemorySafety)
	if maxSafety := budget / 4; safety > maxSafety {
		safety = maxSafety
	}

	return oomPolicy{
		limit:     budget,
		safety:    safety,
		warnAt:    saturatingSub(budget, 2*safety),
		triggerAt: saturatingSub(budget, safety),
	}
}

// Go's soft limit covers total runtime memory minus released heap pages. Reserve
// the measured excess footprint for the rest of the extension. If the process
// already exceeds the warning threshold, avoid allowing further Go growth or
// requesting an unattainable near-zero heap because native allocations are high.
func (p oomPolicy) goMemoryLimit(footprint, goUsage uint64) int64 {
	native := saturatingSub(footprint, goUsage)
	target := saturatingSub(p.warnAt, native)
	return int64(max(target, min(goUsage, p.warnAt)))
}

func goMemoryUsage() uint64 {
	samples := [...]metrics.Sample{
		{Name: "/memory/classes/total:bytes"},
		{Name: "/memory/classes/heap/released:bytes"},
	}
	metrics.Read(samples[:])
	return samples[0].Value.Uint64() - samples[1].Value.Uint64()
}

func (p oomPolicy) classify(previous oomPressure, usage uint64) oomPressure {
	// Keep a sustained episode latched between the trigger and the warning
	// threshold. A normal working set can then re-arm the next response.
	if previous == oomPressureCritical && usage >= p.warnAt {
		return oomPressureCritical
	}
	if usage >= p.triggerAt {
		return oomPressureCritical
	}
	if usage >= p.warnAt {
		return oomPressureWarning
	}
	return oomPressureNormal
}

func nextOOMInterval(current time.Duration, pressure oomPressure) time.Duration {
	switch pressure {
	case oomPressureCritical:
		return oomFastPoll
	case oomPressureWarning:
		return oomWarnPoll
	default:
		if current < oomFastPoll {
			current = oomFastPoll
		}
		next := current * 2
		if next > oomSlowPoll {
			next = oomSlowPoll
		}
		return next
	}
}

func respondToMemoryPressure(policy oomPolicy, usage uint64) oomPressure {
	if heapDumped.CompareAndSwap(false, true) {
		dumpHeapSummary()
	}
	log.Warnln("[OOM] pressure critical: usage=%dMB/%dMB — releasing unused memory",
		usage/1024/1024,
		policy.limit/1024/1024,
	)

	logTopAllocators(6, policy.limit)
	runtimeDebug.FreeOSMemory()
	after := currentFootprint()
	log.Warnln("[OOM] after release: %dMB/%dMB", after/1024/1024, policy.limit/1024/1024)
	if after > 0 && after < policy.triggerAt {
		return policy.classify(oomPressureNormal, after)
	}
	// Deliberately no connection shedding: closing the user's connections is a
	// visible break in traffic (downloads stop, browsing stalls) and it hid the
	// real problem instead of fixing it. Keep reporting so growth stays honest.
	return oomPressureCritical
}

func saturatingSub(a, b uint64) uint64 {
	if a < b {
		return 0
	}
	return a - b
}

// heapDumped guards the one-shot heap summary per process.
var heapDumped atomic.Bool

// dumpHeapSummary writes an aggregated heap profile into the log: which call
// sites still hold memory after a forced GC. That separates a real leak (a site
// keeps growing) from fragmentation or GC lag.
func dumpProfile(b *strings.Builder, tag string) {
	lines := strings.Split(strings.TrimSpace(b.String()), "\n")
	if len(lines) > 60 {
		lines = lines[:60]
	}
	log.Infoln("[%s] begin", tag)
	for _, line := range lines {
		log.Infoln("[%s] %s", tag, line)
	}
	log.Infoln("[%s] end", tag)
}

func dumpHeapSummary() {
	runtime.GC()
	var b strings.Builder
	if err := pprof.Lookup("heap").WriteTo(&b, 1); err != nil {
		log.Warnln("[HEAP] profile failed: %v", err)
		return
	}
	dumpProfile(&b, "HEAP")

	// alloc_space names the churn instead of the survivors: on the last profile
	// the heap held 140KB while 31.6MB had been allocated since start.
	var a strings.Builder
	if err := pprof.Lookup("allocs").WriteTo(&a, 1); err == nil {
		dumpProfile(&a, "ALLOC")
	}
}
