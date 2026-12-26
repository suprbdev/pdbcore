package smarttags

import (
	"reflect"
	"testing"
)

func TestParse(t *testing.T) {
	cases := []struct {
		name     string
		comment  string
		wantTags Tags
		wantDesc string
	}{
		{"empty", "", nil, ""},
		{"plain comment", "A user of the app.", nil, "A user of the app."},
		{"bare tag", "@omit", Tags{"omit": {""}}, ""},
		{"tag with value", "@name people", Tags{"name": {"people"}}, ""},
		{
			"tags then description",
			"@name people\n@omit create,delete\nA user of the app.\nSecond line.",
			Tags{"name": {"people"}, "omit": {"create,delete"}},
			"A user of the app.\nSecond line.",
		},
		{
			"blank line inside tag block",
			"@omit\n\n@name people\nDesc.",
			Tags{"omit": {""}, "name": {"people"}},
			"Desc.",
		},
		{
			"repeated tags accumulate",
			"@unique email\n@unique full_name, mood",
			Tags{"unique": {"email", "full_name, mood"}},
			"",
		},
		{
			"description with @ mid-text is not a tag",
			"Contact us @support.",
			nil,
			"Contact us @support.",
		},
		{
			"tag lines after description are description",
			"Desc first.\n@omit",
			nil,
			"Desc first.\n@omit",
		},
		{
			"multi-word value",
			"@deprecated use fullName instead",
			Tags{"deprecated": {"use fullName instead"}},
			"",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tags, desc := Parse(tc.comment)
			if !reflect.DeepEqual(tags, tc.wantTags) {
				t.Errorf("tags = %#v, want %#v", tags, tc.wantTags)
			}
			if desc != tc.wantDesc {
				t.Errorf("desc = %q, want %q", desc, tc.wantDesc)
			}
		})
	}
}

func TestOmits(t *testing.T) {
	tags, _ := Parse("@omit create, update\n@omit filter")
	actions, everything := tags.Omits()
	if everything {
		t.Error("everything = true, want false")
	}
	want := map[string]bool{"create": true, "update": true, "filter": true}
	if !reflect.DeepEqual(actions, want) {
		t.Errorf("actions = %v, want %v", actions, want)
	}

	tags, _ = Parse("@omit")
	if _, everything := tags.Omits(); !everything {
		t.Error("bare @omit must omit everything")
	}

	// PostGraphile-V5 @behavior negative tokens map onto omit actions.
	tags, _ = Parse("@behavior -insert -update -delete +select\nDescription.")
	actions, everything = tags.Omits()
	if everything {
		t.Error("@behavior must not omit everything")
	}
	for _, want := range []string{"create", "update", "delete"} {
		if !actions[want] {
			t.Errorf("@behavior must omit %q, got %v", want, actions)
		}
	}
	if actions["read"] {
		t.Error("+select must not omit read")
	}

	tags, _ = Parse("@behavior -filterBy -ORDERBY")
	actions, _ = tags.Omits()
	if want := map[string]bool{"filter": true, "order": true}; !reflect.DeepEqual(actions, want) {
		t.Errorf("v5 spellings: actions = %v, want %v", actions, want)
	}
	tags, _ = Parse("@behavior -filter -order")
	actions, _ = tags.Omits()
	if want := map[string]bool{"filter": true, "order": true}; !reflect.DeepEqual(actions, want) {
		t.Errorf("deprecated spellings: actions = %v, want %v", actions, want)
	}

	for _, comment := range []string{
		"@behavior -*",
		"@behavior -* +select",
		"@behavior +select, -*",
		"@behavior -*\n@behavior +* +filterBy",
	} {
		tags, _ = Parse(comment)
		if _, everything := tags.Omits(); !everything {
			t.Errorf("%q must omit everything", comment)
		}
	}
	tags, _ = Parse("@behavior +* -resource:*")
	if actions, everything := tags.Omits(); everything || len(actions) != 0 {
		t.Errorf("+* and scoped wildcards must omit nothing: %v %v", actions, everything)
	}

	var nilTags Tags
	if actions, everything := nilTags.Omits(); everything || len(actions) != 0 {
		t.Error("nil Tags must omit nothing")
	}
}

func TestOptIns(t *testing.T) {
	cases := []struct {
		comment              string
		filterable, sortable bool
	}{
		{"", false, false},
		{"@filterable", true, false},
		{"@sortable", false, true},
		{"@behavior +filterBy", true, false},
		{"@behavior +orderBy", false, true},
		{"@behavior -insert, FILTERBY\n@behavior orderby", true, true},
		{"@behavior -filterBy -orderBy +select +filter +order", false, false},
	}
	for _, tc := range cases {
		tags, _ := Parse(tc.comment)
		if f, s := tags.Filterable(), tags.Sortable(); f != tc.filterable || s != tc.sortable {
			t.Errorf("%q: filterable, sortable = %v, %v, want %v, %v", tc.comment, f, s, tc.filterable, tc.sortable)
		}
	}
}

