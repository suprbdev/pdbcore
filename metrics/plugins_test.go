package metrics

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

func TestRegisterPlugins(t *testing.T) {
	m := mustNew(t, Options{Namespace: "pdbx", ConstLabels: prometheus.Labels{"contract": "public"}})
	observe, err := m.RegisterPlugins()
	if err != nil {
		t.Fatal(err)
	}
	observe("guard", "request", "rejected", 30*time.Microsecond)
	observe("guard", "request", "ok", 3*time.Microsecond)
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	for _, want := range []string{
		`pdbx_plugin_calls_total{contract="public",hook="request",plugin="guard",result="rejected"} 1`,
		`pdbx_plugin_call_duration_seconds_bucket{contract="public",hook="request",plugin="guard",le="5e-06"} 1`,
		`pdbx_plugin_call_duration_seconds_count{contract="public",hook="request",plugin="guard"} 2`,
	} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("metrics lack %s", want)
		}
	}
	if _, err := m.RegisterPlugins(); err == nil {
		t.Error("registered twice")
	}
	if observe, err := (*Metrics)(nil).RegisterPlugins(); observe != nil || err != nil {
		t.Errorf("on a nil Metrics: %v", err)
	}
}
