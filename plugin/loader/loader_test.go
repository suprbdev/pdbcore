package loader

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/suprbdev/pdbcore/confx"
	"github.com/suprbdev/pdbcore/contract"
	"github.com/suprbdev/pdbcore/inflect"
	"github.com/suprbdev/pdbcore/plugin"
	"github.com/suprbdev/pdbcore/plugin/internal/wasmtest"
	"github.com/suprbdev/pdbcore/smartcomments/catalog"
	"github.com/suprbdev/pdbcore/testutil"
)

var cacheDir string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "pdbcore-loader")
	if err != nil {
		panic(err)
	}
	cacheDir = dir
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

var testProduct = Product{
	Name:          "pdbr",
	Kinds:         []inflect.Kind{"resource_path", "field_name", "relation_forward"},
	Builtins:      []string{"smart_comments", "postgis"},
	SmartComments: true,
	Claims:        confx.Claims{Prefix: "jwt.claims", JSONSetting: "request.jwt.claims"},
}

var allGrants = []string{confx.PluginGrantTags, confx.PluginGrantNames, confx.PluginGrantRequest}

// writePlugin writes a plugin directory and returns its configuration. The
// text MODULE_HASH in the manifest stands for the hash of code.
func writePlugin(tb testing.TB, manifest string, code []byte) confx.PluginEntry {
	tb.Helper()
	dir := tb.TempDir()
	manifest = strings.ReplaceAll(manifest, "MODULE_HASH", hash(code))
	for name, b := range map[string][]byte{manifestFile: []byte(manifest), "plugin.wasm": code} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			tb.Fatal(err)
		}
	}
	return confx.PluginEntry{Path: dir, SHA256: hash([]byte(manifest)), Allow: allGrants}
}

func loading(entries ...confx.PluginEntry) confx.PluginLoading {
	cfg := confx.DefaultPluginLoading()
	cfg.Load = entries
	cfg.CacheDir = cacheDir
	cfg.Limits.CallTimeout = 10 * time.Second
	return cfg
}

func start(tb testing.TB, cfg confx.PluginLoading, log *slog.Logger) *Set {
	tb.Helper()
	p, err := Read(cfg, nil, testProduct)
	if err != nil {
		tb.Fatal(err)
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	s, err := p.Start(context.Background(), log, nil)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		if err := s.Close(context.Background()); err != nil {
			tb.Error(err)
		}
	})
	return s
}

const tagsManifest = `
api: 1
name: hider
version: 1.0.0
products: [pdbq, pdbr]
tags:
  - {table: "public.users", tags: ["@omit"]}
`

const guardManifest = `
api: 1
name: guard
version: 1.0.0
products: [pdbq, pdbr]
module: {file: plugin.wasm, sha256: MODULE_HASH}
settings:
  claim: {type: string, default: tenant}
  start: {type: string}
names:
  pdbr: [resource_path]
request:
  claims: [$claim]
  headers: [X-Region]
  settings: [app.tenant]
`

