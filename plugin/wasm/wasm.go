// Package wasm runs the WebAssembly module of a plugin in a sandbox: the
// module has bounded memory and time per call, and no access to files, the
// network or the environment.
//
// Package loader reads plugins and decides what their modules are asked;
// package guest is the SDK modules are written with. The contract between
// them is described in docs/plugins-design.md.
//
// # Module interface
//
// A module is a WASI preview 1 reactor that exports its memory and
//
//	pdb_api() i32                    the contract version it was built for
//	pdb_alloc(size i32) i32          the address of an input buffer of size bytes
//	pdb_start(len i32) i64           takes the settings; returns an error text or nothing
//	pdb_inflect(len i32) i64         the name replacing the one in the input buffer
//	pdb_before_request(len i32) i64  the decision on the request in the input buffer
//
// The last two are needed only by plugins with that hook. An i64 result is
// the address of a message in the module's memory in the high 32 bits and its
// length in the low 32 bits; it stays valid until the next call. The messages
// are those of package internal/wire.
package wasm

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"

	"github.com/suprbdev/pdbcore/inflect"
	"github.com/suprbdev/pdbcore/plugin/wasm/internal/wire"
)

// Version is the contract version of this host.
const Version = wire.Version

const (
	pageSize = 64 << 10
	// maxRequest is the largest encoded [Request] sent to a module.
	maxRequest = 64 << 10
	// maxAnswer is the largest message accepted from a module.
	maxAnswer = 64 << 10
	// minInput is the smallest input buffer requested from a module.
	minInput = 4 << 10
	// maxOutput is how much of what a module prints during one call is
	// logged.
	maxOutput = 4 << 10
)

// ErrRequestTooLarge is returned by [Module.BeforeRequest] for a request that
// is not sent to the module because of its size.
var ErrRequestTooLarge = errors.New("the request is too large for the plugin")

// Settings are the values of a plugin's settings.
type Settings = wire.Settings

// Request is what a module sees of an operation.
type Request = wire.Request

// Decision is a module's answer to a [Request].
type Decision = wire.Decision

// Options configures [Load]. Every limit is required.
type Options struct {
	// Name is the plugin's name in the log.
	Name string
	// Inflect and Request say which hooks the module must have.
	Inflect, Request bool
	// Settings are passed to every instance when it starts.
	Settings Settings
	// MaxMemory bounds the memory of one instance, in bytes.
	MaxMemory int
	// CallTimeout bounds one hook call.
	CallTimeout time.Duration
	// StartTimeout bounds the start of one instance.
	StartTimeout time.Duration
	// MaxInstances bounds the calls running at the same time, each on an
	// instance of its own; further ones wait. 0 means GOMAXPROCS.
	MaxInstances int
	// CacheDir, when set, keeps compiled modules between processes. Whoever
	// can write to it can run code in this process.
	CacheDir string
	// Log receives what the module prints.
	Log *slog.Logger
}

// Module is a loaded module. It is safe for concurrent use.
type Module struct {
	opts     Options
	runtime  wazero.Runtime
	cache    wazero.CompilationCache
	compiled wazero.CompiledModule
	settings []byte

	// pool holds MaxInstances entries; a nil one is started on first use.
	pool chan *instance
}

// Load compiles the module code and starts one instance of it. The caller
// closes the module.
func Load(ctx context.Context, code []byte, opts Options) (_ *Module, err error) {
	if opts.MaxInstances == 0 {
		opts.MaxInstances = runtime.GOMAXPROCS(0)
	}
	m := &Module{opts: opts, settings: opts.Settings.Append(nil), pool: make(chan *instance, opts.MaxInstances)}
	cfg := wazero.NewRuntimeConfig().
		WithCloseOnContextDone(true).
		WithMemoryLimitPages(uint32(opts.MaxMemory / pageSize))
	if opts.CacheDir != "" {
		if m.cache, err = wazero.NewCompilationCacheWithDir(opts.CacheDir); err != nil {
			return nil, fmt.Errorf("compilation cache: %w", err)
		}
		cfg = cfg.WithCompilationCache(m.cache)
	}
	m.runtime = wazero.NewRuntimeWithConfig(ctx, cfg)
	defer func() {
		if err != nil {
			err = errors.Join(err, m.Close(ctx))
		}
	}()
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, m.runtime); err != nil {
		return nil, err
	}
	if m.compiled, err = m.runtime.CompileModule(ctx, code); err != nil {
		return nil, fmt.Errorf("compile: %w", err)
	}
	if err := m.checkExports(); err != nil {
		return nil, err
	}
	in, err := m.start(ctx)
	if err != nil {
		return nil, err
	}
	m.pool <- in
	for range opts.MaxInstances - 1 {
		m.pool <- nil
	}
	return m, nil
}

