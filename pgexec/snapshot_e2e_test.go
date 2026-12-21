package pgexec_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/suprbdev/pdbcore/pgexec"
)

// TestSnapshot: transactions given another one's snapshot read what it
// reads, under their own identity, and leave a held connection clean.
func TestSnapshot(t *testing.T) {
	ctx := context.Background()
	for _, mode := range execModes {
		t.Run(mode, func(t *testing.T) {
			exporter, pool := onePool(t, mode), onePool(t, mode)
			if _, err := pool.Exec(ctx, `DROP TABLE IF EXISTS snapshot_probe`); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `CREATE TABLE snapshot_probe AS SELECT 1 AS n`); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _, _ = pool.Exec(ctx, `DROP TABLE IF EXISTS snapshot_probe`) })
			if _, err := pool.Exec(ctx, `GRANT SELECT ON snapshot_probe TO anonymous`); err != nil {
				t.Fatal(err)
			}
			id := pgexec.Identity{Role: "anonymous"}
			opts := pgexec.TxOptions{Isolation: pgx.RepeatableRead, RLS: true}
			err := pgexec.RunTx(ctx, exporter, opts, id, func(q pgexec.Querier) error {
				imported := opts
				if err := q.QueryRow(ctx, `SELECT pg_export_snapshot()`).Scan(&imported.Snapshot); err != nil {
					return err
				}
				if _, err := pool.Exec(ctx, `UPDATE snapshot_probe SET n = 2`); err != nil {
					return err
				}
				const probe = `SELECT current_user::text, n FROM snapshot_probe`
				var who string
				var n int
				check := func(name string, opts pgexec.TxOptions, want int) {
					t.Helper()
					pc, err := pool.Acquire(ctx)
					if err != nil {
						t.Fatal(err)
					}
					defer pc.Release()
					for range 2 {
						if err := pgexec.QueryConn(ctx, pc.Conn(), opts, id, pgexec.Stmt{SQL: probe, Scan: func(row pgx.Row) error {
							return row.Scan(&who, &n)
						}}); err != nil {
							t.Fatal(err)
						}
						if who != "anonymous" || n != want {
							t.Errorf("%s: read %d as %s, want %d", name, n, who, want)
						}
					}
				}
				check("QueryConn with the snapshot", imported, 1)
				check("QueryConn without it", opts, 2)
				if err := pgexec.RunTx(ctx, pool, imported, id, func(q pgexec.Querier) error {
					return q.QueryRow(ctx, probe).Scan(&who, &n)
				}); err != nil {
					return err
				}
				if who != "anonymous" || n != 1 {
					t.Errorf("RunTx: read %d as %s", n, who)
				}
				unknown := opts
				unknown.Snapshot = "0000FFFF-0000FFFF-1"
				if err := pgexec.QueryTx(ctx, pool, unknown, id, pgexec.Stmt{SQL: probe}); err == nil {
					t.Error("an unknown snapshot was accepted")
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			assertClean(t, pool)
		})
	}
}