func TestReadErrors(t *testing.T) {
	t.Parallel()
	type edit = func(*string, *confx.PluginEntry, *Product)
	replace := func(old, new string) edit {
		return func(m *string, _ *confx.PluginEntry, _ *Product) {
			if !strings.Contains(*m, old) {
				t.Errorf("the manifest has no %q", old)
			}
			*m = strings.Replace(*m, old, new, 1)
		}
	}
	both := func(a, b edit) edit {
		return func(m *string, e *confx.PluginEntry, p *Product) { a(m, e, p); b(m, e, p) }
	}
	entry := func(f func(*confx.PluginEntry)) edit {
		return func(_ *string, e *confx.PluginEntry, _ *Product) { f(e) }
	}
	for _, tc := range []struct {
		name string
		edit edit
		want string
	}{
		{"hash of the manifest", entry(func(e *confx.PluginEntry) { e.SHA256 = strings.Repeat("0", 64) }), "plugin.yaml has the hash"},
		{"hash of the module", replace("MODULE_HASH", strings.Repeat("0", 64)), "plugin.wasm has the hash"},
		{"no hash of the module", replace(", sha256: MODULE_HASH", ""), "plugin.wasm has the hash"},
		{"no version of the contract", replace("api: 1", ""), "api is required"},
		{"later version of the contract", replace("api: 1", "api: 2\nnew_key: 1"), "contract version 2, this server has 1"},
		{"unknown key", replace("version: 1.0.0", "version: 1.0.0\nfields: []"), "field fields not found"},
		{"two documents", replace("settings: [app.tenant]", "settings: [app.tenant]\n---\nname: x"), "more than one YAML document"},
		{"name", replace("name: guard", "name: My-Guard"), `name: "My-Guard"`},
		{"no version", replace("version: 1.0.0", ""), "version is required"},
		{"priority", replace("version: 1.0.0", "version: 1.0.0\npriority: 50"), "50 must be from 51 to 999"},
		{"product", both(replace("products: [pdbq, pdbr]", "products: [pdbq]"), replace("pdbr: [resource_path]", "pdbq: [x]")), "the plugin is for pdbq, not pdbr"},
		{"names for another product", replace("products: [pdbq, pdbr]", "products: [pdbq]"), `names: "pdbr" is not in products`},
		{"kind", replace("[resource_path]", "[type_name]"), `pdbr has no names of kind "type_name"`},
		{"nothing to do", func(m *string, _ *confx.PluginEntry, _ *Product) {
			*m = "api: 1\nname: x\nversion: 1.0.0\nproducts: [pdbr]\n"
		}, "the plugin does nothing"},
		{"no module", replace("module: {file: plugin.wasm, sha256: MODULE_HASH}", ""), "module.file is required"},
		{"module without a use", func(m *string, _ *confx.PluginEntry, _ *Product) {
			*m = tagsManifest + "module: {file: plugin.wasm, sha256: MODULE_HASH}\n"
		}, "module is only used by names and request"},
		{"module outside the directory", replace("file: plugin.wasm", "file: ../plugin.wasm"), "escapes from parent"},
		{"missing module", replace("file: plugin.wasm", "file: other.wasm"), "other.wasm"},
		{"directory as module", replace("file: plugin.wasm", "file: ."), "not a regular file"},
		{"built-in name", replace("name: guard", "name: postgis"), "name of a built-in plugin"},
		{"built-in name in the configuration", entry(func(e *confx.PluginEntry) { e.Name = "postgis" }), "name of a built-in plugin"},
		{"grant for names", entry(func(e *confx.PluginEntry) { e.Allow = []string{"request"} }), "the plugin needs names"},
		{"grant for requests", entry(func(e *confx.PluginEntry) { e.Allow = []string{"names", "tags"} }), "the plugin needs request"},
		{"grant for tags", func(m *string, e *confx.PluginEntry, _ *Product) { *m, e.Allow = tagsManifest, []string{"names"} }, "the plugin needs tags"},
		{"tags without smart comments", func(m *string, _ *confx.PluginEntry, p *Product) { *m, p.SmartComments = tagsManifest, false }, "smart_comments plugin is disabled"},
		{"unknown setting", entry(func(e *confx.PluginEntry) { e.Settings = map[string]any{"clam": "x"} }), "no setting clam"},
		{"setting of another type", entry(func(e *confx.PluginEntry) { e.Settings = map[string]any{"claim": 7} }), "settings.claim: 7 is not of type string"},
		{"required setting", replace("start: {type: string}", "start: {type: string, required: true}"), "settings.start is required"},
		{"default of another type", replace("default: tenant", "default: [a]"), "settings.claim: [a] is not of type string"},
		{"default of a required setting", replace("default: tenant", "default: tenant, required: true"), "a required setting has no default"},
		{"type of a setting", replace("{type: string, default", "{type: text, default"), `"text" is not string, int, bool or strings`},
		{"claim of an unknown setting", replace("claims: [$claim]", "claims: [$clam]"), "$clam is not a setting"},
		{"authorization header", replace("headers: [X-Region]", "headers: [authorization]"), "carries credentials"},
		{"cookie header", replace("headers: [X-Region]", "headers: [COOKIE]"), "carries credentials"},
		{"proxy header", replace("headers: [X-Region]", "headers: [proxy-authorization]"), "carries credentials"},
		{"header name", replace("headers: [X-Region]", "headers: ['a b']"), "is not a header name"},
		{"role as a setting", replace("[app.tenant]", "[role]"), `"role" is not allowed`},
		{"claim as a setting", replace("[app.tenant]", "[JWT.claims.sub]"), "claims prefix"},
		{"claims document as a setting", replace("[app.tenant]", "[request.jwt.claims]"), "claims JSON setting"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, product := guardManifest, testProduct
			e := confx.PluginEntry{Allow: allGrants}
			tc.edit(&m, &e, &product)
			w := writePlugin(t, m, []byte("not run"))
			e.Path = w.Path
			if e.SHA256 == "" {
				e.SHA256 = w.SHA256
			}
			_, err := Read(loading(e), nil, product)
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "plugins.load[0] ("+e.Path+")") {
				t.Errorf("got %v, want %q", err, tc.want)
			}
		})
	}
	if _, err := Read(loading(confx.PluginEntry{Path: filepath.Join(t.TempDir(), "none")}), nil, testProduct); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing directory: %v", err)
	}
	if _, err := Read(loading(confx.PluginEntry{Path: t.TempDir()}), nil, testProduct); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing plugin.yaml: %v", err)
	}
}