func TestHelpers(t *testing.T) {
	tags, _ := Parse("@filterable\n@name people")
	if !tags.Has("filterable") || tags.Has("sortable") {
		t.Error("Has wrong")
	}
	if tags.First("filterable") != "" || tags.First("name") != "people" {
		t.Error("First wrong")
	}
	if Strip("@omit\nKeep me.") != "Keep me." {
		t.Error("Strip wrong")
	}
	if Strip("No tags here.") != "No tags here." {
		t.Error("Strip must not alter tag-free comments")
	}
}

func TestContracts(t *testing.T) {
	cases := []struct {
		comment string
		def     bool
		want    map[string]bool
	}{
		{"plain description", true, map[string]bool{"public": true, "partner": true}},
		{"plain description", false, map[string]bool{"public": false, "partner": false}},
		{"@contract public, Partner", true, map[string]bool{"public": true, "partner": true, "internal": false}},
		{"@contract public\n@contract internal", false, map[string]bool{"public": true, "internal": true, "partner": false}},
		{"@contract", true, map[string]bool{"public": false}},
		{"@contract\n@behavior +contract:public", true, map[string]bool{"public": true, "partner": false}},
		{"@behavior -contract:partner -insert", true, map[string]bool{"public": true, "partner": false}},
		{"@behavior +contract:partner contract:Internal", false, map[string]bool{"partner": true, "internal": true, "public": false}},
		{"@contract partner\n@behavior -contract:partner", true, map[string]bool{"partner": false, "public": false}},
		{"@behavior -contract: +contracts:x -select", true, map[string]bool{"x": true}},
	}
	for _, tc := range cases {
		tags, _ := Parse(tc.comment)
		m := tags.Contracts()
		for name, want := range tc.want {
			if got := m.In(name, tc.def); got != want {
				t.Errorf("%q (default %v): In(%q) = %v, want %v", tc.comment, tc.def, name, got, want)
			}
		}
	}
	if m := Tags(nil).Contracts(); m.Listed || m.In("x", true) != true {
		t.Errorf("nil tags = %+v", m)
	}
	tags, _ := Parse("@behavior -contract:partner")
	if actions, everything := tags.Omits(); everything || len(actions) != 0 {
		t.Errorf("contract tokens must not count as omits: %v %v", actions, everything)
	}
}

func TestCheck(t *testing.T) {
	vocab := Vocabulary{
		OmitActions: []string{"read", "create", "filter", "order"},
		Behavior:    func(tok string) bool { return tok == "+aggregates" },
	}
	tags, _ := Parse("@omit reed, CREATE\n@omit reed, fliter\n" +
		"@behavior -filterBy -orderby -select -insert -update -delete +aggregates\n" +
		"@behavior +contract:public -contract:partner contract:internal\n" +
		"@behavior -filter -Order -filter -aggregates -contract: +nothing")
	got := tags.Check(vocab)
	want := []Issue{
		{Kind: UnknownOmit, Token: "reed"},
		{Kind: UnknownOmit, Token: "fliter"},
		{Kind: DeprecatedBehavior, Token: "-filter", Use: "-filterBy"},
		{Kind: DeprecatedBehavior, Token: "-Order", Use: "-orderBy"},
		{Kind: UnknownBehavior, Token: "-aggregates"},
		{Kind: UnknownBehavior, Token: "-contract:"},
		{Kind: UnknownBehavior, Token: "+nothing"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Check = %+v\nwant    %+v", got, want)
	}
	if issues := Tags(nil).Check(Vocabulary{}); issues != nil {
		t.Errorf("nil Tags: %v", issues)
	}
	tags, _ = Parse("@omit read\n@behavior +aggregates")
	if issues := tags.Check(Vocabulary{}); len(issues) != 2 {
		t.Errorf("empty vocabulary: %v", issues)
	}
}

func TestCheckOverridden(t *testing.T) {
	vocab := Vocabulary{Behavior: func(tok string) bool { return tok == "+aggregates" || tok == "-aggregates" }}
	overridden := func(tok string) Issue { return Issue{Kind: OverriddenBehavior, Token: tok} }
	unknown := func(tok string) Issue { return Issue{Kind: UnknownBehavior, Token: tok} }
	cases := []struct {
		comment string
		want    []Issue
	}{
		{"@behavior -*", nil},
		{"@behavior +filterBy +orderBy filterBy orderBy", nil},
		{"@behavior +filterBy -*", nil},
		{"@behavior +filterBy -filterBy", nil},
		{"@behavior -filterBy +orderBy", nil},
		{"@behavior -aggregates +aggregates", nil},
		{"@omit\n@behavior +contract:public +filterBy", nil},
		{"@behavior +*", []Issue{unknown("+*")}},
		{"@enum\n@behavior +*", nil},
		{"@enum\n@behavior * -insert", nil},
		{"@enum\n@behavior -* +*", []Issue{overridden("+*")}},
		{"@behavior -* +select +*", []Issue{unknown("+select"), unknown("+*")}},
		{"@behavior -* -insert\n@behavior +filterBy orderBy +aggregates +contract:public",
			[]Issue{overridden("+filterBy"), overridden("orderBy"), overridden("+aggregates"), overridden("+contract:public")}},
		{"@behavior -filterBy +filterBy +filterBy", []Issue{overridden("+filterBy")}},
		{"@behavior -order +orderBy", []Issue{
			{Kind: DeprecatedBehavior, Token: "-order", Use: "-orderBy"}, overridden("+orderBy")}},
	}
	for _, tc := range cases {
		tags, _ := Parse(tc.comment)
		if got := tags.Check(vocab); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%q: Check = %+v, want %+v", tc.comment, got, tc.want)
		}
	}
}

