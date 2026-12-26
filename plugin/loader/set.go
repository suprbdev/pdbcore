package loader

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/suprbdev/pdbcore/confx"
	"github.com/suprbdev/pdbcore/inflect"
	"github.com/suprbdev/pdbcore/introspect"
	"github.com/suprbdev/pdbcore/plugin"
	"github.com/suprbdev/pdbcore/plugin/wasm"
)

// maxMessage is where the message of a [Rejection] is cut.
const maxMessage = 1 << 10

// The results an [Observer] receives.
const (
	resultOK       = "ok"
	resultRejected = "rejected"
	resultError    = "error"
)

// memoryShare is the part of the process's memory limit that plugins may be
// able to use before Start warns: one in memoryShare.
const memoryShare = 4

// Set is the running plugins. It is safe for concurrent use.
type Set struct {
	plugins []*running
	budget  time.Duration
	log     *slog.Logger
	observe Observer
}

// Observer receives every call of a plugin's module: the hook (names or
// request), the result (ok, rejected or error) and the time it took. It must
// be safe for concurrent use.
type Observer func(plugin, hook, result string, took time.Duration)

type running struct {
	*bundle
	module *wasm.Module
}

// Start starts the plugins. observe may be nil. The caller closes the set.
func (p *Plugins) Start(ctx context.Context, log *slog.Logger, observe Observer) (_ *Set, err error) {
	if observe == nil {
		observe = func(string, string, string, time.Duration) {}
	}
	s := &Set{budget: p.cfg.Limits.BuildTimeout, log: log, observe: observe}
	defer func() {
		if err != nil {
			err = errors.Join(err, s.Close(ctx))
		}
	}()
	if p.cfg.CacheDir != "" {
		if err := checkCacheDir(p.cfg.CacheDir); err != nil {
			return nil, fmt.Errorf("plugins.cache_dir: %w", err)
		}
	}
	if p.cfg.Unverified && len(p.enabled) > 0 {
		log.Warn("plugins.unverified is on: plugins are loaded without checking their hashes")
	}
	modules := 0
	for _, b := range p.enabled {
		r := &running{bundle: b}
		s.plugins = append(s.plugins, r)
		if b.code != nil {
			modules++
			if r.module, err = wasm.Load(ctx, b.code, b.options(p.cfg, log)); err != nil {
				return nil, fmt.Errorf("plugin %s: %w", b.name, err)
			}
		}
		log.Info("plugin loaded", "plugin", b.name, "version", b.version, "sha256", b.sha256, "allow", b.allow)
	}
	slices.SortStableFunc(s.plugins, func(a, b *running) int { return cmp.Compare(a.priority, b.priority) })
	if modules > 0 {
		logMemory(log, modules, p.cfg.Limits)
	}
	return s, nil
}

func (b *bundle) options(cfg confx.PluginLoading, log *slog.Logger) wasm.Options {
	return wasm.Options{
		Name:         b.name,
		Inflect:      len(b.kinds) > 0,
		Request:      b.request != nil,
		Settings:     b.settings,
		MaxMemory:    cfg.Limits.MemoryBytes,
		CallTimeout:  cfg.Limits.CallTimeout,
		StartTimeout: cfg.Limits.StartTimeout,
		MaxInstances: cfg.Limits.Instances,
		CacheDir:     cfg.CacheDir,
		Log:          log,
	}
}

// logMemory logs what the plugins can use at most, which counts towards the
// process's memory limit.
func logMemory(log *slog.Logger, modules int, l confx.PluginLimits) {
	instances := l.Instances
	if instances == 0 {
		instances = runtime.GOMAXPROCS(0)
	}
	most := int64(modules) * int64(instances) * int64(l.MemoryBytes)
	limit := debug.SetMemoryLimit(-1)
	level := slog.LevelInfo
	if most > limit/memoryShare {
		level = slog.LevelWarn
	}
	log.Log(context.Background(), level, "plugin memory", "max_bytes", most, "modules", modules,
		"instances", instances, "memory_bytes", l.MemoryBytes, "process_limit_bytes", limit)
}