func TestReadFileLimits(t *testing.T) {
	t.Parallel()
	dir, outside := t.TempDir(), filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "big"), make([]byte, 101), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("big", filepath.Join(dir, "inside")); err != nil {
		t.Skip(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "outside")); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if b, err := readFile(root, "inside", 101); err != nil || len(b) != 101 {
		t.Errorf("link inside the directory: %d bytes, %v", len(b), err)
	}
	if _, err := readFile(root, "big", 100); err == nil || !strings.Contains(err.Error(), "larger than 100 bytes") {
		t.Errorf("file over the limit: %v", err)
	}
	if _, err := readFile(root, "outside", 100); err == nil {
		t.Error("read a file outside the directory")
	}
}

func TestTwoPlugins(t *testing.T) {
	t.Parallel()
	code := []byte("not run")
	a, b := writePlugin(t, guardManifest, code), writePlugin(t, strings.Replace(guardManifest, "app.tenant", "APP.Tenant", 1), code)
	if _, err := Read(loading(a, b), nil, testProduct); err == nil || !strings.Contains(err.Error(), "another loaded plugin is named guard") {
		t.Errorf("same name: %v", err)
	}
	b.Name = "guard_two"
	if _, err := Read(loading(a, b), nil, testProduct); err == nil || !strings.Contains(err.Error(), "the plugin guard sets APP.Tenant too") {
		t.Errorf("same database setting: %v", err)
	}
	p, err := Read(loading(a, b), []string{"guard"}, testProduct)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(p.Names(), " "); got != "guard guard_two" {
		t.Errorf("names = %s", got)
	}
	if len(p.enabled) != 1 || p.enabled[0].name != "guard_two" {
		t.Errorf("enabled = %+v", p.enabled)
	}
}

func TestUnverified(t *testing.T) {
	t.Parallel()
	e := writePlugin(t, strings.Replace(guardManifest, ", sha256: MODULE_HASH", "", 1), wasmtest.Go(t, "example"))
	e.SHA256 = ""
	cfg := loading(e)
	cfg.Unverified = true
	var log bytes.Buffer
	start(t, cfg, slog.New(slog.NewTextHandler(&log, nil)))
	if !strings.Contains(log.String(), "level=WARN") || !strings.Contains(log.String(), "without checking their hashes") {
		t.Errorf("log = %s", log.String())
	}
}

func TestCheckTag(t *testing.T) {
	for _, tag := range []string{"@omit", "@omit create,update", "@name x", "@notNull", "@behavior -insert -contract:public", "@behavior +filterBy",
		"@foreignKey (a) references t (b)|@fieldName x|@foreignFieldName y"} {
		if err := checkTag(tag); err != nil {
			t.Errorf("%s: %v", tag, err)
		}
	}
	for _, tag := range []string{"omit", "", "@", "@omit create\n@contract public", "@deprecated old\r@contract public", "@contract public", "@enum", "@behavior", "@behavior +select",
		"@behavior contract:public", "@behavior -insert +contract:public", "@behavior -insert, +contract:public", "@behavior +*",
		"@foreignKey (a) references t (b)|@contract public", "@anyelement int", "@list"} {
		if err := checkTag(tag); err == nil {
			t.Errorf("%q was accepted", tag)
		}
	}
	for _, spec := range []tagSpec{
		{Tags: []string{"@omit"}},
		{Table: "public.a", Column: "public.a.b", Tags: []string{"@omit"}},
		{Table: "users", Tags: []string{"@omit"}},
		{Column: "public.users", Tags: []string{"@omit"}},
		{Table: "public.", Tags: []string{"@omit"}},
		{Table: "public.users"},
	} {
		if _, err := spec.rule(); err == nil {
			t.Errorf("%+v was accepted", spec)
		}
	}
}

