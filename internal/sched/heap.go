package sched

import (
	"os"
	"runtime"
)

// logHeap writes the supervisor's heap to supervisor.log when WAVEGO_TEST_HEAP=1, for the memory test of
// internal/e2e. heap_sys is the heap the process holds from the system, a high-water mark of its use.
func (r *runner) logHeap() {
	if os.Getenv("WAVEGO_TEST_HEAP") != "1" {
		return
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	r.log.Info("heap", "heap_alloc", ms.HeapAlloc, "heap_sys", ms.HeapSys, "heap_inuse", ms.HeapInuse,
		"sys", ms.Sys, "num_gc", ms.NumGC)
}