// Close stops every instance and releases the compiled module. Calls still
// running fail.
func (m *Module) Close(ctx context.Context) error {
	err := m.runtime.Close(ctx)
	if m.cache != nil {
		err = errors.Join(err, m.cache.Close(ctx))
	}
	return err
}

// Inflect asks the module for the name to use instead of name. The call takes
// at most limit, when that is less than Options.CallTimeout.
func (m *Module) Inflect(ctx context.Context, limit time.Duration, kind inflect.Kind, in inflect.Input, name string) (string, error) {
	msg := wire.Name{Kind: kind, In: in, Name: name}
	var got string
	err := m.call(ctx, limit, "pdb_inflect", msg.Append, func(answer []byte) error {
		got = string(answer)
		switch {
		case got == "":
			return errors.New("the plugin returned an empty name")
		case !utf8.ValidString(got) || strings.ContainsFunc(got, unicode.IsControl):
			return fmt.Errorf("the plugin returned the invalid name %q", got)
		}
		return nil
	})
	return got, err
}

// BeforeRequest asks the module about an operation.
func (m *Module) BeforeRequest(ctx context.Context, q *Request) (Decision, error) {
	var d Decision
	msg := q.Append(nil)
	if len(msg) > maxRequest {
		return d, ErrRequestTooLarge
	}
	err := m.call(ctx, m.opts.CallTimeout, "pdb_before_request", func(b []byte) []byte { return append(b, msg...) }, d.Decode)
	if err != nil {
		return Decision{}, err
	}
	return d, nil
}