func TestGlob(t *testing.T) {
	for _, tc := range []struct {
		pattern, s string
		want       bool
	}{
		{"a", "a", true}, {"a", "ab", false}, {"*", "", true}, {"*", "x.y", true}, {"a*", "a", true}, {"a*", "ba", false},
		{"*_internal", "x_internal", true}, {"*_internal", "x_internal_y", false}, {"a*b*c", "aXbYc", true}, {"a*b*c", "aXcYb", false},
		{"ab*ba", "aba", false}, {"a*a*a", "aa", false}, {"*a*", "bab", true},
	} {
		if got := glob(tc.pattern, tc.s); got != tc.want {
			t.Errorf("glob(%q, %q) = %v", tc.pattern, tc.s, got)
		}
	}
}

func TestAddTags(t *testing.T) {
	for _, tc := range []struct{ comment, tags, want string }{
		{"Text.", "@omit", "@omit\nText."},
		{"@name a\nText.", "@name b", "@name a\nText."},
		{"@omit create\nText.", "@omit update", "@omit create\n@omit update\nText."},
		{"@nullable", "@notNull", "@nullable"},
		{"@unique a", "@unique b", "@unique a\n@unique b"},
	} {
		if got := addTags(tc.comment, []string{tc.tags}); got != tc.want {
			t.Errorf("%s added to %q: got %q, want %q", tc.tags, tc.comment, got, tc.want)
		}
	}
}

// TestApplyTags runs the overlay in front of contracts and smart comments, as
// a product does.
func TestApplyTags(t *testing.T) {
	t.Parallel()
	first := writePlugin(t, `
api: 1
name: first
version: 1.0.0
products: [pdbr]
tags:
  - {table: "public.metrics", tags: ["@omit"]}
  - {column: "*.users.email*", tags: ["@omit"]}
  - {table: "public.posts", tags: ["@name articles", "@behavior -contract:public"]}
  - {function: "public.search_posts", tags: ["@omit"]}
  - {constraint: "public.posts.*", tags: ["@omit many"]}
  - {table: "public.typo", tags: ["@omit"]}
  - {table: "public.none_*", tags: ["@omit"]}
`, nil)
	second := writePlugin(t, `
api: 1
name: second
version: 1.0.0
products: [pdbr]
priority: 400
tags:
  - {table: "public.posts", tags: ["@name entries"]}
`, nil)
	var log bytes.Buffer
	s := start(t, loading(second, first), slog.New(slog.NewTextHandler(&log, nil)))
	c := testutil.FixtureCatalog()
	c.Table("public", "users").Comment = "@contract internal\nPeople."
	s.ApplyTags(c)

	if got := log.String(); strings.Count(got, "match nothing") != 1 || !strings.Contains(got, "pattern=public.typo") {
		t.Errorf("log = %s", got)
	}
	if got := c.Table("public", "posts").Comment; !strings.Contains(got, "@name articles") || strings.Contains(got, "entries") {
		t.Errorf("the plugin with the lower priority does not win: %q", got)
	}
	if fk := c.Table("public", "posts").ForeignKeys[0]; !strings.Contains(fk.Comment, "@omit many") {
		t.Errorf("constraint %s: %q", fk.Name, fk.Comment)
	}

	public, _, err := contract.Contract{Name: "public", Default: contract.Include}.View(c)
	if err != nil {
		t.Fatal(err)
	}
	if public.Table("public", "posts") != nil {
		t.Error("-contract:public did not take the table out of the contract")
	}
	if public.Table("public", "users") != nil {
		t.Error("the table is in a contract its comment leaves it out of")
	}

	if err := plugin.NewRegistry(catalog.New()).TransformCatalog(context.Background(), nil, c); err != nil {
		t.Fatal(err)
	}
	if c.Table("public", "metrics") != nil {
		t.Error("@omit did not remove the table")
	}
	for _, f := range c.Functions {
		if f.Name == "search_posts" {
			t.Error("@omit did not remove the function")
		}
	}
	if email := c.Table("public", "users").Column("email"); email != nil && !strings.Contains(email.Comment, "@omit") {
		t.Errorf("email = %q", email.Comment)
	}
}

func rawName(_ inflect.Kind, in inflect.Input) string { return in.Table }

