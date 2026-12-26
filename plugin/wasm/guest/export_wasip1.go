package guest

import (
	"unsafe"

	"github.com/suprbdev/pdbcore/plugin/wasm/internal/wire"
)

var input, output []byte

//go:wasmexport pdb_api
func exportAPI() uint32 { return wire.Version }

//go:wasmexport pdb_alloc
func exportAlloc(n uint32) uint32 {
	input = make([]byte, n)
	return uint32(uintptr(unsafe.Pointer(unsafe.SliceData(input))))
}

//go:wasmexport pdb_start
func exportStart(n uint32) uint64 { return answer(start, n) }

//go:wasmexport pdb_inflect
func exportInflect(n uint32) uint64 { return answer(inflectName, n) }

//go:wasmexport pdb_before_request
func exportBeforeRequest(n uint32) uint64 { return answer(beforeRequest, n) }

func answer(f func(out, in []byte) []byte, n uint32) uint64 {
	output = f(output[:0], input[:n])
	p := uint32(uintptr(unsafe.Pointer(unsafe.SliceData(output))))
	return uint64(p)<<32 | uint64(len(output))
}
