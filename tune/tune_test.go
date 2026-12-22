package tune

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/suprbdev/pdbcore/pgexec"
)

func server(maxConns, inUse, roleInUse, roleLimit int, jit bool) *Server {
	return &Server{Version: "18.1", JIT: jit, Limits: pgexec.ConnectionLimits{
		MaxConnections: maxConns, Reserved: 3, RoleLimit: roleLimit, InUse: inUse, RoleInUse: roleInUse,
	}}
}

func find(t *testing.T, r *Report, name string) Suggestion {
	t.Helper()
	for _, s := range r.Suggestions {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("no suggestion for %s in %+v", name, r.Suggestions)
	return Suggestion{}
}

func TestSuggest(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   Input
		// want maps a setting to its suggested value and basis.
		want     map[string][2]string
		warnings []string
	}{
		{
			name: "small container, nothing given",
			in:   Input{Host: Host{NumCPU: 16, CPUQuota: 0.5, MemoryLimit: 256 << 20}, MaxConns: 10, Server: server(100, 5, 2, -1, true)},
			want: map[string][2]string{
				"database.max_conns": {"10", "assumed"},
				"GOMAXPROCS":         {"1", "detected"},
				"GOGC":               {"400", "detected"},
				"GOMEMLIMIT":         {"192MiB", "detected"},
				"jit":                {"off", "detected"},
			},
		},
		{
			name: "no limits, throughput on a large database",
			in:   Input{Goal: Throughput, Host: Host{NumCPU: 64}, DBCPUs: 32, Replicas: 2, MaxConns: 10, Server: server(500, 30, 20, -1, false)},
			want: map[string][2]string{
				"database.max_conns": {"32", "given"},
				"GOMAXPROCS":         {"8", "detected"},
				"GOGC":               {"100", "detected"},
				"GOMEMLIMIT":         {"off", "detected"},
				"jit":                {"off", "detected"},
			},
		},
		{
			name:     "managed database with few connections",
			in:       Input{Goal: Throughput, Host: Host{NumCPU: 4}, DBCPUs: 8, Replicas: 3, MaxConns: 10, Server: server(25, 6, 3, -1, false)},
			want:     map[string][2]string{"database.max_conns": {"4", "detected"}},
			warnings: []string{"database.max_conns 10 over 3 instances is 30 connections, above the 16"},
		},
		{
			name:     "many replicas, role limit",
			in:       Input{Host: Host{NumCPU: 2}, DBCPUs: 16, Replicas: 10, MaxConns: 5, Server: server(1000, 10, 10, 12, false)},
			want:     map[string][2]string{"database.max_conns": {"1", "detected"}},
			warnings: []string{"room for only 1 connection per instance (the login role's connection limit of 12)", "above the 12"},
		},
		{
			name: "database not read",
			in:   Input{Goal: Small, Host: Host{NumCPU: 16, MemoryLimit: 1 << 30, GOGC: "300"}},
			want: map[string][2]string{
				"database.max_conns": {"16", "assumed"},
				"GOMAXPROCS":         {"2", "detected"},
				"GOGC":               {"100", "detected"},
				"GOMEMLIMIT":         {"819MiB", "detected"},
			},
		},
		{
			name:     "CPUs not given, database too small for the pool",
			in:       Input{Host: Host{NumCPU: 4}, MaxConns: 10, Server: server(15, 2, 1, -1, false)},
			want:     map[string][2]string{"database.max_conns": {"4", "detected"}},
			warnings: []string{"database.max_conns 10 over 1 instance is 10 connections, above the 8"},
		},
		{
			name:     "GOGC raised without a memory limit",
			in:       Input{Host: Host{NumCPU: 4, GOGC: "400"}},
			want:     map[string][2]string{"GOGC": {"400", "detected"}},
			warnings: []string{"GOGC=400 without GOMEMLIMIT"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Suggest(tc.in)
			for name, want := range tc.want {
				s := find(t, r, name)
				if s.Suggested != want[0] || string(s.Basis) != want[1] {
					t.Errorf("%s = %s [%s], want %s [%s]: %s", name, s.Suggested, s.Basis, want[0], want[1], s.Reason)
				}
			}
			if tc.in.Server == nil {
				for _, s := range r.Suggestions {
					if s.Name == "jit" {
						t.Error("jit suggested without the database")
					}
				}
			}
			if len(r.Warnings) != len(tc.warnings) {
				t.Fatalf("warnings = %q, want %d", r.Warnings, len(tc.warnings))
			}
			for i, w := range tc.warnings {
				if !strings.Contains(r.Warnings[i], w) {
					t.Errorf("warning %q, want it to contain %q", r.Warnings[i], w)
				}
			}
		})
	}
}