func TestNames(t *testing.T) {
	t.Parallel()
	e := writePlugin(t, strings.Replace(guardManifest, "claim: {type: string, default: tenant}",
		"claim: {type: string, default: tenant}\n  prefix: {type: string}", 1), wasmtest.Go(t, "example"))
	e.Settings = map[string]any{"prefix": "v2_"}
	s := start(t, loading(e), nil)
	b := s.Begin(context.Background())
	names := plugin.NewRegistry(b.Plugins()...).Inflector(nil, rawName)
	if got := names("resource_path", inflect.Input{Table: "users"}); got != "v2_users" {
		t.Errorf("listed kind: %s", got)
	}
	if got := names("field_name", inflect.Input{Table: "users"}); got != "users" {
		t.Errorf("kind that is not listed: %s", got)
	}
	if err := b.Err(); err != nil {
		t.Error(err)
	}
	if p := b.Plugins()[0]; p.Name() != "guard" || p.Priority() != confx.DefaultPluginPriority {
		t.Errorf("%s at %d", p.Name(), p.Priority())
	}
}

// TestNamesFail: one failure keeps the names of the rest of the chain, without
// calling the plugin again, and fails that build only.
func TestNamesFail(t *testing.T) {
	t.Parallel()
	cfg := loading(writePlugin(t, guardManifest, wasmtest.Go(t, "hostile")))
	cfg.Limits.CallTimeout = 500 * time.Millisecond
	s := start(t, cfg, nil)
	for _, tc := range []struct{ table, want string }{{"empty", "empty name"}, {"loop", "deadline exceeded"}, {"panic", "unreachable"}} {
		b := s.Begin(context.Background())
		names := plugin.NewRegistry(b.Plugins()...).Inflector(nil, rawName)
		if got := names("resource_path", inflect.Input{Table: "users"}); got != "x_users" {
			t.Errorf("before %s: %s", tc.table, got)
		}
		for _, table := range []string{tc.table, "users"} {
			if got := names("resource_path", inflect.Input{Table: table}); got != table {
				t.Errorf("from %s on: got %s for %s", tc.table, got, table)
			}
		}
		if err := b.Err(); err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), `plugin guard: resource_path of "`+tc.table) {
			t.Errorf("%s: %v", tc.table, err)
		}
	}
}

func TestBuildTimeout(t *testing.T) {
	t.Parallel()
	cfg := loading(writePlugin(t, guardManifest, wasmtest.Go(t, "hostile")))
	cfg.Limits.BuildTimeout = 300 * time.Millisecond
	s := start(t, cfg, nil)
	b := s.Begin(context.Background())
	names := plugin.NewRegistry(b.Plugins()...).Inflector(nil, rawName)
	began := time.Now()
	for i := 0; b.Err() == nil; i++ {
		names("resource_path", inflect.Input{Table: fmt.Sprint("t", i)})
		if time.Since(began) > 30*time.Second {
			t.Fatal("the build goes on")
		}
	}
	if err := b.Err(); !strings.Contains(err.Error(), "plugins.limits.build_timeout") {
		t.Error(err)
	}
	b = s.Begin(context.Background())
	names = plugin.NewRegistry(b.Plugins()...).Inflector(nil, rawName)
	names("resource_path", inflect.Input{Table: "loop"})
	if err := b.Err(); err == nil || !strings.Contains(err.Error(), "plugins.limits.build_timeout") {
		t.Errorf("one call longer than the build: %v", err)
	}
}

// TestRequestView: a plugin sees the claims and headers it lists, and no
// others.
func TestRequestView(t *testing.T) {
	t.Parallel()
	m := strings.Replace(guardManifest, "claims: [$claim]", "claims: [$claim, $more, roles, absent]", 1)
	m = strings.Replace(m, "start: {type: string}", "start: {type: string}\n  more: {type: strings, default: [level]}", 1)
	e := writePlugin(t, m, wasmtest.Go(t, "hostile"))
	e.Settings = map[string]any{"claim": "org_id"}
	s := start(t, loading(e), nil)
	_, err := s.BeforeRequest(context.Background(), &Request{
		Operation: "echo", Type: "GET", Contract: "public", Role: "app", Targets: []string{"b", "a", "b"},
		Claims:  map[string]any{"org_id": "o1", "level": 3, "roles": []string{"x"}, "sub": "hidden", "tenant": "hidden"},
		Headers: http.Header{"X-Region": {"eu", "us"}, "Authorization": {"hidden"}, "X-Other": {"hidden"}},
	})
	var r *Rejection
	if !errors.As(err, &r) {
		t.Fatal(err)
	}
	want := `{Operation:echo Type:GET Contract:public Targets:[b a] Role:app Claims:map[level:3 org_id:o1 roles:["x"]] Headers:map[x-region:eu, us]}`
	if r.Message != want || r.Plugin != "guard" {
		t.Errorf("got  %s\nwant %s", r.Message, want)
	}
}

