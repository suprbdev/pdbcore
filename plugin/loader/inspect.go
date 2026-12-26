package loader

import (
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/suprbdev/pdbcore/confx"
)

// Inspect writes what the plugin in the directory path asks for, and the
// configuration entry that loads it, without running it. The entry holds the
// hash of the plugin.yaml as it is now, so the reader should trust the files.
func Inspect(w io.Writer, path string) error {
	root, err := os.OpenRoot(path)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	raw, err := readFile(root, manifestFile, maxManifest)
	if err != nil {
		return err
	}
	m, err := parseManifest(raw)
	if err != nil {
		return fmt.Errorf("%s: %w", manifestFile, err)
	}
	if m.Module != nil {
		code, err := readFile(root, m.Module.File, maxModule)
		if err != nil {
			return err
		}
		if got := hash(code); !strings.EqualFold(got, m.Module.SHA256) {
			return fmt.Errorf("%s has the hash %s, not %q as %s says", m.Module.File, got, m.Module.SHA256, manifestFile)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s, for %s\n", m.Name, cleanText(m.Version), cleanText(strings.Join(m.Products, " and ")))
	if m.Description != "" {
		fmt.Fprintf(&b, "%s\n", cleanText(m.Description))
	}
	b.WriteString("\n")
	var allow []string
	if len(m.Tags) > 0 {
		allow = append(allow, confx.PluginGrantTags)
		b.WriteString("tags: adds smart tags to\n")
		for _, t := range m.Tags {
			r, err := t.rule()
			if err != nil {
				return err
			}
			fmt.Fprintf(&b, "  %s %s: %s\n", r.kind, cleanText(strings.Join(r.pattern, ".")), cleanText(strings.Join(r.tags, " ")))
		}
	}
	if len(m.Names) > 0 {
		allow = append(allow, confx.PluginGrantNames)
		b.WriteString("names: can change\n")
		for _, product := range m.Products {
			if kinds := m.Names[product]; len(kinds) > 0 {
				fmt.Fprintf(&b, "  in %s: %s\n", cleanText(product), cleanText(fmt.Sprint(kinds)))
			}
		}
	}
	if r := m.Request; r != nil {
		allow = append(allow, confx.PluginGrantRequest)
		b.WriteString("request: sees every operation and can refuse it\n")
		for _, l := range []struct {
			label  string
			values []string
		}{{"reads the claims", r.Claims}, {"reads the headers", r.Headers}, {"sets the database settings", r.Settings}} {
			if len(l.values) > 0 {
				fmt.Fprintf(&b, "  %s: %s\n", l.label, cleanText(strings.Join(l.values, ", ")))
			}
		}
	}
	if len(m.Settings) > 0 {
		b.WriteString("settings:\n")
	}
	required := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(m.Settings)) {
		s := m.Settings[name]
		note := ""
		switch {
		case s.Required:
			note = ", required"
			required[name] = ""
		case s.Default != nil:
			note = fmt.Sprintf(", default %v", s.Default)
		}
		fmt.Fprintf(&b, "  %s\n", cleanText(strings.TrimSuffix(fmt.Sprintf("%s (%s%s): %s", name, s.Type, note, s.Doc), ": ")))
	}
	entry := struct {
		Path     string            `yaml:"path"`
		SHA256   string            `yaml:"sha256"`
		Allow    []string          `yaml:"allow,flow"`
		Settings map[string]string `yaml:"settings,omitempty"`
	}{path, hash(raw), allow, required}
	out, err := yaml.Marshal(map[string]any{"plugins": map[string]any{"load": []any{entry}}})
	if err != nil {
		return err
	}
	fmt.Fprintf(&b, "\nTo load it:\n\n%s", out)
	_, err = io.WriteString(w, b.String())
	return err
}
