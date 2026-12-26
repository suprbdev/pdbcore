package confx

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

type loadingConfig struct {
	Plugins struct {
		Plugins[struct{}] `koanf:",squash"`
		PluginLoading     `koanf:",squash"`
	} `koanf:"plugins"`
}

func loadingDefaults() loadingConfig {
	var c loadingConfig
	c.Plugins.PluginLoading = DefaultPluginLoading()
	return c
}

func TestPluginLoadingSection(t *testing.T) {
	t.Setenv("PDBX_PLUGINS_LIMITS_CALL__TIMEOUT", "250ms")
	t.Setenv("PDBX_PLUGINS_CACHE__DIR", "/var/cache/pdbx")
	hash := strings.Repeat("ab", 32)
	path := writeYAML(t, `
plugins:
  disabled: [postgis]
  load:
    - path: /plugins/guard
      sha256: `+hash+`
      allow: [request, names]
      priority: 60
      settings: {claim: org_id, roles: [a, b], strict: true, max: 3}
`)
	c := loadingDefaults()
	if err := Load("PDBX_", path, &c); err != nil {
		t.Fatal(err)
	}
	want := DefaultPluginLoading()
	want.Load = []PluginEntry{{Path: "/plugins/guard", SHA256: hash, Allow: []string{"request", "names"}, Priority: 60,
		Settings: map[string]any{"claim": "org_id", "roles": []any{"a", "b"}, "strict": true, "max": 3}}}
	want.Limits.CallTimeout = 250 * time.Millisecond
	want.CacheDir = "/var/cache/pdbx"
	if got := c.Plugins.PluginLoading; !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if len(c.Plugins.Disabled) != 1 {
		t.Errorf("disabled = %v", c.Plugins.Disabled)
	}
	if errs := ValidatePluginLoading(c.Plugins.PluginLoading); len(errs) > 0 {
		t.Error(errs)
	}

	path = writeYAML(t, "plugins:\n  load:\n    - path: /p\n      sha265: x\n")
	c = loadingDefaults()
	if err := Load("PDBX_", path, &c); err == nil || !strings.Contains(err.Error(), "sha265") {
		t.Errorf("unknown key of an entry: %v", err)
	}
}

func TestPluginLoadingExample(t *testing.T) {
	c := loadingDefaults()
	out := ExampleYAML(&c)
	for _, want := range []string{"  load: []\n", "    memory_bytes: 67108864\n", "    call_timeout: \"100ms\"\n", "  unverified: false\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("example lacks %q:\n%s", want, out)
		}
	}
}

func TestValidatePluginLoading(t *testing.T) {
	if errs := ValidatePluginLoading(DefaultPluginLoading()); len(errs) > 0 {
		t.Errorf("defaults: %v", errs)
	}
	hash := strings.Repeat("0", 64)
	for _, tc := range []struct {
		name string
		edit func(*PluginLoading)
		want string
	}{
		{"path", func(p *PluginLoading) { p.Load[0].Path = "" }, "plugins.load[0].path is required"},
		{"no hash", func(p *PluginLoading) { p.Load[0].SHA256 = "" }, "plugins.load[0].sha256 is required"},
		{"short hash", func(p *PluginLoading) { p.Load[0].SHA256 = "abcd" }, "not 64 hexadecimal digits"},
		{"bad hash when unverified", func(p *PluginLoading) { p.Unverified, p.Load[0].SHA256 = true, "zz" }, "not 64 hexadecimal digits"},
		{"no grant", func(p *PluginLoading) { p.Load[0].Allow = nil }, "plugins.load[0].allow is required"},
		{"unknown grant", func(p *PluginLoading) { p.Load[0].Allow = []string{"sql"} }, `"sql" is not one of tags, names, request`},
		{"name", func(p *PluginLoading) { p.Load[0].Name = "my-plugin" }, "plugins.load[0].name"},
		{"priority", func(p *PluginLoading) { p.Load[0].Priority = 50 }, "50 must be from 51 to 999"},
		{"memory", func(p *PluginLoading) { p.Limits.MemoryBytes = 64 }, "memory_bytes"},
		{"call timeout", func(p *PluginLoading) { p.Limits.CallTimeout = 0 }, "call_timeout must be > 0"},
		{"start timeout", func(p *PluginLoading) { p.Limits.StartTimeout = -1 }, "start_timeout must be > 0"},
		{"build timeout", func(p *PluginLoading) { p.Limits.BuildTimeout = 0 }, "build_timeout must be > 0"},
		{"instances", func(p *PluginLoading) { p.Limits.Instances = -1 }, "instances must be >= 0"},
	} {
		p := DefaultPluginLoading()
		p.Load = []PluginEntry{{Path: "/p", SHA256: hash, Allow: []string{"tags"}}}
		tc.edit(&p)
		errs := ValidatePluginLoading(p)
		if len(errs) != 1 || !strings.Contains(errs[0], tc.want) {
			t.Errorf("%s: got %q, want one error with %q", tc.name, errs, tc.want)
		}
	}
	p := DefaultPluginLoading()
	p.Unverified = true
	p.Load = []PluginEntry{{Path: "/p", Allow: []string{"tags"}}}
	if errs := ValidatePluginLoading(p); len(errs) > 0 {
		t.Errorf("unverified without a hash: %v", errs)
	}
}
