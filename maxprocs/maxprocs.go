// Package maxprocs sets GOMAXPROCS for a server running under a small CPU
// quota.
//
// The Go runtime derives GOMAXPROCS from the cgroup CPU quota (docker --cpus,
// Kubernetes limits.cpu) but never goes below 2. Under a quota of one CPU or
// less, two busy threads use up the quota early in each scheduling period
// (100 ms by default) and the kernel stops the process for the rest of it, so
// a server that is otherwise fast answers some requests tens of milliseconds
// late. [FitQuota] lowers GOMAXPROCS to 1 in that case.
//
// GOMAXPROCS belongs to the whole process: call FitQuota from a program's main
// package, not from a library.
package maxprocs

import (
	"io/fs"
	"log/slog"
	"os"
	"path"
	"runtime"
	"strconv"
	"strings"

	"github.com/suprbdev/pdbcore/internal/cgroup"
)

// runtimeFloor is the lowest GOMAXPROCS the runtime derives from a quota.
const runtimeFloor = 2

// FitQuota sets GOMAXPROCS to 1, logs that to log and returns true when the
// process runs under a CPU quota of one CPU or less and GOMAXPROCS is the
// runtime's own choice of 2. It changes nothing when the GOMAXPROCS
// environment variable sets a value, when GODEBUG=containermaxprocs=0 turned
// the runtime's use of the quota off on a machine with more CPUs, or on
// systems without cgroups.
//
// The runtime stops following quota changes once GOMAXPROCS is set, so a
// quota raised while the process runs only counts after a restart.
func FitQuota(log *slog.Logger) bool {
	quota, ok := Quota()
	if !ok || !tooSmall(quota, runtime.GOMAXPROCS(0), os.Getenv("GOMAXPROCS")) {
		return false
	}
	runtime.GOMAXPROCS(1)
	log.Info("GOMAXPROCS set to 1 to avoid CPU throttling: the CPU quota is 1 or less", "cpu_quota", quota)
	return true
}

// tooSmall reports whether procs, the current GOMAXPROCS, is the runtime's
// floor over a quota that one thread uses up. env is the GOMAXPROCS
// environment variable, which the runtime ignores unless it is a positive
// integer.
func tooSmall(quota float64, procs int, env string) bool {
	if n, err := strconv.Atoi(env); err == nil && n > 0 {
		return false
	}
	return quota <= 1 && procs == runtimeFloor
}

// Quota returns the CPU quota of the process's cgroup (v1 or v2) in CPUs, and
// false when there is none or it cannot be read. Like the runtime, it does
// not look at parent cgroups.
func Quota() (float64, bool) { return quota(os.DirFS("/")) }

// quota is Quota reading /proc and the cgroup mounts from root.
func quota(root fs.FS) (float64, bool) {
	dir, v1, ok := cgroup.Dir(root, "cpu")
	if !ok {
		return 0, false
	}
	var limit, period string
	if v1 {
		limit = cgroup.Value(root, path.Join(dir, "cpu.cfs_quota_us"))
		period = cgroup.Value(root, path.Join(dir, "cpu.cfs_period_us"))
	} else {
		limit, period, _ = strings.Cut(cgroup.Value(root, path.Join(dir, "cpu.max")), " ")
	}
	l, errLimit := strconv.ParseInt(limit, 10, 64)
	p, errPeriod := strconv.ParseInt(period, 10, 64)
	if errLimit != nil || errPeriod != nil || l <= 0 || p <= 0 {
		return 0, false
	}
	return float64(l) / float64(p), true
}
