package loader

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/suprbdev/pdbcore/introspect"
	"github.com/suprbdev/pdbcore/smarttags"
)

// tagRule adds tags to the catalog objects of one kind that match a pattern.
type tagRule struct {
	kind    string
	pattern []string
	tags    []string
}

// plainTags are the tags a plugin may add besides @behavior: those that
// change how an object is exposed, but not to whom.
var plainTags = []string{"omit", "name", "fieldName", "foreignFieldName", "deprecated", "notNull", "nullable",
	"primaryKey", "unique", "foreignKey", "filterable", "sortable"}

// repeatableTags add to the same tag of the comment. Of any other tag, the
// first one counts.
var repeatableTags = []string{"omit", "behavior", "unique", "foreignKey"}

// oppositeTags are pairs of which a comment holds one.
var oppositeTags = map[string]string{"notNull": "nullable", "nullable": "notNull"}

func (t tagSpec) rule() (tagRule, error) {
	var r tagRule
	segments := 0
	for _, s := range []struct {
		kind, pattern string
		segments      int
	}{{"table", t.Table, 2}, {"column", t.Column, 3}, {"constraint", t.Constraint, 3}, {"function", t.Function, 2}} {
		if s.pattern == "" {
			continue
		}
		if r.kind != "" {
			return r, errors.New("only one of table, column, constraint and function can be set")
		}
		r.kind, r.pattern, segments = s.kind, strings.Split(s.pattern, "."), s.segments
	}
	switch {
	case r.kind == "":
		return r, errors.New("one of table, column, constraint and function is required")
	case len(r.pattern) != segments || slices.Contains(r.pattern, ""):
		return r, fmt.Errorf("%s: %q must have %d parts separated by dots", r.kind, strings.Join(r.pattern, "."), segments)
	case len(t.Tags) == 0:
		return r, errors.New("tags is required")
	}
	for _, tag := range t.Tags {
		if err := checkTag(tag); err != nil {
			return r, err
		}
	}
	r.tags = t.Tags
	return r, nil
}

// checkTag refuses anything but one allowed tag, including the tags after
// each | of a @foreignKey.
func checkTag(tag string) error {
	if !strings.HasPrefix(tag, "@") || strings.ContainsAny(tag, "\r\n") {
		return fmt.Errorf("%q is not a single tag starting with @", tag)
	}
	name, value := splitTag(tag)
	if name == "foreignKey" {
		parts := strings.Split(value, "|")
		for _, part := range parts[1:] {
			if n, _ := splitTag(strings.TrimSpace(part)); n != "fieldName" && n != "foreignFieldName" {
				return fmt.Errorf("%q: only @fieldName and @foreignFieldName can follow |", tag)
			}
		}
		return nil
	}
	if name != "behavior" {
		if !slices.Contains(plainTags, name) {
			return fmt.Errorf("a plugin cannot add @%s", name)
		}
		return nil
	}
	tokens := smarttags.SplitList(value)
	if len(tokens) == 0 {
		return fmt.Errorf("%q has no value", tag)
	}
	for _, tok := range tokens {
		if !strings.HasPrefix(tok, "-") && !strings.EqualFold(tok, "+filterBy") && !strings.EqualFold(tok, "+orderBy") {
			return fmt.Errorf("a plugin cannot add @behavior %s", tok)
		}
	}
	return nil
}

func splitTag(tag string) (name, value string) {
	tag = strings.TrimPrefix(tag, "@")
	if i := strings.IndexAny(tag, " \t"); i >= 0 {
		return tag[:i], strings.TrimSpace(tag[i+1:])
	}
	return tag, ""
}

// apply adds the rule's tags to the matching objects of c, and reports
// whether there were any.
func (r tagRule) apply(c *introspect.Catalog) bool {
	matched := false
	add := func(comment *string, name ...string) {
		for i, part := range name {
			if !glob(r.pattern[i], part) {
				return
			}
		}
		matched = true
		*comment = addTags(*comment, r.tags)
	}
	if r.kind == "function" {
		for _, f := range c.Functions {
			add(&f.Comment, f.Schema, f.Name)
		}
		return matched
	}
	for _, t := range c.Tables {
		switch r.kind {
		case "table":
			add(&t.Comment, t.Schema, t.Name)
		case "column":
			for _, col := range t.Columns {
				add(&col.Comment, t.Schema, t.Name, col.Name)
			}
		case "constraint":
			if t.PrimaryKey != nil {
				add(&t.PrimaryKey.Comment, t.Schema, t.Name, t.PrimaryKey.Name)
			}
			for _, u := range t.Uniques {
				add(&u.Comment, t.Schema, t.Name, u.Name)
			}
			for _, fk := range t.ForeignKeys {
				add(&fk.Comment, t.Schema, t.Name, fk.Name)
			}
		}
	}
	return matched
}

// addTags adds tags to a comment. A tag that counts once is left out when the
// comment has it already, or its opposite.
func addTags(comment string, tags []string) string {
	for _, tag := range tags {
		name, _ := splitTag(tag)
		if !slices.Contains(repeatableTags, name) {
			has, _ := smarttags.Parse(comment)
			if has.Has(name) || has.Has(oppositeTags[name]) {
				continue
			}
		}
		comment = smarttags.Append(comment, tag)
	}
	return comment
}

// glob reports whether s matches pattern, in which * stands for any
// characters.
func glob(pattern, s string) bool {
	first, rest, star := strings.Cut(pattern, "*")
	if !star {
		return pattern == s
	}
	if !strings.HasPrefix(s, first) {
		return false
	}
	s = s[len(first):]
	parts := strings.Split(rest, "*")
	last := parts[len(parts)-1]
	for _, p := range parts[:len(parts)-1] {
		i := strings.Index(s, p)
		if i < 0 {
			return false
		}
		s = s[i+len(p):]
	}
	return strings.HasSuffix(s, last)
}
