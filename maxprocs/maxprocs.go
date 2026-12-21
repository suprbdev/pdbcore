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
	"bufio"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"runtime"
	"strconv"
	"strings"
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
	group, v1, ok := cpuCgroup(root)
	if !ok {
		return 0, false
	}
	dir, ok := cgroupDir(root, group, v1)
	if !ok {
		return 0, false
	}
	var limit, period string
	if v1 {
		limit = readValue(root, path.Join(dir, "cpu.cfs_quota_us"))
		period = readValue(root, path.Join(dir, "cpu.cfs_period_us"))
	} else {
		limit, period, _ = strings.Cut(readValue(root, path.Join(dir, "cpu.max")), " ")
	}
	l, errLimit := strconv.ParseInt(limit, 10, 64)
	p, errPeriod := strconv.ParseInt(period, 10, 64)
	if errLimit != nil || errPeriod != nil || l <= 0 || p <= 0 {
		return 0, false
	}
	return float64(l) / float64(p), true
}

// cpuCgroup returns the path of the process's cgroup in the hierarchy with
// the cpu controller, and whether that is a v1 hierarchy. A v1 hierarchy with
// the controller takes precedence over the v2 one.
func cpuCgroup(root fs.FS) (group string, v1, ok bool) {
	for line := range lines(root, "proc/self/cgroup") {
		f := strings.SplitN(line, ":", 3)
		switch {
		case len(f) != 3:
		case f[0] == "0":
			group, ok = f[2], true
		case hasOption(f[1], "cpu"):
			return f[2], true, true
		}
	}
	return group, false, ok
}

// cgroupDir returns the directory of group, relative to root, below the first
// mount of its hierarchy that shows it.
func cgroupDir(root fs.FS, group string, v1 bool) (string, bool) {
	for line := range lines(root, "proc/self/mountinfo") {
		mount, source, ok := strings.Cut(line, " - ")
		m, s := strings.Fields(mount), strings.Fields(source)
		if !ok || len(m) < 5 || len(s) < 3 {
			continue
		}
		if v1 && (s[0] != "cgroup" || !hasOption(s[2], "cpu")) || !v1 && s[0] != "cgroup2" {
			continue
		}
		rel, ok := below(unescape(m[3]), group)
		if !ok {
			continue
		}
		return strings.TrimPrefix(path.Join(unescape(m[4]), rel), "/"), true
	}
	return "", false
}

// below returns the path of group relative to mountRoot, the part of the
// hierarchy a mount shows, and false when the mount does not show group.
func below(mountRoot, group string) (string, bool) {
	rel := group
	if mountRoot != "/" {
		var ok bool
		if rel, ok = strings.CutPrefix(group, mountRoot); !ok || rel != "" && rel[0] != '/' {
			return "", false
		}
	}
	return rel, rel != "/.." && !strings.HasPrefix(rel, "/../")
}

func hasOption(list, option string) bool {
	for o := range strings.SplitSeq(list, ",") {
		if o == option {
			return true
		}
	}
	return false
}

// unescape decodes the octal escapes of a mountinfo path.
func unescape(s string) string {
	return strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`).Replace(s)
}

// lines yields the lines of the file name, or none when it cannot be read.
func lines(root fs.FS, name string) func(yield func(string) bool) {
	return func(yield func(string) bool) {
		f, err := root.Open(name)
		if err != nil {
			return
		}
		defer func() { _ = f.Close() }()
		sc := bufio.NewScanner(f)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			if !yield(sc.Text()) {
				return
			}
		}
	}
}

func readValue(root fs.FS, name string) string {
	b, err := fs.ReadFile(root, name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