func TestReportOrderAndText(t *testing.T) {
	r := Suggest(Input{Goal: Latency, Host: Host{NumCPU: 4, CPUQuota: 2, MemoryLimit: 512 << 20}, DBCPUs: 8, MaxConns: 10, Server: server(100, 4, 2, -1, true)})
	r.Add(Suggestion{Name: "transactions.parallel_fields", Kind: Config, Current: "1", Suggested: "3", Basis: Given, Reason: "More fields at once."})
	r.Add(Suggestion{Name: "incremental.max_responses", Kind: Config, Current: "5", Suggested: "4", Basis: Given})
	r.Replace(Suggestion{Name: "incremental.max_responses", Kind: Config, Current: "5", Suggested: "5", Basis: Given})
	r.Sections = append(r.Sections, Section{Title: "Measured", Lines: []string{"a table"}})
	var names []string
	for _, s := range r.Suggestions {
		names = append(names, s.Name)
	}
	if got := strings.Join(names, " "); got != "database.max_conns transactions.parallel_fields incremental.max_responses GOMAXPROCS GOGC GOMEMLIMIT jit" {
		t.Errorf("order = %s", got)
	}
	var b bytes.Buffer
	if err := r.WriteText(&b, "pdbq"); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{
		"Goal: latency.",
		"process        4 CPUs, CPU quota 2, memory limit 512MiB",
		"database CPUs  8\n",
		"instances      1 (assumed: pass --replicas",
		"database.max_conns            10 -> 12  [given]",
		"incremental.max_responses     keep 5  [given]",
		"GOGC                          keep 400 (set by serve)  [detected]",
		"Config file\n  database:\n    max_conns: 12\n  transactions:\n    parallel_fields: 3\n",
		"Database URL: add to the query string of database.url\n  jit=off\n",
		"\nMeasured\n  a table\n\nSuggestions\n",
		"pdbq_db_pool_empty_acquire_wait_seconds_total",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("text lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Environment\n") {
		t.Errorf("environment section without changes:\n%s", out)
	}
	b.Reset()
	if err := r.WriteJSON(&b); err != nil {
		t.Fatal(err)
	}
	var back struct {
		Goal        string
		DBCPUs      int    `json:"db_cpus"`
		Basis       string `json:"replicas_basis"`
		Suggestions []Suggestion
	}
	if err := json.Unmarshal(b.Bytes(), &back); err != nil {
		t.Fatal(err)
	}
	if back.Goal != "latency" || back.DBCPUs != 8 || back.Basis != "assumed" || len(back.Suggestions) != 7 || back.Suggestions[0].Suggested != "12" {
		t.Errorf("JSON = %s", b.String())
	}
}

func TestParseGoal(t *testing.T) {
	if g, err := ParseGoal(""); g != Balanced || err != nil {
		t.Errorf(`ParseGoal("") = %q, %v`, g, err)
	}
	if g, err := ParseGoal("small"); g != Small || err != nil {
		t.Errorf(`ParseGoal("small") = %q, %v`, g, err)
	}
	if _, err := ParseGoal("fast"); err == nil || !strings.Contains(err.Error(), "balanced, throughput, latency, small") {
		t.Errorf(`ParseGoal("fast") = %v`, err)
	}
}

func TestQuotaProcs(t *testing.T) {
	for _, tc := range []struct {
		quota float64
		cpus  int
		want  int
	}{{0.5, 8, 1}, {1, 8, 1}, {1.5, 8, 2}, {2.5, 8, 3}, {16, 8, 8}} {
		if got := quotaProcs(tc.quota, tc.cpus); got != tc.want {
			t.Errorf("quotaProcs(%v, %d) = %d, want %d", tc.quota, tc.cpus, got, tc.want)
		}
	}
}

func TestWriteTextNamespace(t *testing.T) {
	for _, tc := range []struct {
		report, arg, want string
	}{
		{"pdbq", "", "pdbq_db_pool_empty_acquire_wait_seconds_total"},
		{"pdbq", "pdbr", "pdbr_db_pool_empty_acquire_wait_seconds_total"},
		{"", "", "Check under real traffic: db_pool_empty_acquire_wait_seconds_total"},
	} {
		r := Suggest(Input{Host: Host{NumCPU: 2}, MetricsNamespace: tc.report})
		var b bytes.Buffer
		if err := r.WriteText(&b, tc.arg); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(b.String(), tc.want) {
			t.Errorf("report %q, argument %q: want %q in\n%s", tc.report, tc.arg, tc.want, b.String())
		}
	}
	r := Suggest(Input{MetricsNamespace: "pdbr"})
	var b bytes.Buffer
	if err := r.WriteJSON(&b); err != nil || !strings.Contains(b.String(), `"metrics_namespace": "pdbr"`) {
		t.Errorf("JSON (%v): %s", err, b.String())
	}
}
