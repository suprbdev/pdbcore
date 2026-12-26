package loader

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/textproto"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/suprbdev/pdbcore/confx"
	"github.com/suprbdev/pdbcore/inflect"
	"github.com/suprbdev/pdbcore/plugin/wasm"
)

// manifest is the content of a plugin.yaml.
type manifest struct {
	API         int                       `yaml:"api"`
	Name        string                    `yaml:"name"`
	Version     string                    `yaml:"version"`
	Description string                    `yaml:"description"`
	Products    []string                  `yaml:"products"`
	Priority    *int                      `yaml:"priority"`
	Settings    map[string]settingSpec    `yaml:"settings"`
	Module      *moduleSpec               `yaml:"module"`
	Tags        []tagSpec                 `yaml:"tags"`
	Names       map[string][]inflect.Kind `yaml:"names"`
	Request     *requestSpec              `yaml:"request"`
}

type settingSpec struct {
	Type     string `yaml:"type"`
	Default  any    `yaml:"default"`
	Required bool   `yaml:"required"`
	Doc      string `yaml:"doc"`
}

type moduleSpec struct {
	File   string `yaml:"file"`
	SHA256 string `yaml:"sha256"`
}

type tagSpec struct {
	Table      string   `yaml:"table"`
	Column     string   `yaml:"column"`
	Constraint string   `yaml:"constraint"`
	Function   string   `yaml:"function"`
	Tags       []string `yaml:"tags"`
}

type requestSpec struct {
	Claims   []string `yaml:"claims"`
	Headers  []string `yaml:"headers"`
	Settings []string `yaml:"settings"`
}

// parseManifest decodes and checks a plugin.yaml on its own, without the
// configuration.
func parseManifest(b []byte) (*manifest, error) {
	var version struct {
		API *int `yaml:"api"`
	}
	if err := yaml.Unmarshal(b, &version); err != nil {
		return nil, err
	}
	if version.API == nil {
		return nil, errors.New("api is required")
	}
	if *version.API != wasm.Version {
		return nil, fmt.Errorf("the plugin uses contract version %d, this server has %d", *version.API, wasm.Version)
	}
	m := &manifest{}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(m); err != nil {
		return nil, err
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, errors.New("more than one YAML document")
	}
	return m, m.check()
}

func (m *manifest) check() error {
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if !confx.ValidPluginName(m.Name) {
		fail("name: %q must be 1-63 lower-case letters, digits or _, starting with a letter", m.Name)
	}
	if m.Version == "" {
		fail("version is required")
	}
	if len(m.Products) == 0 {
		fail("products is required")
	}
	if p := m.Priority; p != nil && (*p < confx.MinPluginPriority || *p > confx.MaxPluginPriority) {
		fail("priority: %d must be from %d to %d", *p, confx.MinPluginPriority, confx.MaxPluginPriority)
	}
	for name, s := range m.Settings {
		if !confx.ValidPluginName(name) {
			fail("settings: the name %q must be 1-63 lower-case letters, digits or _, starting with a letter", name)
		}
		if err := s.check(); err != nil {
			fail("settings.%s: %w", name, err)
		}
	}
	for i, t := range m.Tags {
		if _, err := t.rule(); err != nil {
			fail("tags[%d]: %w", i, err)
		}
	}
	for product := range m.Names {
		if !slices.Contains(m.Products, product) {
			fail("names: %q is not in products", product)
		}
	}
	if m.Request != nil {
		if err := m.Request.check(m.Settings); err != nil {
			fail("request: %w", err)
		}
	}
	needsModule := len(m.Names) > 0 || m.Request != nil
	switch {
	case !needsModule && len(m.Tags) == 0:
		fail("the plugin does nothing: tags, names or request is required")
	case needsModule && (m.Module == nil || m.Module.File == ""):
		fail("module.file is required with names or request")
	case !needsModule && m.Module != nil:
		fail("module is only used by names and request")
	}
	return errors.Join(errs...)
}

func (s settingSpec) check() error {
	if !slices.Contains([]string{"string", "int", "bool", "strings"}, s.Type) {
		return fmt.Errorf("type: %q is not string, int, bool or strings", s.Type)
	}
	if s.Default == nil {
		return nil
	}
	if s.Required {
		return errors.New("a required setting has no default")
	}
	_, err := s.values(s.Default)
	return err
}

// values converts v, as YAML decodes it, to the values passed to the module.
func (s settingSpec) values(v any) ([]string, error) {
	switch v := v.(type) {
	case string:
		if s.Type == "string" {
			return []string{v}, nil
		}
	case int:
		if s.Type == "int" {
			return []string{strconv.Itoa(v)}, nil
		}
	case bool:
		if s.Type == "bool" {
			return []string{strconv.FormatBool(v)}, nil
		}
	case []any:
		if s.Type != "strings" {
			break
		}
		out := make([]string, len(v))
		for i, e := range v {
			str, ok := e.(string)
			if !ok {
				return nil, fmt.Errorf("%v is not a string", e)
			}
			out[i] = str
		}
		return out, nil
	}
	return nil, fmt.Errorf("%v is not of type %s", v, s.Type)
}

// credentialHeaders are never passed to a plugin.
var credentialHeaders = []string{"Authorization", "Cookie", "Proxy-Authorization"}

func (r *requestSpec) check(settings map[string]settingSpec) error {
	for _, c := range r.Claims {
		name, ok := strings.CutPrefix(c, "$")
		if !ok {
			if c == "" {
				return errors.New("claims: empty name")
			}
			continue
		}
		s, known := settings[name]
		if !known {
			return fmt.Errorf("claims: %s is not a setting of the plugin", c)
		}
		if s.Type != "string" && s.Type != "strings" {
			return fmt.Errorf("claims: the setting %s is of type %s", c, s.Type)
		}
	}
	for _, h := range r.Headers {
		if h == "" || strings.ContainsFunc(h, func(c rune) bool {
			return c != '-' && c != '_' && (c < '0' || c > '9') && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z')
		}) {
			return fmt.Errorf("headers: %q is not a header name", h)
		}
		if slices.Contains(credentialHeaders, textproto.CanonicalMIMEHeaderKey(h)) {
			return fmt.Errorf("headers: %s carries credentials and is never passed to a plugin", h)
		}
	}
	return nil
}
