package wasm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/suprbdev/pdbcore/inflect"
	"github.com/suprbdev/pdbcore/plugin/internal/wasmtest"
)

var cacheDir string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "pdbcore-wasm")
	if err != nil {
		panic(err)
	}
	cacheDir = dir
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func options() Options {
	return Options{
		Name: "test", Inflect: true, Request: true,
		Settings:  Settings{"prefix": {"v1_"}, "claim": {"editor"}},
		MaxMemory: 64 << 20, CallTimeout: 10 * time.Second, StartTimeout: 10 * time.Second,
		CacheDir: cacheDir, Log: slog.New(slog.DiscardHandler),
	}
}

func load(tb testing.TB, name string, opts Options) *Module {
	tb.Helper()
	m, err := Load(context.Background(), wasmtest.Go(tb, name), opts)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		if err := m.Close(context.Background()); err != nil {
			tb.Error(err)
		}
	})
	return m
}

func TestInflect(t *testing.T) {
	t.Parallel()
	m := load(t, "example", options())
	for _, tc := range []struct {
		kind       inflect.Kind
		name, want string
	}{{"resource_path", "users", "v1_users"}, {"field_name", "users_full_name", "fullName"}} {
		got, err := m.Inflect(context.Background(), time.Minute, tc.kind, inflect.Input{Table: "users"}, tc.name)
		if err != nil || got != tc.want {
			t.Errorf("%s: got %q, %v, want %q", tc.kind, got, err, tc.want)
		}
	}
}

func TestBeforeRequest(t *testing.T) {
	t.Parallel()
	m := load(t, "example", options())
	ctx := context.Background()
	d, err := m.BeforeRequest(ctx, &Request{Type: "mutation"})
	if err != nil || !d.Reject || d.Reason != "missing_claim" || d.Message != "editors only" {
		t.Errorf("without the claim: %+v, %v", d, err)
	}
	d, err = m.BeforeRequest(ctx, &Request{Type: "mutation", Claims: map[string]string{"editor": "true", "tenant": "42"}})
	if err != nil || d.Reject || d.Settings["app.tenant"] != "42" {
		t.Errorf("with the claim: %+v, %v", d, err)
	}
	d, err = m.BeforeRequest(ctx, &Request{Role: strings.Repeat("x", 60<<10), Claims: map[string]string{"tenant": "42"}})
	if err != nil || d.Settings["app.tenant"] != "42" {
		t.Errorf("request larger than the first buffer: %v", err)
	}
	if _, err = m.BeforeRequest(ctx, &Request{Role: strings.Repeat("x", maxRequest)}); !errors.Is(err, ErrRequestTooLarge) {
		t.Errorf("request over the limit: %v", err)
	}
}

// TestFailedCalls: a call that fails is an error for its caller alone.
func TestFailedCalls(t *testing.T) {
	t.Parallel()
	opts := options()
	opts.MaxInstances = 1
	m := load(t, "hostile", opts)
	ctx := context.Background()
	for _, tc := range []struct{ op, want string }{
		{"panic", "unreachable"},
		{"memory", "unreachable"},
		{"huge", "more than 65536"},
	} {
		if _, err := m.BeforeRequest(ctx, &Request{Operation: tc.op}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.op, err, tc.want)
		}
		if _, err := m.BeforeRequest(ctx, &Request{}); err != nil {
			t.Errorf("after %s: %v", tc.op, err)
		}
	}
	for _, tc := range []struct{ table, want string }{{"empty", "empty name"}, {"control", "invalid name"}, {"panic", "unreachable"}} {
		if _, err := m.Inflect(ctx, time.Minute, "k", inflect.Input{Table: tc.table}, "n"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("name %s: %v, want %q", tc.table, err, tc.want)
		}
	}
}

