package pgexec

import (
	"context"
	"fmt"
)

// ConnectionLimits are the connection limits of a PostgreSQL server as the
// connection's login role sees them.
type ConnectionLimits struct {
	// MaxConnections is the server's max_connections.
	MaxConnections int `json:"max_connections"`
	// Reserved are the connections kept for superusers and for roles with
	// pg_use_reserved_connections (superuser_reserved_connections plus,
	// from PostgreSQL 16, reserved_connections).
	Reserved int `json:"reserved"`
	// RoleLimit is the login role's CONNECTION LIMIT, -1 for none.
	RoleLimit int `json:"role_limit"`
	// InUse counts the client connections open on the server, this one
	// included.
	InUse int `json:"in_use"`
	// RoleInUse counts the client connections of the login role, this one
	// included.
	RoleInUse int `json:"role_in_use"`
}

const connectionLimitsSQL = `SELECT current_setting('max_connections')::int,
	current_setting('superuser_reserved_connections')::int + coalesce(current_setting('reserved_connections', true)::int, 0),
	coalesce((SELECT rolconnlimit FROM pg_catalog.pg_roles WHERE rolname = session_user), -1),
	(SELECT count(*) FROM pg_catalog.pg_stat_activity WHERE backend_type = 'client backend'),
	(SELECT count(*) FROM pg_catalog.pg_stat_activity WHERE backend_type = 'client backend' AND usename = session_user)`

// ReadConnectionLimits reads the connection limits of the server q is
// connected to. It needs no privilege beyond the right to connect.
func ReadConnectionLimits(ctx context.Context, q Querier) (ConnectionLimits, error) {
	var l ConnectionLimits
	err := q.QueryRow(ctx, connectionLimitsSQL).Scan(&l.MaxConnections, &l.Reserved, &l.RoleLimit, &l.InUse, &l.RoleInUse)
	return l, err
}

// Usable returns the most connections the login role can open at once on an
// otherwise idle server: max_connections less the reserved ones, and no more
// than the role's own limit. Superusers can use the reserved connections too;
// they are not counted.
func (l ConnectionLimits) Usable() int {
	n := max(l.MaxConnections-l.Reserved, 0)
	if l.RoleLimit >= 0 {
		n = min(n, l.RoleLimit)
	}
	return n
}

// PoolWarnings returns the problems of a pool of maxConns connections on a
// server with limits l, each as a sentence for a log line.
func PoolWarnings(maxConns int, l ConnectionLimits) []string {
	var out []string
	if usable := l.MaxConnections - l.Reserved; maxConns > usable {
		out = append(out, fmt.Sprintf("database.max_conns (%d) is above the %d connections the server accepts besides its reserved ones (max_connections %d, %d reserved)", maxConns, usable, l.MaxConnections, l.Reserved))
	}
	if l.RoleLimit >= 0 && maxConns > l.RoleLimit {
		out = append(out, fmt.Sprintf("database.max_conns (%d) is above the connection limit of the login role (%d)", maxConns, l.RoleLimit))
	}
	return out
}
