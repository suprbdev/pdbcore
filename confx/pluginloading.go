package confx

import (
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"
)

// PluginLoading is the part of the plugins section that loads plugins when
// the server starts (see package plugin/loader). A product that supports it
// embeds it next to [Plugins] in its own section type:
//
//	type Plugins struct {
//		confx.Plugins[PluginSettings] `koanf:",squash"`
//		confx.PluginLoading           `koanf:",squash"`
//	}
type PluginLoading struct {
	Load       []PluginEntry `koanf:"load" doc:"Plugins to load at startup. Entries are {path, sha256, allow, name, priority, settings}: the plugin's directory, the hash of its plugin.yaml, what it may do (tags, names, request), and optionally another name, another priority and its settings."`
	Limits     PluginLimits  `koanf:"limits" doc:"Limits of every loaded plugin."`
	CacheDir   string        `koanf:"cache_dir" doc:"Directory keeping compiled plugin modules between starts; empty compiles them at every start. Whoever can write to it can run code in the server."`
	Unverified bool          `koanf:"unverified" doc:"Load plugins without checking their hashes. For plugin development only."`
}

// PluginEntry is one plugin to load.
type PluginEntry struct {
	Path     string         `koanf:"path" doc:"Directory holding plugin.yaml."`
	SHA256   string         `koanf:"sha256" doc:"SHA-256 of plugin.yaml, in hexadecimal."`
	Allow    []string       `koanf:"allow" doc:"What the plugin may do: tags, names, request."`
	Name     string         `koanf:"name" doc:"Name to use instead of the plugin's own, e.g. to load it twice."`
	Priority int            `koanf:"priority" doc:"Priority to use instead of the plugin's own."`
	Settings map[string]any `koanf:"settings" doc:"Values of the settings the plugin declares."`
}

// PluginLimits bounds what a loaded plugin can use.
type PluginLimits struct {
	MemoryBytes  int           `koanf:"memory_bytes" doc:"Memory of one plugin instance."`
	CallTimeout  time.Duration `koanf:"call_timeout" doc:"Time of one call of a plugin."`
	StartTimeout time.Duration `koanf:"start_timeout" doc:"Time to start one plugin instance."`
	BuildTimeout time.Duration `koanf:"build_timeout" doc:"Time of all calls of one plugin while one API is built."`
	Instances    int           `koanf:"instances" doc:"Instances of one plugin, which is the number of calls it runs at the same time; 0 means GOMAXPROCS."`
}

// DefaultPluginLoading loads nothing.
func DefaultPluginLoading() PluginLoading {
	return PluginLoading{Limits: PluginLimits{
		MemoryBytes:  64 << 20,
		CallTimeout:  100 * time.Millisecond,
		StartTimeout: 5 * time.Second,
		BuildTimeout: 10 * time.Second,
	}}
}

// The grants of [PluginEntry.Allow].
const (
	// PluginGrantTags lets a plugin add smart tags to the catalog.
	PluginGrantTags = "tags"
	// PluginGrantNames lets a plugin change generated names.
	PluginGrantNames = "names"
	// PluginGrantRequest lets a plugin see and refuse requests.
	PluginGrantRequest = "request"
)

var pluginGrants = []string{PluginGrantTags, PluginGrantNames, PluginGrantRequest}

// The range of a loaded plugin's priority. Smart comments run at 50, before
// every loaded plugin, so the exact names they set are final.
const (
	MinPluginPriority     = 51
	MaxPluginPriority     = 999
	DefaultPluginPriority = 300
)

const (
	minPluginMemory = 1 << 20
	maxPluginMemory = 4 << 30
)

// ValidPluginName reports whether s is a plugin name: 1 to 63 lower-case
// letters, digits and underscores, starting with a letter.
func ValidPluginName(s string) bool {
	return validContractName(s) && !strings.Contains(s, "-")
}

// ValidatePluginLoading checks the section without reading the plugins.
func ValidatePluginLoading(p PluginLoading) []string {
	var errs []string
	for i, e := range p.Load {
		key := fmt.Sprintf("plugins.load[%d]", i)
		if e.Path == "" {
			errs = append(errs, key+".path is required")
		}
		switch b, err := hex.DecodeString(e.SHA256); {
		case e.SHA256 == "" && !p.Unverified:
			errs = append(errs, key+".sha256 is required (plugins.unverified skips it during development)")
		case e.SHA256 != "" && (err != nil || len(b) != 32):
			errs = append(errs, fmt.Sprintf("%s.sha256: %q is not 64 hexadecimal digits", key, e.SHA256))
		}
		if len(e.Allow) == 0 {
			errs = append(errs, fmt.Sprintf("%s.allow is required: list what the plugin may do (%s)", key, strings.Join(pluginGrants, ", ")))
		}
		for _, g := range e.Allow {
			if !slices.Contains(pluginGrants, g) {
				errs = append(errs, fmt.Sprintf("%s.allow: %q is not one of %s", key, g, strings.Join(pluginGrants, ", ")))
			}
		}
		if e.Name != "" && !ValidPluginName(e.Name) {
			errs = append(errs, fmt.Sprintf("%s.name: %q must be 1-63 lower-case letters, digits or _, starting with a letter", key, e.Name))
		}
		if e.Priority != 0 && (e.Priority < MinPluginPriority || e.Priority > MaxPluginPriority) {
			errs = append(errs, fmt.Sprintf("%s.priority: %d must be from %d to %d", key, e.Priority, MinPluginPriority, MaxPluginPriority))
		}
	}
	l := p.Limits
	if l.MemoryBytes < minPluginMemory || l.MemoryBytes > maxPluginMemory {
		errs = append(errs, fmt.Sprintf("plugins.limits.memory_bytes must be from %d to %d", minPluginMemory, maxPluginMemory))
	}
	for _, d := range []struct {
		key string
		d   time.Duration
	}{{"call_timeout", l.CallTimeout}, {"start_timeout", l.StartTimeout}, {"build_timeout", l.BuildTimeout}} {
		if d.d <= 0 {
			errs = append(errs, "plugins.limits."+d.key+" must be > 0")
		}
	}
	if l.Instances < 0 {
		errs = append(errs, "plugins.limits.instances must be >= 0")
	}
	return errs
}