// TestFailureReplacesInstance: what an instance kept in memory is gone after
// a failed call.
func TestFailureReplacesInstance(t *testing.T) {
	t.Parallel()
	opts := options()
	opts.MaxInstances = 1
	m := load(t, "hostile", opts)
	count := func() string {
		got, err := m.Inflect(context.Background(), time.Minute, "k", inflect.Input{Table: "count"}, "n")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if a, b := count(), count(); a != "call1" || b != "call2" {
		t.Fatalf("got %s, %s: calls do not share the instance", a, b)
	}
	if _, err := m.BeforeRequest(context.Background(), &Request{Operation: "panic"}); err == nil {
		t.Fatal("no error")
	}
	if got := count(); got != "call1" {
		t.Errorf("after a failure: %s", got)
	}
}

func TestTimeouts(t *testing.T) {
	t.Parallel()
	opts := options()
	opts.MaxInstances = 1
	opts.CallTimeout = 500 * time.Millisecond
	m := load(t, "hostile", opts)
	ctx := context.Background()
	start := time.Now()
	if _, err := m.BeforeRequest(ctx, &Request{Operation: "loop"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("runaway call: %v", err)
	}
	if _, err := m.Inflect(ctx, time.Millisecond, "k", inflect.Input{Table: "loop"}, "n"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("runaway call with a lower limit: %v", err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("stopped after %v", took)
	}
	if _, err := m.BeforeRequest(ctx, &Request{}); err != nil {
		t.Errorf("after runaway calls: %v", err)
	}
}

// TestCancel: a caller that goes away stops its call, and does not wait for
// a free instance.
func TestCancel(t *testing.T) {
	t.Parallel()
	opts := options()
	opts.MaxInstances = 1
	opts.CallTimeout = time.Minute
	m := load(t, "hostile", opts)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if _, err := m.BeforeRequest(ctx, &Request{Operation: "loop"}); !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("got %v", err)
			}
		})
	}
	wg.Wait()
	if _, err := m.BeforeRequest(context.Background(), &Request{}); err != nil {
		t.Errorf("after the callers left: %v", err)
	}
}

func TestSandbox(t *testing.T) {
	t.Setenv("PDBCORE_WASM_SECRET", "s3cret")
	probe := func() map[string]string {
		d, err := load(t, "hostile", options()).BeforeRequest(context.Background(), &Request{Operation: "probe"})
		if err != nil {
			t.Fatal(err)
		}
		return d.Settings
	}
	a, b := probe(), probe()
	if a["env"] != "0" || a["args"] != "0" || a["fs"] != "true" {
		t.Errorf("the module reaches outside the sandbox: %v", a)
	}
	if now, err := time.Parse(time.RFC3339, a["time"]); err != nil || time.Since(now).Abs() > time.Minute {
		t.Errorf("clock = %s", a["time"])
	}
	if a["random"] == b["random"] {
		t.Errorf("two instances drew the same random bytes %s", a["random"])
	}
}

func TestOutput(t *testing.T) {
	t.Parallel()
	var log bytes.Buffer
	opts := options()
	opts.Log = slog.New(slog.NewTextHandler(&log, nil))
	m := load(t, "hostile", opts)
	for _, op := range []string{"print", "flood", "panic"} {
		log.Reset()
		_, err := m.BeforeRequest(context.Background(), &Request{Operation: op})
		if (err != nil) != (op == "panic") {
			t.Fatal(op, err)
		}
		got := log.String()
		if strings.Count(got, "\n") != 1 || !strings.Contains(got, "plugin=test") {
			t.Errorf("%s: want one record naming the plugin, got %s", op, got)
		}
		switch op {
		case "print":
			if !strings.Contains(got, "hello from the plugin") || !strings.Contains(got, "truncated=false") {
				t.Errorf("log = %s", got)
			}
		case "flood":
			if !strings.Contains(got, "truncated=true") || strings.Count(got, "flood") > maxOutput/len("flood\n")+1 {
				t.Errorf("logged %d bytes", len(got))
			}
		case "panic":
			if !strings.Contains(got, "secret detail") {
				t.Errorf("log = %s", got)
			}
		}
	}
}

func TestStart(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ start, want string }{
		{"refuse", "refused its settings: no thanks"},
		{"loop", "deadline exceeded"},
		{"panic", "unreachable"},
	} {
		opts := options()
		opts.StartTimeout = time.Second
		opts.Settings = Settings{"start": {tc.start}}
		if _, err := Load(context.Background(), wasmtest.Go(t, "hostile"), opts); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.start, err, tc.want)
		}
	}
}

// rawModule is a well-behaved module that answers nothing, with the functions
// in replace instead of its own; one without a body is left out.
func rawModule(replace ...wasmtest.Func) []byte {
	i32, i64 := []byte{wasmtest.I32}, []byte{wasmtest.I64}
	funcs := []wasmtest.Func{
		{Name: "pdb_api", Results: i32, Body: wasmtest.Const32(Version)},
		{Name: "pdb_alloc", Params: i32, Results: i32, Body: wasmtest.Const32(1024)},
		{Name: "pdb_start", Params: i32, Results: i64, Body: wasmtest.Const64(0)},
		{Name: "pdb_inflect", Params: i32, Results: i64, Body: wasmtest.Const64(0)},
		{Name: "pdb_before_request", Params: i32, Results: i64, Body: wasmtest.Const64(0)},
	}
	for _, r := range replace {
		found := false
		for i := range funcs {
			if funcs[i].Name == r.Name {
				funcs[i], found = r, true
			}
		}
		if !found {
			funcs = append(funcs, r)
		}
	}
	var out []wasmtest.Func
	for _, f := range funcs {
		if f.Body != nil {
			out = append(out, f)
		}
	}
	return wasmtest.Module(false, out...)
}

