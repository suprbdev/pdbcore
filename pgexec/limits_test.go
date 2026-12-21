package pgexec

import (
	"strings"
	"testing"
)

func TestConnectionLimits(t *testing.T) {
	for _, tc := range []struct {
		name     string
		l        ConnectionLimits
		maxConns int
		usable   int
		warnings []string
	}{
		{"room", ConnectionLimits{MaxConnections: 100, Reserved: 3, RoleLimit: -1}, 10, 97, nil},
		{"exactly", ConnectionLimits{MaxConnections: 100, Reserved: 3, RoleLimit: -1}, 97, 97, nil},
		{"over the server", ConnectionLimits{MaxConnections: 25, Reserved: 3, RoleLimit: -1}, 32, 22, []string{"above the 22 connections"}},
		{"over the role", ConnectionLimits{MaxConnections: 100, Reserved: 3, RoleLimit: 5}, 10, 5, []string{"connection limit of the login role (5)"}},
		{"over both", ConnectionLimits{MaxConnections: 20, Reserved: 3, RoleLimit: 5}, 30, 5, []string{"above the 17", "login role (5)"}},
		{"role limit 0", ConnectionLimits{MaxConnections: 100, Reserved: 3, RoleLimit: 0}, 1, 0, []string{"login role (0)"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.l.Usable(); got != tc.usable {
				t.Errorf("Usable = %d, want %d", got, tc.usable)
			}
			got := PoolWarnings(tc.maxConns, tc.l)
			if len(got) != len(tc.warnings) {
				t.Fatalf("warnings = %q, want %d", got, len(tc.warnings))
			}
			for i, w := range tc.warnings {
				if !strings.Contains(got[i], w) {
					t.Errorf("warning %q, want it to contain %q", got[i], w)
				}
			}
		})
	}
}
