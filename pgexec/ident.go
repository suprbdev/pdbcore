package pgexec

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// QuoteIdent double-quotes an SQL identifier, doubling embedded quotes.
func QuoteIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// ValidRole reports whether s is a role a request may switch to: it matches
// [A-Za-z0-9_]+, is not "none" (assigning "none" to the role setting is
// RESET ROLE, which would run the request as the connection's login role),
// is not "public", and does not start with "pg_" (reserved for the
// server's predefined roles), in any letter case.
func ValidRole(s string) bool {
	if !simpleIdent(s) {
		return false
	}
	l := strings.ToLower(s)
	return l != "none" && l != "public" && !strings.HasPrefix(l, "pg_")
}

// ValidClaimKey reports whether s is a safe claim key for set_config
// ([A-Za-z0-9_]+).
func ValidClaimKey(s string) bool { return simpleIdent(s) }

// reservedClaimsNamespaces are first components of ClaimsPrefix that name
// real server or extension settings, which claims must never write.
var reservedClaimsNamespaces = map[string]bool{
	"plpgsql": true, "plperl": true, "plpython": true, "pltcl": true,
	"auto_explain": true, "postgis": true, "pgaudit": true, "sepgsql": true,
	"timescaledb": true, "citus": true, "pglogical": true, "pgsodium": true,
	"cron": true, "anon": true, "pgrst": true, "bdr": true, "pgroonga": true,
}

// ValidateClaimsPrefix checks an Identity.ClaimsPrefix ("" sets no
// per-claim settings): dot-separated components, each a letter or
// underscore followed by letters, digits and underscores, and a first
// component that is not a real setting namespace (plpgsql, auto_explain,
// postgis, anything starting with pg_, ...). Claims are written to
// prefix + "." + key, so a reserved prefix would let a token set server
// or extension settings.
func ValidateClaimsPrefix(prefix string) error {
	if prefix == "" {
		return nil
	}
	return validateSettingName("claims prefix", prefix, "jwt.claims")
}

// ValidateClaimsSetting checks an Identity.ClaimsJSONSetting: the rules of
// ValidateClaimsPrefix, plus at least two components, since PostgreSQL only
// accepts custom settings whose name contains a dot.
func ValidateClaimsSetting(name string) error {
	if !strings.Contains(name, ".") {
		return fmt.Errorf("invalid claims setting %q: use a dotted name such as %q", name, "request.jwt.claims")
	}
	return validateSettingName("claims setting", name, "request.jwt.claims")
}

// builtinSettings are the server's own settings, in lower case, that
// Identity.Settings may assign: they change how values are formatted or
// labelled, not who the request runs as or how much it may consume.
var builtinSettings = map[string]bool{
	"application_name": true, "default_text_search_config": true,
	"lc_monetary": true, "lc_numeric": true, "lc_time": true,
	"timezone": true,
}

// ValidateSetting checks a name of Identity.Settings, whose values may come
// from the client: either a custom dotted setting under the rules of
// ValidateClaimsSetting, or one of application_name,
// default_text_search_config, lc_monetary, lc_numeric, lc_time and
// timezone. Any other server setting (role, session_authorization,
// search_path, row_security, statement_timeout, ...) is refused, and so is
// a name that would overwrite the claims: one under claimsPrefix or equal
// to claimsJSONSetting (either may be empty). Setting names are
// case-insensitive.
func ValidateSetting(name, claimsPrefix, claimsJSONSetting string) error {
	lower := strings.ToLower(name)
	if !strings.Contains(name, ".") {
		if !builtinSettings[lower] {
			return fmt.Errorf("setting %q is not allowed: use a dotted name such as %q, or one of %s",
				name, "app.locale", strings.Join(slices.Sorted(maps.Keys(builtinSettings)), ", "))
		}
		return nil
	}
	if err := validateSettingName("setting", name, "app.locale"); err != nil {
		return err
	}
	if claimsPrefix != "" && strings.HasPrefix(lower, strings.ToLower(claimsPrefix)+".") {
		return fmt.Errorf("setting %q is not allowed: it lies under the claims prefix %q", name, claimsPrefix)
	}
	if claimsJSONSetting != "" && strings.EqualFold(name, claimsJSONSetting) {
		return fmt.Errorf("setting %q is not allowed: it is the claims JSON setting", name)
	}
	return nil
}

func validateSettingName(what, name, example string) error {
	parts := strings.Split(name, ".")
	for _, p := range parts {
		if p == "" || !simpleIdent(p) || (p[0] >= '0' && p[0] <= '9') {
			return fmt.Errorf("invalid %s %q: use dot-separated identifiers such as %q", what, name, example)
		}
	}
	first := strings.ToLower(parts[0])
	if strings.HasPrefix(first, "pg_") || reservedClaimsNamespaces[first] {
		return fmt.Errorf("invalid %s %q: %q is a server or extension settings namespace", what, name, parts[0])
	}
	return nil
}

func simpleIdent(s string) bool {
	for _, r := range s {
		ok := r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if !ok {
			return false
		}
	}
	return s != ""
}