func TestLoadErrors(t *testing.T) {
	t.Parallel()
	i32, i64 := []byte{wasmtest.I32}, []byte{wasmtest.I64}
	for _, tc := range []struct {
		name string
		code []byte
		want string
	}{
		{"not wasm", []byte("hello"), "compile"},
		{"no memory", wasmtest.Module(true), "does not export its memory"},
		{"no api", rawModule(wasmtest.Func{Name: "pdb_api"}), "does not export pdb_api"},
		{"no start", rawModule(wasmtest.Func{Name: "pdb_start"}), "does not export pdb_start"},
		{"no naming hook", rawModule(wasmtest.Func{Name: "pdb_inflect"}), "does not export pdb_inflect"},
		{"no request hook", rawModule(wasmtest.Func{Name: "pdb_before_request"}), "does not export pdb_before_request"},
		{"parameters", rawModule(wasmtest.Func{Name: "pdb_alloc", Results: i32, Body: wasmtest.Const32(0)}), "pdb_alloc with another signature"},
		{"results", rawModule(wasmtest.Func{Name: "pdb_inflect", Params: i32, Results: i32, Body: wasmtest.Const32(0)}), "pdb_inflect with another signature"},
		{"version", rawModule(wasmtest.Func{Name: "pdb_api", Results: i32, Body: wasmtest.Const32(2)}), "contract version 2, this server has 1"},
		{"loop before start", rawModule(wasmtest.Func{Name: "_initialize", Body: wasmtest.Loop}), "deadline exceeded"},
		{"buffer outside memory", rawModule(wasmtest.Func{Name: "pdb_alloc", Params: i32, Results: i32, Body: wasmtest.Const32(-8)}), "pdb_alloc returned an address outside"},
		{"buffer past the end", rawModule(wasmtest.Func{Name: "pdb_alloc", Params: i32, Results: i32, Body: wasmtest.Const32(65535)}), "pdb_alloc returned an address outside"},
		{"answer outside memory", rawModule(wasmtest.Func{Name: "pdb_start", Params: i32, Results: i64, Body: wasmtest.Const64(65535<<32 | 2)}), "pdb_start returned an address outside"},
		{"answer too long", rawModule(wasmtest.Func{Name: "pdb_start", Params: i32, Results: i64, Body: wasmtest.Const64(0xffffffff)}), "more than 65536"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			opts := options()
			opts.StartTimeout = time.Second
			if _, err := Load(context.Background(), tc.code, opts); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestMalformedAnswer(t *testing.T) {
	t.Parallel()
	m, err := Load(context.Background(), rawModule(), options())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close(context.Background())
	if d, err := m.BeforeRequest(context.Background(), &Request{}); err == nil {
		t.Errorf("an empty answer decoded to %+v", d)
	}
}

// TestUnusedHooks: a module needs only the functions its plugin asks for.
func TestUnusedHooks(t *testing.T) {
	t.Parallel()
	opts := options()
	opts.Inflect, opts.Request = false, true
	m, err := Load(context.Background(), rawModule(wasmtest.Func{Name: "pdb_inflect"}), opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Close(context.Background()); err != nil {
		t.Error(err)
	}
}

// TestConcurrent runs more callers than instances, each on a context that
// ends with its call.
func TestConcurrent(t *testing.T) {
	t.Parallel()
	opts := options()
	opts.MaxInstances = 4
	m := load(t, "example", opts)
	var wg sync.WaitGroup
	for g := range 16 {
		wg.Go(func() {
			for i := range 200 {
				ctx, cancel := context.WithCancel(context.Background())
				tenant := fmt.Sprintf("%d-%d", g, i)
				d, err := m.BeforeRequest(ctx, &Request{Type: "query", Claims: map[string]string{"tenant": tenant}})
				if err != nil || d.Settings["app.tenant"] != tenant {
					t.Errorf("%s: got %+v, %v", tenant, d, err)
				}
				got, err := m.Inflect(ctx, time.Minute, "resource_path", inflect.Input{}, tenant)
				if err != nil || got != "v1_"+tenant {
					t.Errorf("name %s: got %q, %v", tenant, got, err)
				}
				cancel()
			}
		})
	}
	wg.Wait()
}

func TestClosed(t *testing.T) {
	t.Parallel()
	m, err := Load(context.Background(), wasmtest.Go(t, "example"), options())
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := m.BeforeRequest(context.Background(), &Request{Type: "query"}); err == nil {
		t.Error("a closed module answered")
	}
}
