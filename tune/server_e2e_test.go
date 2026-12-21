package tune_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/suprbdev/pdbcore/pgexec"
	"github.com/suprbdev/pdbcore/tune"
)

func TestDetectServer(t *testing.T) {
	url := os.Getenv("PDBCORE_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("PDBCORE_TEST_DATABASE_URL not set; run `make test-e2e`")
	}
	ctx := context.Background()
	pool, err := pgexec.Connect(ctx, pgexec.PoolConfig{URL: withParam(url, "jit=off"), MaxConns: 1, ConnectTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	s, err := tune.DetectServer(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	if s.Version == "" || s.SharedBuffers == "" || s.WorkMem == "" || s.Limits.MaxConnections == 0 || s.JIT {
		t.Errorf("server = %+v, want version, settings, limits and jit off from the URL", s)
	}
}

func withParam(url, param string) string {
	if strings.Contains(url, "?") {
		return url + "&" + param
	}
	return url + "?" + param
}
