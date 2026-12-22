// Package tune suggests the server settings of pdbq and pdbr that depend on
// where they run and what they are for: the size of the connection pool, the
// Go runtime's GOMAXPROCS, GOGC and GOMEMLIMIT, and session settings of the
// database connections.
//
// [Suggest] is a pure function from what was detected and given to the
// suggestions, so that a product can add its own settings to the [Report]
// before printing it. The suggestions are estimates: the pool metrics under
// real traffic tell whether they fit.
package tune

import (
	"fmt"
	"math"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/suprbdev/pdbcore/maxprocs"
	"github.com/suprbdev/pdbcore/memlimit"
	"github.com/suprbdev/pdbcore/pgexec"
)

// Goal is what the suggestions aim for.
type Goal string

// The goals.
const (
	// Balanced aims for good speed with room to spare on the database.
	Balanced Goal = "balanced"
	// Throughput aims for the most requests per second, using more memory
	// and connections.
	Throughput Goal = "throughput"
	// Latency aims for fast single requests.
	Latency Goal = "latency"
	// Small aims for the least memory and the fewest connections.
	Small Goal = "small"
)

// Goals lists the goals, the default first.
var Goals = []Goal{Balanced, Throughput, Latency, Small}

// ParseGoal returns the goal named s; "" is [Balanced].
func ParseGoal(s string) (Goal, error) {
	if s == "" {
		return Balanced, nil
	}
	for _, g := range Goals {
		if string(g) == s {
			return g, nil
		}
	}
	names := make([]string, len(Goals))
	for i, g := range Goals {
		names[i] = string(g)
	}
	return "", fmt.Errorf("unknown goal %q (want %s)", s, strings.Join(names, ", "))
}

// Basis tells what a suggestion rests on.
type Basis string

// The bases.
const (
	// Detected values come from the container, the process or the database.
	Detected Basis = "detected"
	// Given values come from the command line.
	Given Basis = "given"
	// Assumed values stand in for ones that were neither detected nor given.
	Assumed Basis = "assumed"
	// Measured values were chosen by running a workload.
	Measured Basis = "measured"
)

// Kind tells where a setting goes.
type Kind string

// The kinds.
const (
	// Config settings go into the config file, under their dotted name.
	Config Kind = "config"
	// Env settings are environment variables of the process.
	Env Kind = "env"
	// URLParam settings are runtime parameters added to the query string of
	// database.url, which every pooled connection then sets.
	URLParam Kind = "url"
)

// Host is what the process sees of the machine or container it runs in.
type Host struct {
	// CPUQuota is the cgroup CPU quota in CPUs, 0 without one.
	CPUQuota float64 `json:"cpu_quota,omitempty"`
	// MemoryLimit is the cgroup memory limit in bytes, 0 without one.
	MemoryLimit int64 `json:"memory_limit,omitempty"`
	// NumCPU is the number of CPUs the process may run on.
	NumCPU int `json:"num_cpu"`
	// GOMAXPROCS, GOGC and GOMEMLIMIT are the environment variables, "" when
	// unset.
	GOMAXPROCS string `json:"GOMAXPROCS,omitempty"`
	GOGC       string `json:"GOGC,omitempty"`
	GOMEMLIMIT string `json:"GOMEMLIMIT,omitempty"`
}

// DetectHost reads the cgroup limits, the CPU count and the environment of
// the current process.
func DetectHost() Host {
	h := Host{
		NumCPU:     runtime.NumCPU(),
		GOMAXPROCS: os.Getenv("GOMAXPROCS"),
		GOGC:       os.Getenv("GOGC"),
		GOMEMLIMIT: os.Getenv("GOMEMLIMIT"),
	}
	if q, ok := maxprocs.Quota(); ok {
		h.CPUQuota = q
	}
	if l, ok := memlimit.Limit(); ok {
		h.MemoryLimit = l
	}
	return h
}

