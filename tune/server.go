package tune

import (
	"context"

	"github.com/suprbdev/pdbcore/pgexec"
)

// Server is what a connection sees of the PostgreSQL server: its version,
// connection limits and the settings that bear on the suggestions. The
// settings are those of the connection, so runtime parameters in
// database.url count.
type Server struct {
	Version                     string                  `json:"version"`
	Limits                      pgexec.ConnectionLimits `json:"limits"`
	SharedBuffers               string                  `json:"shared_buffers"`
	WorkMem                     string                  `json:"work_mem"`
	MaxParallelWorkersPerGather int                     `json:"max_parallel_workers_per_gather"`
	JIT                         bool                    `json:"jit"`
}

// DetectServer reads the server q is connected to. It needs no privilege
// beyond the right to connect.
func DetectServer(ctx context.Context, q pgexec.Querier) (Server, error) {
	var s Server
	var err error
	if s.Limits, err = pgexec.ReadConnectionLimits(ctx, q); err != nil {
		return s, err
	}
	err = q.QueryRow(ctx, `SELECT current_setting('server_version'), current_setting('shared_buffers'),
		current_setting('work_mem'), current_setting('max_parallel_workers_per_gather')::int,
		current_setting('jit')::bool`).Scan(&s.Version, &s.SharedBuffers, &s.WorkMem, &s.MaxParallelWorkersPerGather, &s.JIT)
	return s, err
}