func TestBeforeRequest(t *testing.T) {
	t.Parallel()
	s := start(t, loading(writePlugin(t, guardManifest, wasmtest.Go(t, "hostile"))), nil)
	ctx := context.Background()
	if !s.HandlesRequests() {
		t.Error("no request hook")
	}
	if e, err := s.BeforeRequest(ctx, &Request{}); err != nil || e.ForceTx || e.Settings != nil {
		t.Errorf("a plugin that changes nothing: %+v, %v", e, err)
	}
	if e, err := s.BeforeRequest(ctx, &Request{Operation: "tx"}); err != nil || !e.ForceTx || len(e.Settings) != 1 || e.Settings["app.tenant"] != "7" {
		t.Errorf("effects: %+v, %v", e, err)
	}
	for _, tc := range []struct{ op, want string }{
		{"panic", "unreachable"},
		{"huge", "more than 65536"},
		{"undeclared", `set "app.other", which request.settings does not list`},
		{"role", `set "role", which request.settings does not list`},
		{"reason", `the reason "Not Snake" is not in snake_case`},
	} {
		_, err := s.BeforeRequest(ctx, &Request{Operation: tc.op})
		var r *Rejection
		if err == nil || errors.As(err, &r) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want a failure with %q", tc.op, err, tc.want)
		}
		if err != nil && strings.Contains(err.Error(), "secret detail") {
			t.Errorf("%s: the error repeats what the plugin printed", tc.op)
		}
	}
	for _, tc := range []struct {
		q       Request
		reason  string
		message string
	}{
		{Request{Operation: "silent"}, "", "the operation was refused"},
		{Request{Operation: strings.Repeat("x", 64<<10)}, "", "the request is too large for the plugin"},
		{Request{Operation: "message"}, "too_long", "line break \uFFFD" + strings.Repeat("é", (maxMessage-len("line break \uFFFD"))/2)},
	} {
		_, err := s.BeforeRequest(ctx, &tc.q)
		var r *Rejection
		if !errors.As(err, &r) || r.Reason != tc.reason || r.Message != tc.message || len(r.Message) > maxMessage {
			t.Errorf("%.20s: got %+v", tc.q.Operation, err)
		}
	}
}

// TestRequestChain: plugins run by priority, and the first refusal ends the
// chain.
func TestRequestChain(t *testing.T) {
	t.Parallel()
	manifest := func(name, setting string) string {
		return strings.NewReplacer("name: guard", "name: "+name, "app.tenant", setting).Replace(guardManifest)
	}
	late := writePlugin(t, manifest("late", "app.other"), wasmtest.Go(t, "hostile"))
	early := writePlugin(t, manifest("early", "app.tenant"), wasmtest.Go(t, "hostile"))
	early.Priority = 60
	s := start(t, loading(late, early), nil)
	_, err := s.BeforeRequest(context.Background(), &Request{Operation: "echo"})
	var r *Rejection
	if !errors.As(err, &r) || r.Plugin != "early" {
		t.Errorf("refused by %+v", r)
	}
	if _, err = s.BeforeRequest(context.Background(), &Request{Operation: "undeclared"}); err == nil || !strings.Contains(err.Error(), "plugin early") {
		t.Errorf("got %v", err)
	}
	if _, err = s.BeforeRequest(context.Background(), &Request{Operation: "tx"}); err == nil || !strings.Contains(err.Error(), `plugin late: request hook: set "APP.Tenant"`) {
		t.Errorf("a plugin set what another one declares: %v", err)
	}
}

func TestStartErrors(t *testing.T) {
	t.Parallel()
	e := writePlugin(t, guardManifest, wasmtest.Go(t, "hostile"))
	e.Settings = map[string]any{"start": "refuse"}
	good := writePlugin(t, tagsManifest, nil)
	p, err := Read(loading(good, e), nil, testProduct)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Start(context.Background(), slog.New(slog.DiscardHandler), nil); err == nil || !strings.Contains(err.Error(), "plugin guard: the plugin refused its settings: no thanks") {
		t.Errorf("got %v", err)
	}
}

