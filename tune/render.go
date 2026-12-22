package tune

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
)

// WriteJSON writes r as indented JSON.
func (r *Report) WriteJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

// WriteText writes r for a person: what was detected and assumed, each
// suggestion with its reason, the changes as a config snippet, environment
// variables and URL parameters, and the warnings. namespace is the metrics
// namespace of the closing advice on the pool metrics, such as "pdbq" for
// pdbq_db_pool_empty_acquire_wait_seconds_total; "" uses the report's
// [Report.MetricsNamespace], which the product that built the report sets.
// An embedding program keeps the product's namespace: pass "".
func (r *Report) WriteText(w io.Writer, namespace string) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Goal: %s. These are estimates; check them under real traffic (see the end).\n\n", r.Goal)
	b.WriteString("Detected\n")
	h := r.Host
	host := fmt.Sprintf("%d CPUs", h.NumCPU)
	if h.CPUQuota > 0 {
		host += ", CPU quota " + strconv.FormatFloat(h.CPUQuota, 'f', -1, 64)
	} else {
		host += ", no CPU quota"
	}
	if h.MemoryLimit > 0 {
		host += ", memory limit " + formatBytes(h.MemoryLimit)
	} else {
		host += ", no memory limit"
	}
	row(&b, "process", host)
	var env []string
	for _, e := range [][2]string{{"GOMAXPROCS", h.GOMAXPROCS}, {"GOGC", h.GOGC}, {"GOMEMLIMIT", h.GOMEMLIMIT}} {
		if e[1] != "" {
			env = append(env, e[0]+"="+e[1])
		}
	}
	if len(env) > 0 {
		row(&b, "environment", strings.Join(env, " "))
	}
	if s := r.Server; s != nil {
		l := s.Limits
		role := "no role connection limit"
		if l.RoleLimit >= 0 {
			role = fmt.Sprintf("role connection limit %d", l.RoleLimit)
		}
		row(&b, "PostgreSQL", fmt.Sprintf("%s, max_connections %d (%d reserved), %s", s.Version, l.MaxConnections, l.Reserved, role))
		row(&b, "", fmt.Sprintf("%s in use, %d of them by this role", plural(float64(l.InUse), "connection"), l.RoleInUse))
		jit := "off"
		if s.JIT {
			jit = "on"
		}
		row(&b, "", fmt.Sprintf("shared_buffers %s, work_mem %s, max_parallel_workers_per_gather %d, jit %s",
			s.SharedBuffers, s.WorkMem, s.MaxParallelWorkersPerGather, jit))
	} else {
		row(&b, "PostgreSQL", "not read")
	}
	b.WriteString("\nInput\n")
	cpus := strconv.Itoa(r.DBCPUs)
	if r.DBCPUsBasis == Assumed {
		cpus += " (assumed: PostgreSQL does not report its core count; pass --db-cpus)"
	}
	row(&b, "database CPUs", cpus)
	inst := strconv.Itoa(r.Replicas)
	if r.ReplicasBasis == Assumed {
		inst += " (assumed: pass --replicas with the number sharing the database)"
	}
	row(&b, "instances", inst)

	for _, sec := range r.Sections {
		fmt.Fprintf(&b, "\n%s\n", sec.Title)
		for _, line := range sec.Lines {
			if line == "" {
				b.WriteString("\n")
				continue
			}
			fmt.Fprintf(&b, "  %s\n", line)
		}
	}

	b.WriteString("\nSuggestions\n")
	width := 0
	for _, s := range r.Suggestions {
		width = max(width, len(s.Name))
	}
	for _, s := range r.Suggestions {
		cur := s.Current
		if s.From != "" {
			cur += " (" + s.From + ")"
		}
		change := "keep " + cur
		if s.Changed() {
			change = cur + " -> " + s.Suggested
		}
		fmt.Fprintf(&b, "  %-*s  %s  [%s]\n", width, s.Name, change, s.Basis)
		for _, line := range wrap(s.Reason, 76) {
			fmt.Fprintf(&b, "      %s\n", line)
		}
	}

	var cfg, envs, params []Suggestion
	for _, s := range r.Suggestions {
		if !s.Changed() {
			continue
		}
		switch s.Kind {
		case Config:
			cfg = append(cfg, s)
		case Env:
			envs = append(envs, s)
		case URLParam:
			params = append(params, s)
		}
	}
	if len(cfg)+len(envs)+len(params) == 0 {
		b.WriteString("\nNothing to change.\n")
	}
	if len(cfg) > 0 {
		b.WriteString("\nConfig file\n")
		writeYAML(&b, cfg)
	}
	if len(envs) > 0 {
		b.WriteString("\nEnvironment\n")
		for _, s := range envs {
			fmt.Fprintf(&b, "  %s=%s\n", s.Name, s.Suggested)
		}
	}
	if len(params) > 0 {
		b.WriteString("\nDatabase URL: add to the query string of database.url\n  ")
		for i, s := range params {
			if i > 0 {
				b.WriteString("&")
			}
			fmt.Fprintf(&b, "%s=%s", s.Name, s.Suggested)
		}
		b.WriteString("\n")
	}
	if len(r.Warnings) > 0 {
		b.WriteString("\nWarnings\n")
		for _, w := range r.Warnings {
			for i, line := range wrap(w, 74) {
				if i == 0 {
					fmt.Fprintf(&b, "  - %s\n", line)
				} else {
					fmt.Fprintf(&b, "    %s\n", line)
				}
			}
		}
	}
	if namespace == "" {
		namespace = r.MetricsNamespace
	}
	metric := "db_pool_empty_acquire_wait_seconds_total"
	if namespace != "" {
		metric = namespace + "_" + metric
	}
	fmt.Fprintf(&b, "\nCheck under real traffic: %s rising while\n"+
		"the database has idle CPU means the pool is too small; a busy database means it is\n"+
		"large enough.\n", metric)
	_, err := io.WriteString(w, b.String())
	return err
}

// wrap splits s into lines of at most width bytes at spaces.
func wrap(s string, width int) []string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(s) {
		if line != "" && len(line)+1+len(word) > width {
			lines = append(lines, line)
			line = ""
		}
		if line != "" {
			line += " "
		}
		line += word
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}

func row(b *strings.Builder, label, value string) {
	fmt.Fprintf(b, "  %-14s %s\n", label, value)
}

// writeYAML writes the dotted keys of ss as nested YAML mappings, sections
// in order of first appearance.
func writeYAML(b *strings.Builder, ss []Suggestion) {
	type entry struct{ key, value string }
	var sections []string
	keys := map[string][]entry{}
	for _, s := range ss {
		sec, key, ok := strings.Cut(s.Name, ".")
		if !ok {
			sec, key = "", s.Name
		}
		if _, seen := keys[sec]; !seen {
			sections = append(sections, sec)
		}
		keys[sec] = append(keys[sec], entry{key, s.Suggested})
	}
	for _, sec := range sections {
		es := keys[sec]
		slices.SortStableFunc(es, func(a, b entry) int { return cmp.Compare(a.key, b.key) })
		if sec == "" {
			for _, e := range es {
				fmt.Fprintf(b, "  %s: %s\n", e.key, e.value)
			}
			continue
		}
		fmt.Fprintf(b, "  %s:\n", sec)
		for _, e := range es {
			fmt.Fprintf(b, "    %s: %s\n", e.key, e.value)
		}
	}
}
