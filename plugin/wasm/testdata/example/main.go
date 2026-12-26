// Command example is a module with both hooks: it prefixes resource names,
// turns field names to camel case, and refuses mutations of callers without a
// claim.
package main

import (
	"strings"

	"github.com/suprbdev/pdbcore/inflect"
	"github.com/suprbdev/pdbcore/plugin/wasm/guest"
)

var prefix, claim string

func init() {
	guest.Register(guest.Plugin{
		Start: func(s guest.Settings) error {
			prefix, claim = s.String("prefix"), s.String("claim")
			return nil
		},
		Inflect: func(kind inflect.Kind, in inflect.Input, name string) string {
			if kind == "resource_path" {
				return prefix + name
			}
			return inflect.LowerCamel(strings.TrimPrefix(name, in.Table+"_"))
		},
		BeforeRequest: func(q guest.Request) guest.Decision {
			if q.Type == "mutation" && q.Claims[claim] != "true" {
				return guest.Decision{Reject: true, Reason: "missing_claim", Message: "editors only"}
			}
			return guest.Decision{Settings: map[string]string{"app.tenant": q.Claims["tenant"]}}
		},
	})
}

func main() {}
