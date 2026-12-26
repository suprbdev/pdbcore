// Package wasmtest builds the WebAssembly modules that tests load.
package wasmtest

import (
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
)

var (
	mu    sync.Mutex
	built = map[string][]byte{}
)

// Go compiles the module plugin/wasm/testdata/<name>, once per test binary.
func Go(tb testing.TB, name string) []byte {
	tb.Helper()
	mu.Lock()
	defer mu.Unlock()
	if b := built[name]; b != nil {
		return b
	}
	out := filepath.Join(tb.TempDir(), name+".wasm")
	cmd := exec.Command("go", "build", "-buildmode=c-shared", "-o", out, "github.com/suprbdev/pdbcore/plugin/wasm/testdata/"+name)
	cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm")
	if msg, err := cmd.CombinedOutput(); err != nil {
		tb.Fatalf("build %s: %v\n%s", name, err, msg)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		tb.Fatal(err)
	}
	built[name] = b
	return b
}

// The value types of a [Func].
const (
	I32 = 0x7f
	I64 = 0x7e
)

// Func is an exported function of a [Module].
type Func struct {
	Name            string
	Params, Results []byte
	// Body is the code, without the final end instruction.
	Body []byte
}

// Loop is a body that never returns.
var Loop = []byte{0x03, 0x40, 0x0c, 0x00, 0x0b, 0x00}

// Const32 is a body returning v.
func Const32(v int32) []byte { return sleb([]byte{0x41}, int64(v)) }

// Const64 is a body returning v.
func Const64(v int64) []byte { return sleb([]byte{0x42}, v) }

// Module assembles a module of one memory page, exported unless noMemory is
// set, and funcs.
func Module(noMemory bool, funcs ...Func) []byte {
	var types, decls, exports, codes [][]byte
	if !noMemory {
		exports = append(exports, append(bytes("memory"), 0x02, 0x00))
	}
	for i, f := range funcs {
		types = append(types, append(append([]byte{0x60}, vec(split(f.Params))...), vec(split(f.Results))...))
		decls = append(decls, []byte{byte(i)})
		exports = append(exports, append(bytes(f.Name), 0x00, byte(i)))
		codes = append(codes, sized(append(append([]byte{0x00}, f.Body...), 0x0b)))
	}
	m := []byte("\x00asm\x01\x00\x00\x00")
	section := func(id byte, content []byte) { m = append(append(m, id), sized(content)...) }
	section(1, vec(types))
	section(3, vec(decls))
	section(5, []byte{0x01, 0x00, 0x01})
	section(7, vec(exports))
	section(10, vec(codes))
	return m
}

func bytes(s string) []byte { return sized([]byte(s)) }

func sized(b []byte) []byte { return append(binary.AppendUvarint(nil, uint64(len(b))), b...) }

func vec(items [][]byte) []byte {
	out := binary.AppendUvarint(nil, uint64(len(items)))
	for _, it := range items {
		out = append(out, it...)
	}
	return out
}

func split(b []byte) [][]byte {
	out := make([][]byte, len(b))
	for i := range b {
		out[i] = b[i : i+1]
	}
	return out
}

func sleb(b []byte, v int64) []byte {
	for {
		c := byte(v & 0x7f)
		v >>= 7
		if (v == 0 && c&0x40 == 0) || (v == -1 && c&0x40 != 0) {
			return append(b, c)
		}
		b = append(b, c|0x80)
	}
}
