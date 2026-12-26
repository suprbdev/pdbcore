// Package loader loads the plugins listed in the plugins section of the
// configuration ([confx.PluginLoading]) when a server starts. A plugin is a
// directory with a plugin.yaml and, for hooks that need code, a WebAssembly
// module. docs/plugins-design.md describes both, and the rules this package
// enforces.
//
// A product first calls [Read], which checks the plugins without running any
// code, then [Plugins.Start]. The [Set] it returns has three uses:
//
//   - [Set.ApplyTags] on every catalog, before contracts and catalog hooks;
//   - [Set.Begin] around every API build, for the naming hooks;
//   - [Set.BeforeRequest] on every operation.
//
// Any problem with a plugin is an error of Read or Start, and the server must
// not start without it.
package loader

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/suprbdev/pdbcore/confx"
	"github.com/suprbdev/pdbcore/inflect"
	"github.com/suprbdev/pdbcore/pgexec"
	"github.com/suprbdev/pdbcore/plugin/wasm"
)

const (
	manifestFile = "plugin.yaml"
	maxManifest  = 1 << 20
	maxModule    = 64 << 20
)

// Product describes the server that loads the plugins.
type Product struct {
	// Name is the product's name in the products of a plugin.yaml.
	Name string
	// Kinds are the kinds of names the product generates.
	Kinds []inflect.Kind
	// Builtins are the names of the built-in plugins.
	Builtins []string
	// SmartComments reports whether the smart_comments plugin is enabled,
	// which the tags of a plugin need.
	SmartComments bool
	// Claims is the configuration's claims section. Plugins cannot set the
	// settings that hold the claims.
	Claims confx.Claims
}

// Plugins are the plugins the configuration lists, read and checked but not
// running.
type Plugins struct {
	cfg     confx.PluginLoading
	names   []string
	all     []Info
	enabled []*bundle
}

// Info describes a loaded plugin.
type Info struct {
	Name     string
	Version  string
	Priority int
	Disabled bool
	// Hooks are what the plugin does in this product: tags, names, request.
	Hooks []string
	// Allow are the grants of the configuration.
	Allow []string
	// SHA256 is the hash of its plugin.yaml.
	SHA256 string
}

// bundle is a plugin as the configuration loads it.
type bundle struct {
	name     string
	version  string
	sha256   string
	priority int
	allow    []string
	settings wasm.Settings
	tags     []tagRule
	kinds    []inflect.Kind
	request  *requestSpec
	// code is the module, nil when the product needs none of its hooks.
	code []byte
}

// Read reads and checks the plugins of cfg, which must have passed
// [confx.ValidatePluginLoading]. The ones named in disabled are left out once
// checked. No plugin code runs.
func Read(cfg confx.PluginLoading, disabled []string, product Product) (*Plugins, error) {
	p := &Plugins{cfg: cfg}
	var errs []error
	settings := map[string]string{}
	for i, e := range cfg.Load {
		b, err := readBundle(e, cfg.Unverified, product)
		if err == nil && slices.Contains(p.names, b.name) {
			err = fmt.Errorf("another loaded plugin is named %s: set name to load it under another one", b.name)
		}
		if err == nil && !slices.Contains(disabled, b.name) {
			err = b.claimSettings(settings)
			p.enabled = append(p.enabled, b)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("plugins.load[%d] (%s): %w", i, e.Path, err))
			continue
		}
		p.names = append(p.names, b.name)
		p.all = append(p.all, Info{Name: b.name, Version: b.version, Priority: b.priority, Hooks: b.hooks(),
			Disabled: slices.Contains(disabled, b.name), Allow: b.allow, SHA256: b.sha256})
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	slices.SortStableFunc(p.all, func(a, b Info) int { return cmp.Compare(a.Priority, b.Priority) })
	return p, nil
}

// List describes the plugins, disabled ones included, in order of priority.
func (p *Plugins) List() []Info { return slices.Clone(p.all) }

// Names returns the names of the plugins, disabled ones included: with the
// built-in ones, the names plugins.disabled accepts.
func (p *Plugins) Names() []string { return slices.Clone(p.names) }

func (b *bundle) hooks() []string {
	var out []string
	if len(b.tags) > 0 {
		out = append(out, confx.PluginGrantTags)
	}
	if len(b.kinds) > 0 {
		out = append(out, confx.PluginGrantNames)
	}
	if b.request != nil {
		out = append(out, confx.PluginGrantRequest)
	}
	return out
}