// Close stops the plugins. Calls still running fail.
func (s *Set) Close(ctx context.Context) error {
	var errs []error
	for _, r := range s.plugins {
		if r.module != nil {
			errs = append(errs, r.module.Close(ctx))
		}
	}
	return errors.Join(errs...)
}

// ApplyTags adds the plugins' smart tags to the comments of c. It belongs
// right after introspection or cache.Load, before contract.Contract.View and
// the catalog hooks, and after Catalog.Hash where the hash is compared with
// the one of a catalog as introspected.
func (s *Set) ApplyTags(c *introspect.Catalog) {
	for _, r := range s.plugins {
		for _, rule := range r.tags {
			pattern := strings.Join(rule.pattern, ".")
			if !rule.apply(c) && !strings.Contains(pattern, "*") {
				s.log.Warn("plugin tags match nothing", "plugin", r.name, "kind", rule.kind, "pattern", pattern)
			}
		}
	}
}

// Build is one build of an API with the plugins' naming hooks.
type Build struct{ hooks []*namingHook }

// Begin starts a build. The product adds [Build.Plugins] to the plugins of
// that build, and must fail it when [Build.Err] returns an error afterwards.
func (s *Set) Begin(ctx context.Context) *Build {
	b := &Build{}
	for _, r := range s.plugins {
		if len(r.kinds) > 0 {
			b.hooks = append(b.hooks, &namingHook{ctx: ctx, running: r, budget: s.budget, observe: s.observe})
		}
	}
	return b
}

// Plugins returns the naming hooks, each a plugin.InflectionHook.
func (b *Build) Plugins() []plugin.Plugin {
	out := make([]plugin.Plugin, len(b.hooks))
	for i, h := range b.hooks {
		out[i] = h
	}
	return out
}

// Err returns what went wrong in the naming hooks. The names of a build that
// had an error are incomplete.
func (b *Build) Err() error {
	var errs []error
	for _, h := range b.hooks {
		h.mu.Lock()
		errs = append(errs, h.err)
		h.mu.Unlock()
	}
	return errors.Join(errs...)
}

// namingHook is a plugin's naming hook during one build. After its first
// error it leaves every name alone.
type namingHook struct {
	*running
	ctx     context.Context
	observe Observer

	mu     sync.Mutex
	budget time.Duration
	err    error
}

func (h *namingHook) Name() string  { return h.name }
func (h *namingHook) Priority() int { return h.priority }

