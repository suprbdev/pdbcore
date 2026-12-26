package wasm

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/suprbdev/pdbcore/inflect"
	"github.com/suprbdev/pdbcore/plugin/internal/wasmtest"
)

var benchRequest = Request{
	Operation: "CustomerOrders",
	Type:      "query",
	Targets:   []string{"allCustomers", "orderById"},
	Role:      "app_user",
	Claims: map[string]string{
		"sub": "5f0c1b1e-7d0c-4c52-9f0e-3f6f3a1d2b11", "tenant": "42", "editor": "true",
		"iss": "https://auth.example.com/", "aud": "pdbq", "exp": "1798243200",
		"app_metadata": `{"roles":["editor","billing"],"plan":"team"}`,
	},
}

func BenchmarkLoad(b *testing.B) {
	code := wasmtest.Go(b, "example")
	for _, tc := range []struct{ name, cache string }{{"cold", ""}, {"cached", b.TempDir()}} {
		b.Run(tc.name, func(b *testing.B) {
			opts := options()
			opts.CacheDir = tc.cache
			for b.Loop() {
				m, err := Load(context.Background(), code, opts)
				if err != nil {
					b.Fatal(err)
				}
				_ = m.Close(context.Background())
			}
		})
	}
}

func BenchmarkStart(b *testing.B) {
	m := load(b, "example", options())
	var size uint32
	for b.Loop() {
		in, err := m.start(context.Background())
		if err != nil {
			b.Fatal(err)
		}
		size = in.mod.Memory().Size()
		_ = in.mod.Close(context.Background())
	}
	b.ReportMetric(float64(size)/(1<<20), "MiB/instance")
}

func BenchmarkInflect(b *testing.B) {
	m := load(b, "example", options())
	in := inflect.Input{Schema: "public", Table: "customer_orders", Column: "shipping_address_id"}
	for _, kind := range []inflect.Kind{"resource_path", "field_name"} {
		b.Run(string(kind), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := m.Inflect(context.Background(), time.Minute, kind, in, in.Column); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkBeforeRequest(b *testing.B) {
	m := load(b, "example", options())
	b.Run("serial", func(b *testing.B) {
		b.ReportAllocs()
		var took []time.Duration
		for b.Loop() {
			took = append(took, timeRequest(b, m))
		}
		reportPercentiles(b, took)
	})
	b.Run("parallel", func(b *testing.B) {
		var mu sync.Mutex
		var all []time.Duration
		b.RunParallel(func(pb *testing.PB) {
			var took []time.Duration
			for pb.Next() {
				took = append(took, timeRequest(b, m))
			}
			mu.Lock()
			all = append(all, took...)
			mu.Unlock()
		})
		reportPercentiles(b, all)
	})
}

func timeRequest(b *testing.B, m *Module) time.Duration {
	start := time.Now()
	if d, err := m.BeforeRequest(context.Background(), &benchRequest); err != nil || d.Reject {
		b.Errorf("got %+v, %v", d, err)
	}
	return time.Since(start)
}

func reportPercentiles(b *testing.B, took []time.Duration) {
	slices.Sort(took)
	b.ReportMetric(float64(took[len(took)/2])/1e3, "p50-µs")
	b.ReportMetric(float64(took[len(took)*99/100])/1e3, "p99-µs")
}
