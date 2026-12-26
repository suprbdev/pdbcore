// Package guest is the Go SDK for the module of a plugin. The module is a
// main package that calls [Register] from an init function:
//
//	func init() {
//		guest.Register(guest.Plugin{
//			Inflect: func(_ inflect.Kind, _ inflect.Input, name string) string {
//				return "v1_" + name
//			},
//		})
//	}
//
//	func main() {}
//
// It is built with the standard toolchain:
//
//	GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -o plugin.wasm .
//
// The host runs several instances of a module and may replace one at any
// time, so package variables are not shared between calls. A module has no
// access to files, the network or the environment.
package guest

import (
	"github.com/suprbdev/pdbcore/inflect"
	"github.com/suprbdev/pdbcore/plugin/wasm/internal/wire"
)

// Settings are the values of the settings plugin.yaml declares.
type Settings = wire.Settings

// Request is what a BeforeRequest hook sees of an operation.
type Request = wire.Request

// Decision is the answer of a BeforeRequest hook. The zero value lets the
// operation run unchanged.
type Decision = wire.Decision

// Plugin holds the hooks of a module. Those plugin.yaml asks for must be set.
type Plugin struct {
	// Start, if set, receives the settings before any other call. The
	// server does not start with settings it returns an error for.
	Start func(s Settings) error
	// Inflect returns the name to use instead of name, which is what the
	// plugins after this one and the default naming chose. It runs for the
	// kinds plugin.yaml lists, and must return the same name for the same
	// arguments.
	Inflect func(kind inflect.Kind, in inflect.Input, name string) string
	// BeforeRequest runs before every operation.
	BeforeRequest func(q Request) Decision
}

var registered Plugin

// Register sets the hooks of this module.
func Register(p Plugin) { registered = p }

func start(out, in []byte) []byte {
	var s Settings
	if err := s.Decode(in); err != nil {
		panic(err)
	}
	if registered.Start == nil {
		return out
	}
	if err := registered.Start(s); err != nil {
		return append(out, err.Error()...)
	}
	return out
}

func inflectName(out, in []byte) []byte {
	if registered.Inflect == nil {
		panic("plugin.yaml lists names, but the module registered no Inflect")
	}
	var n wire.Name
	if err := n.Decode(in); err != nil {
		panic(err)
	}
	return append(out, registered.Inflect(n.Kind, n.In, n.Name)...)
}

func beforeRequest(out, in []byte) []byte {
	if registered.BeforeRequest == nil {
		panic("plugin.yaml has a request section, but the module registered no BeforeRequest")
	}
	var q Request
	if err := q.Decode(in); err != nil {
		panic(err)
	}
	d := registered.BeforeRequest(q)
	return d.Append(out)
}