// Input is what [Suggest] works from.
type Input struct {
	Goal Goal
	Host Host
	// Server is nil when the database could not be read.
	Server *Server
	// DBCPUs is the database server's CPU count, 0 when not given.
	DBCPUs int
	// Replicas is the number of instances sharing the database, 0 when not
	// given.
	Replicas int
	// MaxConns is the configured database.max_conns; 0 is the pgx default.
	MaxConns int
	// MetricsNamespace is the product's metrics namespace, such as "pdbq",
	// copied to the report.
	MetricsNamespace string
}

// Suggestion is one setting.
type Suggestion struct {
	// Name is the dotted config key, the environment variable or the
	// runtime parameter.
	Name    string `json:"name"`
	Kind    Kind   `json:"kind"`
	Current string `json:"current"`
	// From tells where the current value comes from when it is not set
	// explicitly: "default", "set by serve", "CPU quota" and so on.
	From      string `json:"from,omitempty"`
	Suggested string `json:"suggested"`
	Basis     Basis  `json:"basis"`
	Reason    string `json:"reason"`
}

// Changed reports whether the suggested value differs from the current one.
func (s Suggestion) Changed() bool { return s.Current != s.Suggested }

// Report is the result of [Suggest].
type Report struct {
	Goal   Goal    `json:"goal"`
	Host   Host    `json:"host"`
	Server *Server `json:"server,omitempty"`
	// DBCPUs and Replicas are the values used, given or assumed.
	DBCPUs        int          `json:"db_cpus"`
	DBCPUsBasis   Basis        `json:"db_cpus_basis"`
	Replicas      int          `json:"replicas"`
	ReplicasBasis Basis        `json:"replicas_basis"`
	Suggestions   []Suggestion `json:"suggestions"`
	// Sections are printed by WriteText before the suggestions.
	Sections []Section `json:"-"`
	// MetricsNamespace is the namespace of the product's metrics, which
	// WriteText names in its advice.
	MetricsNamespace string `json:"metrics_namespace,omitempty"`
	// Measurements holds a product's measurements for the JSON output.
	Measurements any      `json:"measurements,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
	// Pool is the suggested database.max_conns, for the settings a product
	// derives from it.
	Pool int `json:"-"`
	// PoolBasis is what Pool rests on.
	PoolBasis Basis `json:"-"`
}

// Section is a titled block of preformatted lines.
type Section struct {
	Title string
	Lines []string
}

// Replace replaces the suggestion with the name of s, or adds s when there
// is none.
func (r *Report) Replace(s Suggestion) {
	for i := range r.Suggestions {
		if r.Suggestions[i].Name == s.Name {
			r.Suggestions[i] = s
			return
		}
	}
	r.Add(s)
}

// Add adds a suggestion after the others of its kind; config settings come
// first, then environment variables, then URL parameters.
func (r *Report) Add(s Suggestion) {
	i := len(r.Suggestions)
	for i > 0 && kindOrder[r.Suggestions[i-1].Kind] > kindOrder[s.Kind] {
		i--
	}
	r.Suggestions = slices.Insert(r.Suggestions, i, s)
}

var kindOrder = map[Kind]int{Config: 0, Env: 1, URLParam: 2}

// Warn appends a warning.
func (r *Report) Warn(format string, args ...any) {
	r.Warnings = append(r.Warnings, fmt.Sprintf(format, args...))
}

const (
	// assumedDBCPUs stands in for the database's CPU count, which
	// PostgreSQL does not report over SQL.
	assumedDBCPUs = 4
	// minPool is the smallest pool suggested.
	minPool = 2
	// maxProcsNoQuota is the most GOMAXPROCS suggested without a CPU quota:
	// beyond it the scheduler spins more than requests gain.
	maxProcsNoQuota = 8
	// mib is a mebibyte.
	mib = 1 << 20
)

// connsPerCPU is the number of connections, across all instances, per
// database CPU for each goal.
var connsPerCPU = map[Goal]float64{Balanced: 1, Throughput: 2, Latency: 1.5, Small: 0.5}

// Suggest returns the suggestions for in: the pool size, GOMAXPROCS, GOGC and
// GOMEMLIMIT, and jit when the database could be read. Without the
// database's CPU count the pool keeps its size unless the database's
// connection limits call for a smaller one.
func Suggest(in Input) *Report {
	if in.Goal == "" {
		in.Goal = Balanced
	}
	r := &Report{Goal: in.Goal, Host: in.Host, Server: in.Server, MetricsNamespace: in.MetricsNamespace,
		DBCPUs: in.DBCPUs, DBCPUsBasis: Given, Replicas: in.Replicas, ReplicasBasis: Given}
	if r.DBCPUs <= 0 {
		r.DBCPUs, r.DBCPUsBasis = assumedDBCPUs, Assumed
	}
	if r.Replicas <= 0 {
		r.Replicas, r.ReplicasBasis = 1, Assumed
	}
	r.suggestPool(in, r.DBCPUsBasis)
	r.suggestProcs(in.Host)
	r.suggestGC(in.Host)
	if in.Server != nil {
		r.suggestJIT(*in.Server)
	}
	return r
}

func (r *Report) suggestPool(in Input, basis Basis) {
	current, from := in.MaxConns, ""
	if current <= 0 {
		current, from = max(4, in.Host.NumCPU), "pgx default"
	}
	total := int(math.Ceil(float64(r.DBCPUs) * connsPerCPU[r.Goal]))
	pool := max(minPool, ceilDiv(total, r.Replicas))
	reason := fmt.Sprintf("%s per database CPU for %s: %d in all, over %s.",
		plural(connsPerCPU[r.Goal], "connection"), r.Goal, total, plural(float64(r.Replicas), "instance"))
	if basis == Assumed {
		pool = current
		reason = "The pool size follows from the database's CPU count: pass --db-cpus."
	}
	if s := in.Server; s != nil {
		budget, why := ConnectionBudget(s.Limits)
		perInstance := budget / (r.Replicas + 1)
		if pool > perInstance {
			pool, basis = max(perInstance, 1), Detected
			reason += fmt.Sprintf(" Lowered to fit %s, shared by %s and one more during a rolling update.", why, plural(float64(r.Replicas), "instance"))
			if perInstance < minPool {
				r.Warn("the database has room for only %s per instance (%s): raise max_connections or run fewer instances", plural(float64(max(perInstance, 0)), "connection"), why)
			}
		}
		if current*r.Replicas > budget {
			r.Warn("database.max_conns %d over %s is %d connections, above the %d the database has room for (%s)", current, plural(float64(r.Replicas), "instance"), current*r.Replicas, budget, why)
		}
	}
	r.Pool, r.PoolBasis = pool, basis
	r.Add(Suggestion{Name: "database.max_conns", Kind: Config, Current: strconv.Itoa(current), From: from, Suggested: strconv.Itoa(pool), Basis: basis, Reason: reason})
}

// ConnectionBudget returns the connections the login role can use on a
// server with limits l, and a description of how they were counted. It
// leaves out the reserved connections, those of other roles, and a spare of
// a tenth or at least 3 for administration and migrations.
func ConnectionBudget(l pgexec.ConnectionLimits) (int, string) {
	others := max(l.InUse-l.RoleInUse, 0)
	open := l.MaxConnections - l.Reserved - others
	spare := max(3, open/10)
	budget := open - spare
	why := fmt.Sprintf("max_connections %d less %d reserved, %d used by other roles and %d spare", l.MaxConnections, l.Reserved, others, spare)
	if l.RoleLimit >= 0 && l.RoleLimit < budget {
		budget = l.RoleLimit
		why = fmt.Sprintf("the login role's connection limit of %d", l.RoleLimit)
	}
	return max(budget, 0), why
}

func (r *Report) suggestProcs(h Host) {
	current, from := h.NumCPU, "CPUs"
	if h.CPUQuota > 0 {
		current, from = quotaProcs(h.CPUQuota, h.NumCPU), "CPU quota"
	}
	if n, err := strconv.Atoi(h.GOMAXPROCS); err == nil && n > 0 {
		current, from = n, "GOMAXPROCS"
	}
	s := Suggestion{Name: "GOMAXPROCS", Kind: Env, Current: strconv.Itoa(current), From: from, Basis: Detected}
	var want int
	switch {
	case h.CPUQuota > 0:
		want = quotaProcs(h.CPUQuota, h.NumCPU)
		s.Reason = "Fitted to the CPU quota by the Go runtime and serve; raise the quota rather than GOMAXPROCS."
	case r.Goal == Small:
		want = min(h.NumCPU, 2)
		s.Reason = "Two threads keep the process small; the queries run in the database."
	default:
		want = min(h.NumCPU, maxProcsNoQuota)
		s.Reason = fmt.Sprintf("No CPU quota: beyond %d threads the Go scheduler spins more than requests gain. Add instances to use more CPUs.", maxProcsNoQuota)
	}
	s.Suggested = strconv.Itoa(want)
	r.Add(s)
}

// quotaProcs returns the GOMAXPROCS that the runtime and maxprocs.FitQuota
// choose under a CPU quota.
func quotaProcs(quota float64, cpus int) int {
	if quota <= 1 {
		return 1
	}
	return min(max(int(math.Ceil(quota)), 2), cpus)
}

func (r *Report) suggestGC(h Host) {
	gc := Suggestion{Name: "GOGC", Kind: Env, Current: "100", From: "default", Basis: Detected}
	ml := Suggestion{Name: "GOMEMLIMIT", Kind: Env, Current: "off", From: "default", Basis: Detected}
	fitLimit, fitGC, fitted := memlimit.Values(h.MemoryLimit)
	if h.MemoryLimit > 0 && fitted {
		gc.Current, gc.From = strconv.Itoa(fitGC), "set by serve"
		ml.Current, ml.From = formatBytes(fitLimit), "set by serve"
	}
	if h.GOGC != "" {
		gc.Current, gc.From = h.GOGC, ""
	}
	if h.GOMEMLIMIT != "" {
		ml.Current, ml.From = h.GOMEMLIMIT, ""
	}
	gc.Suggested, ml.Suggested = gc.Current, ml.Current
	switch {
	case r.Goal == Small:
		gc.Suggested = "100"
		gc.Reason = "The default pace keeps the heap close to the memory in use, at the cost of more CPU for garbage collection."
		ml.Reason = "The memory limit only matters near it; nothing to change."
		if fitted {
			ml.Suggested = formatBytes(fitLimit)
		}
	case h.MemoryLimit > 0 && fitted:
		gc.Suggested, ml.Suggested = strconv.Itoa(fitGC), formatBytes(fitLimit)
		gc.Reason = "Fewer collections, which take a large share of a small CPU limit with large responses."
		ml.Reason = "The container's memory limit less a reserve, the larger of 20% and 64 MiB, so that the collector works harder before the container runs out of memory."
	case h.MemoryLimit > 0:
		gc.Reason = "The container's memory limit is below 128 MiB: no room for a larger heap."
		ml.Reason = gc.Reason
	default:
		gc.Reason = "No container memory limit. Set one and serve fits both, or set GOMEMLIMIT to about 80% of the memory the process may use and GOGC=400."
		ml.Reason = gc.Reason
		if n, err := strconv.Atoi(h.GOGC); err == nil && n > 100 && h.GOMEMLIMIT == "" {
			r.Warn("GOGC=%d without GOMEMLIMIT and without a container memory limit: nothing bounds the heap", n)
		}
	}
	r.Add(gc)
	r.Add(ml)
}

func (r *Report) suggestJIT(s Server) {
	j := Suggestion{Name: "jit", Kind: URLParam, Current: "off", Suggested: "off", Basis: Detected}
	if s.JIT {
		j.Current = "on"
		j.Reason = "API queries are short. JIT compiles every query whose estimated cost passes jit_above_cost, which adds tens of milliseconds to queries that take a few. Keep it on for aggregates over millions of rows."
	} else {
		j.Reason = "Off already."
	}
	r.Add(j)
}

func ceilDiv(a, b int) int { return (a + b - 1) / b }

// plural formats n with noun, adding an s unless n is 1.
func plural(n float64, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return strconv.FormatFloat(n, 'f', -1, 64) + " " + noun
}

// formatBytes formats n in whole MiB, rounded down, as GOMEMLIMIT accepts
// it.
func formatBytes(n int64) string {
	return strconv.FormatInt(n/mib, 10) + "MiB"
}