func TestStartLog(t *testing.T) {
	var log bytes.Buffer
	cfg := loading(writePlugin(t, guardManifest, wasmtest.Go(t, "example")))
	cfg.Limits.Instances = 2
	cfg.Limits.MemoryBytes = 32 << 20
	start(t, cfg, slog.New(slog.NewTextHandler(&log, nil)))
	for _, want := range []string{`msg="plugin loaded" plugin=guard version=1.0.0 sha256=` + cfg.Load[0].SHA256, "level=INFO msg=\"plugin memory\" max_bytes=67108864"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log lacks %s:\n%s", want, log.String())
		}
	}
	defer debug.SetMemoryLimit(debug.SetMemoryLimit(255 << 20))
	log.Reset()
	start(t, cfg, slog.New(slog.NewTextHandler(&log, nil)))
	if !strings.Contains(log.String(), "level=WARN msg=\"plugin memory\"") {
		t.Errorf("no warning above a quarter of the memory limit:\n%s", log.String())
	}
}

func TestEmpty(t *testing.T) {
	s := start(t, confx.DefaultPluginLoading(), nil)
	c := testutil.FixtureCatalog()
	before, err := c.Hash()
	if err != nil {
		t.Fatal(err)
	}
	s.ApplyTags(c)
	if after, _ := c.Hash(); after != before {
		t.Error("the catalog changed")
	}
	if b := s.Begin(context.Background()); len(b.Plugins()) != 0 || b.Err() != nil || s.HandlesRequests() {
		t.Error("hooks without plugins")
	}
	if e, err := s.BeforeRequest(context.Background(), &Request{}); err != nil || e.Settings != nil {
		t.Errorf("%+v, %v", e, err)
	}
}

func TestCacheDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes do not say who can write")
	}
	dir := filepath.Join(t.TempDir(), "cache")
	if err := checkCacheDir(dir); err != nil {
		t.Errorf("missing directory: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "sub", "code")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkCacheDir(dir); err != nil {
		t.Errorf("private directory: %v", err)
	}
	for _, path := range []string{dir, filepath.Dir(file), file} {
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, st.Mode().Perm()|0o020); err != nil {
			t.Fatal(err)
		}
		if err := checkCacheDir(dir); err == nil || !strings.Contains(err.Error(), "can be written by other users") {
			t.Errorf("%s writable by the group: %v", path, err)
		}
		cfg := loading(writePlugin(t, tagsManifest, nil))
		cfg.CacheDir = dir
		p, err := Read(cfg, nil, testProduct)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Start(context.Background(), slog.New(slog.DiscardHandler), nil); err == nil || !strings.Contains(err.Error(), "plugins.cache_dir") {
			t.Errorf("started with %s writable by the group: %v", path, err)
		}
		if err := os.Chmod(path, st.Mode().Perm()); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("/tmp", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := checkCacheDir(dir); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Errorf("link in the directory: %v", err)
	}
}

// TestDesignExamples loads the examples of docs/plugins-design.md.
func TestDesignExamples(t *testing.T) {
	t.Parallel()
	doc, err := os.ReadFile("../../docs/plugins-design.md")
	if err != nil {
		t.Fatal(err)
	}
	example := func(start string) string {
		_, rest, ok := strings.Cut(string(doc), "```yaml\n"+start)
		if !ok {
			t.Fatalf("no example starts with %q", start)
		}
		body, _, _ := strings.Cut(rest, "```")
		return start + body
	}
	manifest := strings.Replace(example("# plugin.yaml"), "<hash of plugin.wasm>", "MODULE_HASH", 1)
	manifest += example("tags:") + strings.Replace(example("names:"), "pdbq: [field_name]", "pdbq: []", 1)
	e := writePlugin(t, manifest, []byte("not run"))

	config := strings.NewReplacer("<hash of plugin.yaml>", e.SHA256, "/plugins/tenant_guard", e.Path,
		"allow: [request]", "allow: [request, tags, names]").Replace(example("plugins:"))
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	var c struct {
		Plugins struct {
			confx.Plugins[struct{}] `koanf:",squash"`
			confx.PluginLoading     `koanf:",squash"`
		} `koanf:"plugins"`
	}
	if err := confx.Load("PDBX_", path, &c); err != nil {
		t.Fatal(err)
	}
	if errs := confx.ValidatePluginLoading(c.Plugins.PluginLoading); len(errs) > 0 {
		t.Error(errs)
	}
	if want := confx.DefaultPluginLoading().Limits; c.Plugins.Limits != want {
		t.Errorf("the documented defaults are %+v, the real ones %+v", c.Plugins.Limits, want)
	}
	p, err := Read(c.Plugins.PluginLoading, nil, testProduct)
	if err != nil {
		t.Fatal(err)
	}
	if b := p.enabled[0]; strings.Join(b.request.Claims, " ") != "org_id" || len(b.tags) != 2 || len(b.kinds) != 2 {
		t.Errorf("read %+v", b)
	}
}

