package libmihomo

import (
	"bytes"
	"runtime"
	"runtime/pprof"
	"sort"

	"github.com/google/pprof/profile"
	"github.com/metacubex/mihomo/log"
)

// logTopAllocators writes the heaviest in-use heap retainers straight into the
// session log. On iOS there is no way to pull a heap profile off the device, and
// the pprof text dump gets truncated in the log view, so parse it in-process and
// keep only what answers "who is holding the memory".
func logTopAllocators(top int, limitBytes uint64) {
	if top <= 0 {
		top = 6
	}
	runtime.GC()

	var buf bytes.Buffer
	if err := pprof.Lookup("heap").WriteTo(&buf, 0); err != nil {
		log.Warnln("[HEAP] could not capture profile: %v", err)
		return
	}
	p, err := profile.Parse(&buf)
	if err != nil {
		log.Warnln("[HEAP] could not parse profile: %v", err)
		return
	}

	idx := -1
	for i, st := range p.SampleType {
		if st.Type == "inuse_space" {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}

	type entry struct {
		name  string
		bytes int64
	}
	totals := make(map[string]int64, len(p.Sample))
	var total int64
	for _, s := range p.Sample {
		if idx >= len(s.Value) || len(s.Location) == 0 {
			continue
		}
		v := s.Value[idx]
		if v <= 0 {
			continue
		}
		total += v
		name := "unknown"
		loc := s.Location[0]
		for _, l := range loc.Line {
			if l.Function != nil && l.Function.Name != "" {
				name = l.Function.Name
				break
			}
		}
		totals[name] += v
	}

	entries := make([]entry, 0, len(totals))
	for n, b := range totals {
		entries = append(entries, entry{n, b})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].bytes > entries[j].bytes })

	log.Warnln("[HEAP] inuse total=%dMB budget=%dMB top=%d", total>>20, limitBytes>>20, top)
	for i := 0; i < len(entries) && i < top; i++ {
		share := 0
		if total > 0 {
			share = int(entries[i].bytes * 100 / total)
		}
		log.Warnln("[HEAP]   %3d%% %4dMB  %s", share, entries[i].bytes>>20, entries[i].name)
	}
}