// call runs fn on a free instance with the message encode appends, and
// passes its answer to decode, which must not keep it. An instance that
// failed is replaced.
func (m *Module) call(ctx context.Context, limit time.Duration, fn string, encode func([]byte) []byte, decode func([]byte) error) error {
	var in *instance
	select {
	case in = <-m.pool:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { m.pool <- in }()
	if in == nil {
		var err error
		if in, err = m.start(ctx); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, min(limit, m.opts.CallTimeout))
	defer cancel()
	in.buf = encode(in.buf[:0])
	answer, err := in.call(ctx, fn, in.buf)
	if err == nil {
		err = decode(answer)
	}
	in.printed.flush()
	// wazero may still close a module whose call returned just as ctx ended.
	if err != nil || ctx.Err() != nil {
		_ = in.mod.Close(context.WithoutCancel(ctx))
		in = nil
	}
	return err
}

// signatures are the parameters and results of the functions a module may
// export for the host.
var signatures = map[string][2][]api.ValueType{
	"pdb_api":            {{}, {api.ValueTypeI32}},
	"pdb_alloc":          {{api.ValueTypeI32}, {api.ValueTypeI32}},
	"pdb_start":          {{api.ValueTypeI32}, {api.ValueTypeI64}},
	"pdb_inflect":        {{api.ValueTypeI32}, {api.ValueTypeI64}},
	"pdb_before_request": {{api.ValueTypeI32}, {api.ValueTypeI64}},
}

// checkExports reports whether the module exports its memory and the
// functions its hooks need, with the right signatures.
func (m *Module) checkExports() error {
	if len(m.compiled.ExportedMemories()) == 0 {
		return errors.New("the module does not export its memory")
	}
	names := []string{"pdb_api", "pdb_alloc", "pdb_start"}
	if m.opts.Inflect {
		names = append(names, "pdb_inflect")
	}
	if m.opts.Request {
		names = append(names, "pdb_before_request")
	}
	for _, name := range names {
		f := m.compiled.ExportedFunctions()[name]
		if f == nil {
			return fmt.Errorf("the module does not export %s", name)
		}
		if sig := signatures[name]; !slices.Equal(f.ParamTypes(), sig[0]) || !slices.Equal(f.ResultTypes(), sig[1]) {
			return fmt.Errorf("the module exports %s with another signature", name)
		}
	}
	return nil
}

// instance is one running copy of the module, used by one call at a time.
type instance struct {
	mod     api.Module
	funcs   map[string]api.Function
	printed *output
	// addr and size locate the module's input buffer.
	addr, size uint32
	buf        []byte
	stack      [1]uint64
}

func (m *Module) start(ctx context.Context) (_ *instance, err error) {
	ctx, cancel := context.WithTimeout(ctx, m.opts.StartTimeout)
	defer cancel()
	printed := &output{log: m.opts.Log, plugin: m.opts.Name}
	defer printed.flush()
	mod, err := m.runtime.InstantiateModule(ctx, m.compiled, wazero.NewModuleConfig().
		WithName("").
		WithStartFunctions("_initialize").
		WithRandSource(rand.Reader).
		WithSysWalltime().
		WithSysNanotime().
		WithStdout(printed).
		WithStderr(printed))
	if err != nil {
		return nil, fmt.Errorf("start: %w", err)
	}
	defer func() {
		if err != nil {
			_ = mod.Close(context.WithoutCancel(ctx))
		}
	}()
	in := &instance{mod: mod, printed: printed, funcs: map[string]api.Function{}}
	for name := range signatures {
		in.funcs[name] = mod.ExportedFunction(name)
	}
	if err := in.funcs["pdb_api"].CallWithStack(ctx, in.stack[:]); err != nil {
		return nil, fmt.Errorf("start: %w", err)
	}
	if v := uint32(in.stack[0]); v != Version {
		return nil, fmt.Errorf("the module was built for contract version %d, this server has %d", v, Version)
	}
	refusal, err := in.call(ctx, "pdb_start", m.settings)
	if err != nil {
		return nil, fmt.Errorf("start: %w", err)
	}
	if len(refusal) > 0 {
		return nil, fmt.Errorf("the plugin refused its settings: %s", refusal)
	}
	return in, nil
}

// call runs fn with msg in the input buffer. The answer lies in the module's
// memory and is valid until the next call.
func (in *instance) call(ctx context.Context, fn string, msg []byte) ([]byte, error) {
	if err := in.write(ctx, msg); err != nil {
		return nil, err
	}
	in.stack[0] = uint64(len(msg))
	if err := in.funcs[fn].CallWithStack(ctx, in.stack[:]); err != nil {
		return nil, err
	}
	addr, size := uint32(in.stack[0]>>32), uint32(in.stack[0])
	if size > maxAnswer {
		return nil, fmt.Errorf("%s returned %d bytes, more than %d", fn, size, maxAnswer)
	}
	answer, ok := in.mod.Memory().Read(addr, size)
	if !ok {
		return nil, fmt.Errorf("%s returned an address outside its memory", fn)
	}
	return answer, nil
}

func (in *instance) write(ctx context.Context, msg []byte) error {
	if len(msg) > int(in.size) {
		size := uint32(max(len(msg), minInput))
		in.stack[0] = uint64(size)
		if err := in.funcs["pdb_alloc"].CallWithStack(ctx, in.stack[:]); err != nil {
			return fmt.Errorf("pdb_alloc: %w", err)
		}
		in.addr, in.size = uint32(in.stack[0]), size
	}
	if !in.mod.Memory().Write(in.addr, msg) {
		return errors.New("pdb_alloc returned an address outside its memory")
	}
	return nil
}

// output collects what a module prints during one call.
type output struct {
	log    *slog.Logger
	plugin string
	buf    []byte
	cut    bool
}

func (o *output) Write(b []byte) (int, error) {
	n := min(len(b), maxOutput-len(o.buf))
	o.buf = append(o.buf, b[:n]...)
	o.cut = o.cut || n < len(b)
	return len(b), nil
}

func (o *output) flush() {
	if text := strings.TrimSpace(string(o.buf)); text != "" {
		o.log.Warn("plugin output", "plugin", o.plugin, "text", text, "truncated", o.cut)
	}
	o.buf, o.cut = o.buf[:0], false
}