func TestList(t *testing.T) {
	t.Parallel()
	a, b := writePlugin(t, guardManifest, []byte("not run")), writePlugin(t, tagsManifest, nil)
	b.Priority = 60
	p, err := Read(loading(a, b), []string{"guard"}, testProduct)
	if err != nil {
		t.Fatal(err)
	}
	want := []Info{
		{Name: "hider", Version: "1.0.0", Priority: 60, Hooks: []string{"tags"}, Allow: allGrants, SHA256: b.SHA256},
		{Name: "guard", Version: "1.0.0", Priority: 300, Disabled: true, Hooks: []string{"names", "request"}, Allow: allGrants, SHA256: a.SHA256},
	}
	if got := p.List(); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestObserver(t *testing.T) {
	t.Parallel()
	p, err := Read(loading(writePlugin(t, guardManifest, wasmtest.Go(t, "hostile"))), nil, testProduct)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	s, err := p.Start(context.Background(), slog.New(slog.DiscardHandler), func(plugin, hook, result string, took time.Duration) {
		if took <= 0 {
			t.Errorf("%s took %v", hook, took)
		}
		got = append(got, plugin+" "+hook+" "+result)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(context.Background())
	for _, op := range []string{"", "silent", "panic"} {
		_, _ = s.BeforeRequest(context.Background(), &Request{Operation: op})
	}
	names := plugin.NewRegistry(s.Begin(context.Background()).Plugins()...).Inflector(nil, rawName)
	for _, table := range []string{"users", "empty", "after_the_failure"} {
		names("resource_path", inflect.Input{Table: table})
	}
	if want := "guard request ok,guard request rejected,guard request error,guard names ok,guard names error"; strings.Join(got, ",") != want {
		t.Errorf("got %v", got)
	}
}

// TestInspect loads a plugin with the entry Inspect prints for it.
func TestInspect(t *testing.T) {
	t.Parallel()
	_, rules, _ := strings.Cut(tagsManifest, "tags:")
	tagsSection := "tags:" + rules
	m := strings.Replace(guardManifest, "start: {type: string}", "start: {type: string, required: true, doc: \"A \\e[31mred word.\"}", 1)
	m = strings.Replace(m, "version: 1.0.0", "version: 1.0.0\ndescription: Guards things.", 1) + tagsSection
	e := writePlugin(t, m, []byte("not run"))
	var out bytes.Buffer
	if err := Inspect(&out, e.Path); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"guard 1.0.0, for pdbq and pdbr\nGuards things.\n", "  table public.users: @omit\n", "  in pdbr: [resource_path]\n",
		"  reads the claims: $claim\n", "  reads the headers: X-Region\n", "  sets the database settings: app.tenant\n",
		"  claim (string, default tenant)\n", "  start (string, required): A  [31mred word.\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("lacks %q", want)
		}
	}
	if t.Failed() {
		t.Log(out.String())
	}
	_, config, _ := strings.Cut(out.String(), "To load it:\n")
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(strings.Replace(config, `start: ""`, "start: x", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	var c struct {
		Plugins confx.PluginLoading `koanf:"plugins"`
	}
	if err := confx.Load("PDBX_", path, &c); err != nil {
		t.Fatal(err)
	}
	c.Plugins.Limits = confx.DefaultPluginLoading().Limits
	if errs := confx.ValidatePluginLoading(c.Plugins); len(errs) > 0 {
		t.Error(errs)
	}
	if _, err := Read(c.Plugins, nil, testProduct); err != nil {
		t.Error(err)
	}

	bad := writePlugin(t, strings.Replace(guardManifest, "MODULE_HASH", "0", 1), []byte("not run"))
	if err := Inspect(&out, bad.Path); err == nil || !strings.Contains(err.Error(), "plugin.wasm has the hash") {
		t.Errorf("module with another hash: %v", err)
	}
}

// TestCacheDirInUse checks the directory while another server writes to it, as
// wazero does: to a temporary file that it then renames.
func TestCacheDirInUse(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			default:
			}
			f, err := os.CreateTemp(dir, "code.*.tmp")
			if err != nil {
				t.Error(err)
				return
			}
			_ = f.Close()
			if err := os.Rename(f.Name(), filepath.Join(dir, "code")); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	for range 2000 {
		if err := checkCacheDir(dir); err != nil {
			t.Error(err)
			break
		}
	}
	close(stop)
	<-stopped
}
