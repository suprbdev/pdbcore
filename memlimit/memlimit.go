// Package memlimit fits the Go garbage collector to the memory limit of a
// server's container.
//
// The Go runtime does not read the cgroup memory limit (docker --memory,
// Kubernetes limits.memory). With its default GOGC of 100 a server with a small
// live heap collects very often, which costs a large share of a small CPU
// limit. [FitLimit] lets the heap grow further between collections, and sets
// the runtime's memory limit so that the collector works harder before the
// container runs out of memory.
//
// Both settings belong to the whole process: call FitLimit from a program's
// main package, not from a library.
package memlimit

import (
	"io/fs"
	"log/slog"
	"math"
	"os"
	"path"
	"runtime/debug"
	"runtime/metrics"
	"strconv"

	"github.com/suprbdev/pdbcore/internal/cgroup"
)

const (
	// minLimit is the smallest container memory limit FitLimit acts on.
	minLimit = 128 << 20
	// minReserve is the least memory left to the container next to the
	// runtime's memory limit. A loaded server goes over that limit by tens of
	// megabytes however large the container is: the pages of the executable
	// do not count towards it, and neither does what is allocated while a
	// collection runs.
	minReserve = 64 << 20
	// reserveDivisor makes the reserve a fifth of a larger container's limit.
	reserveDivisor = 5
	// gcPercent is the GOGC value set under a memory limit.
	gcPercent = 400
	// defaultGCPercent is the runtime's own GOGC value.
	defaultGCPercent = 100
	// v1Unlimited is a little below the value of memory.limit_in_bytes in a
	// cgroup v1 without a limit, which depends on the page size.
	v1Unlimited = 1 << 62
)

// FitLimit sets the runtime's memory limit (GOMEMLIMIT) to the memory limit of
// the process's cgroup less a reserve, the larger of 20% and 64 MiB, and GOGC to
// 400, logs that to log and returns true. It changes nothing and returns false
// without a cgroup memory limit, or when that is below 128 MiB.
//
// A value that is already set, by the GOMEMLIMIT or GOGC environment variable or
// by the program, is kept. GOGC is only raised while the runtime's memory limit
// leaves the reserve free, so GOMEMLIMIT=off keeps both defaults.
//
// The limit is read once: one that changes while the process runs only counts
// after a restart.
func FitLimit(log *slog.Logger) bool {
	limit, ok := Limit()
	if !ok {
		return false
	}
	now := settings{memLimit: debug.SetMemoryLimit(-1), gcPercent: currentGCPercent()}
	want := fit(limit, now, os.Getenv("GOMEMLIMIT") != "", os.Getenv("GOGC") != "")
	if want == now {
		return false
	}
	debug.SetMemoryLimit(want.memLimit)
	if want.gcPercent != now.gcPercent {
		debug.SetGCPercent(want.gcPercent)
	}
	log.Info("garbage collector fitted to the container's memory limit",
		"memory_limit", limit, "gomemlimit", want.memLimit, "gogc", want.gcPercent)
	return true
}

// Values returns the GOMEMLIMIT and GOGC values FitLimit sets for a container
// memory limit in bytes when neither is set yet, and false when it sets none
// because the limit is below 128 MiB.
func Values(limit int64) (memLimit int64, gcPercent int, ok bool) {
	want := fit(limit, settings{memLimit: math.MaxInt64, gcPercent: defaultGCPercent}, false, false)
	if want.memLimit == math.MaxInt64 {
		return 0, 0, false
	}
	return want.memLimit, want.gcPercent, true
}

// settings are the runtime's memory limit in bytes and its GOGC value.
type settings struct {
	memLimit  int64
	gcPercent int
}

// fit returns the settings for a cgroup limit in bytes, given the current ones
// and whether the environment sets each of them.
func fit(limit int64, now settings, envLimit, envGC bool) settings {
	want := now
	if limit < minLimit {
		return want
	}
	share := limit - max(limit/reserveDivisor, minReserve)
	if !envLimit && now.memLimit == math.MaxInt64 {
		want.memLimit = share
	}
	if !envGC && now.gcPercent == defaultGCPercent && want.memLimit <= share {
		want.gcPercent = gcPercent
	}
	return want
}

// currentGCPercent returns the GOGC value in force, -1 when it is off.
func currentGCPercent() int {
	s := []metrics.Sample{{Name: "/gc/gogc:percent"}}
	metrics.Read(s)
	if s[0].Value.Kind() != metrics.KindUint64 || s[0].Value.Uint64() > math.MaxInt32 {
		return -1
	}
	return int(s[0].Value.Uint64())
}

// Limit returns the memory limit of the process's cgroup (v1 or v2) in bytes,
// and false when there is none or it cannot be read. It does not look at
// parent cgroups.
func Limit() (int64, bool) { return limit(os.DirFS("/")) }

// limit is Limit reading /proc and the cgroup mounts from root.
func limit(root fs.FS) (int64, bool) {
	dir, v1, ok := cgroup.Dir(root, "memory")
	if !ok {
		return 0, false
	}
	name := "memory.max"
	if v1 {
		name = "memory.limit_in_bytes"
	}
	n, err := strconv.ParseInt(cgroup.Value(root, path.Join(dir, name)), 10, 64)
	if err != nil || n <= 0 || v1 && n >= v1Unlimited {
		return 0, false
	}
	return n, true
}