// Inflect implements plugin.InflectionHook.
func (h *namingHook) Inflect(kind inflect.Kind, in inflect.Input, next inflect.Next) string {
	name := next(kind, in)
	if !slices.Contains(h.kinds, kind) {
		return name
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err != nil {
		return name
	}
	start := time.Now()
	got, err := h.module.Inflect(h.ctx, h.budget, kind, in, name)
	took := time.Since(start)
	h.budget -= took
	if h.budget <= 0 {
		err = errors.New("the build took longer than plugins.limits.build_timeout")
	}
	if err != nil {
		h.observe(h.name, confx.PluginGrantNames, resultError, took)
		h.err = fmt.Errorf("plugin %s: %s of %q: %w", h.name, kind, name, err)
		return name
	}
	h.observe(h.name, confx.PluginGrantNames, resultOK, took)
	return got
}

// Request is an operation, before a plugin is shown its part of it.
type Request struct {
	// Operation is the operation's name, or the request path.
	Operation string
	// Type is query, mutation or subscription, or the HTTP method.
	Type string
	// Contract is the schema contract addressed, "" without contracts.
	Contract string
	// Targets are the root fields, resources or functions addressed.
	Targets []string
	// Role is the database role the operation runs as.
	Role string
	// Claims are the verified claims.
	Claims map[string]any
	// Headers are the headers of the HTTP request.
	Headers http.Header
}

// Effects are what the plugins change about an operation they let pass.
type Effects struct {
	// Settings are transaction-local settings to add. Their names pass
	// pgexec.ValidateSetting.
	Settings map[string]string
	// ForceTx runs the operation in a transaction.
	ForceTx bool
}

// Rejection is the error of an operation that a plugin refused. All of it may
// be shown to the client, with the code operation_rejected.
type Rejection struct {
	Plugin string
	// Reason is the plugin's own code, in snake_case, or "".
	Reason  string
	Message string
}

func (r *Rejection) Error() string { return r.Message }

// HandlesRequests reports whether any plugin has a request hook.
func (s *Set) HandlesRequests() bool {
	return slices.ContainsFunc(s.plugins, func(r *running) bool { return r.request != nil })
}

// BeforeRequest asks the plugins about an operation, in order of priority,
// until one refuses it. A refusal is a [*Rejection]. Any other error is a
// failure: the operation must be refused too, as an internal error, and the
// error logged but not shown to the client.
func (s *Set) BeforeRequest(ctx context.Context, q *Request) (Effects, error) {
	var e Effects
	for _, r := range s.plugins {
		if r.request == nil {
			continue
		}
		start := time.Now()
		err := r.beforeRequest(ctx, q, &e)
		result := resultOK
		if rejection := (*Rejection)(nil); errors.As(err, &rejection) {
			result = resultRejected
		} else if err != nil {
			result = resultError
		}
		s.observe(r.name, confx.PluginGrantRequest, result, time.Since(start))
		if err != nil {
			return Effects{}, err
		}
	}
	return e, nil
}

func (r *running) beforeRequest(ctx context.Context, q *Request, e *Effects) error {
	view, err := r.request.view(q)
	if err != nil {
		return fmt.Errorf("plugin %s: %w", r.name, err)
	}
	d, err := r.module.BeforeRequest(ctx, view)
	switch {
	case errors.Is(err, wasm.ErrRequestTooLarge):
		return &Rejection{Plugin: r.name, Message: err.Error()}
	case err != nil:
		return fmt.Errorf("plugin %s: request hook: %w", r.name, err)
	case d.Reason != "" && !confx.ValidPluginName(d.Reason):
		return fmt.Errorf("plugin %s: request hook: the reason %q is not in snake_case", r.name, d.Reason)
	case d.Reject:
		return &Rejection{Plugin: r.name, Reason: d.Reason, Message: cleanMessage(d.Message)}
	}
	for name, value := range d.Settings {
		i := slices.IndexFunc(r.request.Settings, func(s string) bool { return strings.EqualFold(s, name) })
		if i < 0 {
			return fmt.Errorf("plugin %s: request hook: set %q, which request.settings does not list", r.name, name)
		}
		if e.Settings == nil {
			e.Settings = map[string]string{}
		}
		e.Settings[r.request.Settings[i]] = value
	}
	e.ForceTx = e.ForceTx || d.ForceTx
	return nil
}

// view returns the part of q that the plugin asked for.
func (r *requestSpec) view(q *Request) (*wasm.Request, error) {
	v := &wasm.Request{Operation: q.Operation, Type: q.Type, Contract: q.Contract, Role: q.Role,
		Claims: map[string]string{}, Headers: map[string]string{}}
	seen := make(map[string]bool, len(q.Targets))
	for _, t := range q.Targets {
		if !seen[t] {
			seen[t] = true
			v.Targets = append(v.Targets, t)
		}
	}
	for _, name := range r.Claims {
		switch c := q.Claims[name].(type) {
		case nil:
		case string:
			v.Claims[name] = c
		default:
			b, err := json.Marshal(c)
			if err != nil {
				return nil, fmt.Errorf("claim %s: %w", name, err)
			}
			v.Claims[name] = string(b)
		}
	}
	for _, name := range r.Headers {
		if vals := q.Headers.Values(name); len(vals) > 0 {
			v.Headers[strings.ToLower(name)] = strings.Join(vals, ", ")
		}
	}
	return v, nil
}

// cleanMessage makes a plugin's message safe to send, and not longer than
// maxMessage.
func cleanMessage(s string) string {
	s = cleanText(s)
	if len(s) > maxMessage {
		s = s[:maxMessage]
		for !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	if s = strings.TrimSpace(s); s == "" {
		return "the operation was refused"
	}
	return s
}

// cleanText returns s as valid UTF-8 with a space for every control character.
func cleanText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, "\uFFFD"))
}