func readBundle(e confx.PluginEntry, unverified bool, product Product) (*bundle, error) {
	root, err := os.OpenRoot(e.Path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	raw, err := readFile(root, manifestFile, maxManifest)
	if err != nil {
		return nil, err
	}
	b := &bundle{name: e.Name, sha256: hash(raw), priority: e.Priority, allow: e.Allow}
	if !unverified && !strings.EqualFold(b.sha256, e.SHA256) {
		return nil, fmt.Errorf("%s has the hash %s, not the configured %s", manifestFile, b.sha256, e.SHA256)
	}
	m, err := parseManifest(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", manifestFile, err)
	}
	b.version = m.Version
	if b.name == "" {
		b.name = m.Name
	}
	if b.priority == 0 {
		b.priority = confx.DefaultPluginPriority
		if m.Priority != nil {
			b.priority = *m.Priority
		}
	}
	if err := b.configure(m, e, product); err != nil {
		return nil, err
	}
	if m.Module == nil {
		return b, nil
	}
	if b.code, err = readFile(root, m.Module.File, maxModule); err != nil {
		return nil, err
	}
	if got := hash(b.code); !unverified && !strings.EqualFold(got, m.Module.SHA256) {
		return nil, fmt.Errorf("%s has the hash %s, not %q as %s says", m.Module.File, got, m.Module.SHA256, manifestFile)
	}
	if len(b.kinds) == 0 && b.request == nil {
		b.code = nil
	}
	return b, nil
}

// configure checks what the plugin asks for against the configuration and the
// product, and takes it over.
func (b *bundle) configure(m *manifest, e confx.PluginEntry, product Product) error {
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if !slices.Contains(m.Products, product.Name) {
		fail("the plugin is for %s, not %s", strings.Join(m.Products, " and "), product.Name)
	}
	if slices.Contains(product.Builtins, b.name) {
		fail("%s is the name of a built-in plugin", b.name)
	}
	for _, t := range m.Tags {
		r, err := t.rule()
		if err != nil {
			fail("tags: %w", err)
		}
		b.tags = append(b.tags, r)
	}
	if len(m.Tags) > 0 && !product.SmartComments {
		fail("tags have no effect while the smart_comments plugin is disabled")
	}
	b.kinds = m.Names[product.Name]
	for _, k := range b.kinds {
		if !slices.Contains(product.Kinds, k) {
			fail("names: %s has no names of kind %q", product.Name, k)
		}
	}
	for _, need := range []struct {
		grant string
		asked bool
	}{{confx.PluginGrantTags, len(m.Tags) > 0}, {confx.PluginGrantNames, len(b.kinds) > 0}, {confx.PluginGrantRequest, m.Request != nil}} {
		if need.asked && !slices.Contains(e.Allow, need.grant) {
			fail("the plugin needs %s, which allow does not list", need.grant)
		}
	}
	var err error
	if b.settings, err = resolveSettings(m.Settings, e.Settings); err != nil {
		errs = append(errs, err)
	}
	if m.Request != nil && err == nil {
		b.request = m.Request.resolve(b.settings)
		for _, s := range b.request.Settings {
			if err := pgexec.ValidateSetting(s, product.Claims.Prefix, product.Claims.JSONSetting); err != nil {
				fail("request.settings: %w", err)
			}
		}
	}
	return errors.Join(errs...)
}

// claimSettings records the database settings the plugin sets in owners, and
// fails when another plugin sets one of them.
func (b *bundle) claimSettings(owners map[string]string) error {
	if b.request == nil {
		return nil
	}
	for _, s := range b.request.Settings {
		key := strings.ToLower(s)
		if owner, ok := owners[key]; ok && owner != b.name {
			return fmt.Errorf("request.settings: the plugin %s sets %s too", owner, s)
		}
		owners[key] = b.name
	}
	return nil
}

func resolveSettings(specs map[string]settingSpec, given map[string]any) (wasm.Settings, error) {
	var errs []error
	out := wasm.Settings{}
	for name := range given {
		if _, ok := specs[name]; !ok {
			errs = append(errs, fmt.Errorf("settings: the plugin has no setting %s", name))
		}
	}
	for name, spec := range specs {
		v := given[name]
		if v == nil {
			v = spec.Default
		}
		if v == nil {
			if spec.Required {
				errs = append(errs, fmt.Errorf("settings.%s is required", name))
			}
			continue
		}
		vals, err := spec.values(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("settings.%s: %w", name, err))
			continue
		}
		out[name] = vals
	}
	return out, errors.Join(errs...)
}

// resolve returns r with every $setting replaced by the setting's values.
func (r *requestSpec) resolve(s wasm.Settings) *requestSpec {
	out := &requestSpec{Settings: r.Settings, Headers: r.Headers}
	for _, c := range r.Claims {
		if name, ok := strings.CutPrefix(c, "$"); ok {
			out.Claims = append(out.Claims, s.Strings(name)...)
		} else {
			out.Claims = append(out.Claims, c)
		}
	}
	return out
}

func readFile(root *os.Root, name string, limit int64) ([]byte, error) {
	st, err := root.Stat(name)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", name)
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", name, limit)
	}
	return b, nil
}

func hash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
