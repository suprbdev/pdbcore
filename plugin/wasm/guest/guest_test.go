package guest

import (
	"errors"
	"strings"
	"testing"

	"github.com/suprbdev/pdbcore/inflect"
	"github.com/suprbdev/pdbcore/plugin/wasm/internal/wire"
)

func TestHooks(t *testing.T) {
	defer Register(Plugin{})
	settings := Settings{"prefix": {"v1_"}}
	name := wire.Name{Kind: "field_name", In: inflect.Input{Table: "users"}, Name: "id"}
	request := Request{Type: "query", Claims: map[string]string{"tenant": "7"}}

	if out := start(nil, settings.Append(nil)); len(out) != 0 {
		t.Errorf("without a Start hook: %q", out)
	}
	var prefix string
	Register(Plugin{
		Start: func(s Settings) error {
			if prefix = s.String("prefix"); prefix == "" {
				return errors.New("no prefix")
			}
			return nil
		},
		Inflect: func(kind inflect.Kind, in inflect.Input, name string) string {
			return prefix + string(kind) + "." + in.Table + "." + name
		},
		BeforeRequest: func(q Request) Decision {
			return Decision{Settings: map[string]string{"app.tenant": q.Claims["tenant"]}}
		},
	})
	if out := start(nil, settings.Append(nil)); len(out) != 0 {
		t.Errorf("settings refused: %q", out)
	}
	if out := inflectName(nil, name.Append(nil)); string(out) != "v1_field_name.users.id" {
		t.Errorf("name = %q", out)
	}
	var d Decision
	if err := d.Decode(beforeRequest(nil, request.Append(nil))); err != nil || d.Settings["app.tenant"] != "7" {
		t.Errorf("decision = %+v, %v", d, err)
	}
	if out := start(make([]byte, 0, 4), new(Settings).Append(nil)); string(out) != "no prefix" {
		t.Errorf("refusal = %q", out)
	}
}

// TestPanics: a module that lacks a hook, or gets a message it cannot read,
// stops with a reason in the server's log.
func TestPanics(t *testing.T) {
	for _, tc := range []struct {
		name string
		call func()
		want string
	}{
		{"no naming hook", func() { inflectName(nil, nil) }, "registered no Inflect"},
		{"no request hook", func() { beforeRequest(nil, nil) }, "registered no BeforeRequest"},
		{"message", func() { start(nil, nil) }, "malformed message"},
	} {
		func() {
			defer func() {
				var got string
				switch r := recover().(type) {
				case error:
					got = r.Error()
				case string:
					got = r
				}
				if !strings.Contains(got, tc.want) {
					t.Errorf("%s: panic %q, want %q", tc.name, got, tc.want)
				}
			}()
			tc.call()
		}()
	}
}