func TestKeepsEnumTable(t *testing.T) {
	for comment, want := range map[string]bool{
		"@enum\n@behavior +*":                 true,
		"@enum\n@behavior *":                  true,
		"@enum\n@behavior -insert, +*":        true,
		"@enum\n@omit create\n@behavior +*":   true,
		"@enum":                               false,
		"@enum\n@behavior +select":            false,
		"@behavior +*":                        false,
		"@enum\n@omit\n@behavior +*":          false,
		"@enum\n@behavior +* -*":              false,
		"@enum\n@behavior -* +*":              false,
		"A table.\n@enum\n@behavior +* notes": false,
	} {
		tags, _ := Parse(comment)
		if got := tags.KeepsEnumTable(); got != want {
			t.Errorf("%q: KeepsEnumTable = %v, want %v", comment, got, want)
		}
	}
}

func TestIssueMessage(t *testing.T) {
	cases := []struct {
		issue Issue
		msg   string
		attrs []any
	}{
		{Issue{Kind: UnknownOmit, Token: "reed"}, "unknown @omit action ignored", []any{"action", "reed"}},
		{Issue{Kind: UnknownBehavior, Token: "-x"}, "unknown @behavior token ignored", []any{"token", "-x"}},
		{Issue{Kind: DeprecatedBehavior, Token: "-order", Use: "-orderBy"}, "deprecated @behavior token",
			[]any{"token", "-order", "use", "-orderBy"}},
		{Issue{Kind: OverriddenBehavior, Token: "+orderBy"}, "overridden @behavior token ignored", []any{"token", "+orderBy"}},
	}
	for _, tc := range cases {
		if got := tc.issue.Message(); got != tc.msg {
			t.Errorf("%+v: Message = %q, want %q", tc.issue, got, tc.msg)
		}
		if got := tc.issue.Attrs(); !reflect.DeepEqual(got, tc.attrs) {
			t.Errorf("%+v: Attrs = %v, want %v", tc.issue, got, tc.attrs)
		}
	}
}

func TestAppend(t *testing.T) {
	for _, tc := range []struct{ comment, want string }{
		{"", "@name x\n@omit create"},
		{"A table.\nSecond line.", "@name x\n@omit create\nA table.\nSecond line."},
		{"@omit read", "@omit read\n@name x\n@omit create"},
		{"@omit read\n\nA table.", "@omit read\n\n@name x\n@omit create\nA table."},
		{"  @omit read\nA table.\n@name y", "  @omit read\n@name x\n@omit create\nA table.\n@name y"},
	} {
		got := Append(tc.comment, "@name x", "@omit create")
		if got != tc.want {
			t.Errorf("Append(%q) = %q, want %q", tc.comment, got, tc.want)
		}
		before, desc := Parse(tc.comment)
		tags, after := Parse(got)
		if tags.First("name") != "x" || len(tags.All("omit")) != len(before.All("omit"))+1 || after != desc {
			t.Errorf("%q parses to %v, %q", got, tags, after)
		}
		if Append(tc.comment) != tc.comment {
			t.Errorf("Append(%q) without tags changed it", tc.comment)
		}
	}
}
