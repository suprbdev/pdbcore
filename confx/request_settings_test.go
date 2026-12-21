package confx

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type requestSettingsConfig struct {
	RequestSettings RequestSettings `koanf:"request_settings"`
}

func loadRequestSettings(t *testing.T, yaml string) (RequestSettings, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "c.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	var cfg requestSettingsConfig
	err := Load("PDBX_", path, &cfg)
	return cfg.RequestSettings, err
}

func TestLoadRequestSettings(t *testing.T) {
	t.Setenv("PDBX_REQUEST__SETTINGS_STATIC_APP_MEDIA__URL", "https://env.example.com")
	got, err := loadRequestSettings(t, `
request_settings:
  headers:
    x-locale: app.locale
    X-Timezone: timezone
  static:
    app.media_url: https://file.example.com
    app.flag: true
    app.size: 5
    app.empty:
    app:
      nested: {deep: v}
`)
	if err != nil {
		t.Fatal(err)
	}
	want := RequestSettings{
		Headers: map[string]string{"x-locale": "app.locale", "X-Timezone": "timezone"},
		Static: map[string]string{
			"app.media_url": "https://env.example.com", "app.flag": "true", "app.size": "5",
			"app.empty": "", "app.nested.deep": "v",
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v\nwant %#v", got, want)
	}
	if _, err := loadRequestSettings(t, "request_settings: {static: {app.x: [a, b]}}"); err == nil || !strings.Contains(err.Error(), "app.x: want a single value") {
		t.Fatalf("list value: err = %v", err)
	}
}

func TestValidateRequestSettings(t *testing.T) {
	claims := Claims{Prefix: "jwt.claims", JSONSetting: "request.jwt.claims"}
	ok := RequestSettings{
		Headers: map[string]string{"x-locale": "app.locale", "x-timezone": "timezone"},
		Static:  map[string]string{"app.media_url": "https://media.example.com"},
	}
	if errs := ValidateRequestSettings(ok, claims); len(errs) != 0 {
		t.Fatalf("valid section: %q", errs)
	}
	for _, tc := range []struct {
		name string
		rs   RequestSettings
		want string
	}{
		{"role", RequestSettings{Headers: map[string]string{"x-role": "role"}}, `request_settings.headers.x-role: setting "role" is not allowed`},
		{"static limit", RequestSettings{Static: map[string]string{"statement_timeout": "0"}}, `request_settings.static.statement_timeout: setting "statement_timeout" is not allowed`},
		{"claims prefix", RequestSettings{Headers: map[string]string{"x-user": "JWT.claims.sub"}}, "lies under the claims prefix"},
		{"claims json", RequestSettings{Static: map[string]string{"request.jwt.claims": "{}"}}, "is the claims JSON setting"},
		{"header name", RequestSettings{Headers: map[string]string{"x locale": "app.locale"}}, `"x locale" is not a header name`},
		{"same header", RequestSettings{Headers: map[string]string{"X-A": "app.a", "x-a": "app.b"}}, "the same header as request_settings.headers.X-A"},
		{"same target", RequestSettings{Headers: map[string]string{"x-a": "app.a"}, Static: map[string]string{"App.A": "v"}}, "is already set by request_settings.headers.x-a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			errs := ValidateRequestSettings(tc.rs, claims)
			if len(errs) != 1 || !strings.Contains(errs[0], tc.want) {
				t.Fatalf("errs = %q, want one containing %q", errs, tc.want)
			}
		})
	}
}

func TestRequestSettingsFromRequest(t *testing.T) {
	rs := RequestSettings{
		Headers: map[string]string{"x-locale": "app.locale", "x-timezone": "timezone", "x-empty": "app.empty", "host": "app.host"},
		Static:  map[string]string{"app.media_url": "m"},
	}
	r := httptest.NewRequest("POST", "http://api.example.com/graphql", nil)
	r.Header.Add("X-Locale", "fr")
	r.Header.Add("X-Locale", "de")
	r.Header.Set("X-Empty", "")
	r.Header.Set("X-Other", "ignored")
	want := map[string]string{"app.locale": "fr", "app.host": "api.example.com"}
	if got := rs.FromRequest(r); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	delete(rs.Headers, "host")
	if got := rs.FromRequest(httptest.NewRequest("POST", "/graphql", nil)); got != nil {
		t.Fatalf("no headers: got %v", got)
	}
}
