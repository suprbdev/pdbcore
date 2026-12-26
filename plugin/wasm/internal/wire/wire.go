// Package wire is the message format between the host and a wasm plugin.
//
// A message is a sequence of fields in a fixed order. A string is its byte
// length as an unsigned varint and its bytes; a list or map is its length as
// an unsigned varint and its elements; a bool is one byte, 0 or 1.
package wire

import (
	"encoding/binary"
	"errors"
	"strconv"

	"github.com/suprbdev/pdbcore/inflect"
)

// Version is the version of the format and of the guest's exports.
const Version = 1

// ErrMalformed is returned for a message that does not decode.
var ErrMalformed = errors.New("malformed message")

// Settings are the values of a plugin's settings, by name. A setting without
// a value is missing. The host has checked every value against its type.
type Settings map[string][]string

// Strings returns the values of a strings setting.
func (s Settings) Strings(name string) []string { return s[name] }

// String returns the value of a string setting, "" when it is missing.
func (s Settings) String(name string) string {
	if v := s[name]; len(v) > 0 {
		return v[0]
	}
	return ""
}

// Int returns the value of an int setting, 0 when it is missing.
func (s Settings) Int(name string) int {
	n, _ := strconv.Atoi(s.String(name))
	return n
}

// Bool returns the value of a bool setting, false when it is missing.
func (s Settings) Bool(name string) bool { return s.String(name) == "true" }

// Name is one generated name offered to a plugin.
type Name struct {
	Kind inflect.Kind
	In   inflect.Input
	// Name is the name the rest of the chain chose.
	Name string
}

// Request is what a request hook sees of an operation.
type Request struct {
	// Operation is the operation's name, or the request path.
	Operation string
	// Type is query, mutation or subscription, or the HTTP method.
	Type string
	// Contract is the schema contract addressed, "" without contracts.
	Contract string
	// Targets are the root fields, resources or functions addressed.
	Targets []string
	// Role is the database role the operation runs as.
	Role string
	// Claims are the verified claims plugin.yaml lists, as SQL sees them: a
	// string claim is its value, any other claim its JSON text.
	Claims map[string]string
	// Headers are the request headers plugin.yaml lists, by lower-case name.
	Headers map[string]string
}

// Decision is a request hook's answer. The zero value lets the operation
// run unchanged.
type Decision struct {
	// Reject refuses the operation. Reason, in snake_case, and Message
	// reach the client.
	Reject  bool
	Reason  string
	Message string
	// Settings are transaction-local settings to add. plugin.yaml must list
	// their names.
	Settings map[string]string
	// ForceTx runs the operation in a transaction.
	ForceTx bool
}

// Append appends the encoding of s to b.
func (s *Settings) Append(b []byte) []byte {
	b = binary.AppendUvarint(b, uint64(len(*s)))
	for k, v := range *s {
		b = appendString(b, k)
		b = appendStrings(b, v)
	}
	return b
}

// Decode sets s to the message b.
func (s *Settings) Decode(b []byte) error {
	r := newReader(b)
	n := r.length()
	*s = make(Settings, n)
	for range n {
		k := r.string()
		(*s)[k] = r.strings()
	}
	return r.done()
}

// The fields of an [inflect.Input] that are set, in the order of their bits.
// Most are empty in any one name, and every field costs a module time.
const (
	hasSchema = 1 << iota
	hasTable
	hasColumn
	hasConstraint
	hasFunction
	hasEnum
	hasDomain
	hasValue
	hasConstraintSchema
	hasConstraintTable
	hasColumns
	isList
)

// Append appends the encoding of n to b: the kind, the name, the set of
// fields of the input as an unsigned varint, and those fields.
func (n *Name) Append(b []byte) []byte {
	in := &n.In
	b = appendString(b, n.Kind)
	b = appendString(b, n.Name)
	fields := [...]string{in.Schema, in.Table, in.Column, in.Constraint, in.Function, in.Enum,
		in.Domain, in.Value, in.ConstraintSchema, in.ConstraintTable}
	set := uint64(0)
	for i, s := range fields {
		if s != "" {
			set |= 1 << i
		}
	}
	if len(in.Columns) > 0 {
		set |= hasColumns
	}
	if in.IsList {
		set |= isList
	}
	b = binary.AppendUvarint(b, set)
	for _, s := range fields {
		if s != "" {
			b = appendString(b, s)
		}
	}
	if len(in.Columns) > 0 {
		b = appendStrings(b, in.Columns)
	}
	return b
}

// Decode sets n to the message b.
func (n *Name) Decode(b []byte) error {
	r := newReader(b)
	in := &n.In
	n.Kind, n.Name = inflect.Kind(r.string()), r.string()
	set := r.uvarint()
	if set&hasSchema != 0 {
		in.Schema = r.string()
	}
	if set&hasTable != 0 {
		in.Table = r.string()
	}
	if set&hasColumn != 0 {
		in.Column = r.string()
	}
	if set&(hasConstraint|hasFunction|hasEnum|hasDomain|hasValue|hasConstraintSchema|hasConstraintTable) != 0 {
		in.Constraint = r.stringIf(set&hasConstraint != 0)
		in.Function = r.stringIf(set&hasFunction != 0)
		in.Enum = r.stringIf(set&hasEnum != 0)
		in.Domain = r.stringIf(set&hasDomain != 0)
		in.Value = r.stringIf(set&hasValue != 0)
		in.ConstraintSchema = r.stringIf(set&hasConstraintSchema != 0)
		in.ConstraintTable = r.stringIf(set&hasConstraintTable != 0)
	}
	if set&hasColumns != 0 {
		in.Columns = r.strings()
	}
	in.IsList = set&isList != 0
	if set >= isList<<1 {
		r.fail()
	}
	return r.done()
}

// Append appends the encoding of q to b.
func (q *Request) Append(b []byte) []byte {
	b = appendString(b, q.Operation)
	b = appendString(b, q.Type)
	b = appendString(b, q.Contract)
	b = appendStrings(b, q.Targets)
	b = appendString(b, q.Role)
	b = appendMap(b, q.Claims)
	return appendMap(b, q.Headers)
}

// Decode sets q to the message b.
func (q *Request) Decode(b []byte) error {
	r := newReader(b)
	q.Operation, q.Type, q.Contract = r.string(), r.string(), r.string()
	q.Targets = r.strings()
	q.Role = r.string()
	q.Claims, q.Headers = r.strMap(), r.strMap()
	return r.done()
}

// Append appends the encoding of d to b.
func (d *Decision) Append(b []byte) []byte {
	b = appendBool(b, d.Reject)
	b = appendString(b, d.Reason)
	b = appendString(b, d.Message)
	b = appendMap(b, d.Settings)
	return appendBool(b, d.ForceTx)
}

// Decode sets d to the message b.
func (d *Decision) Decode(b []byte) error {
	r := newReader(b)
	d.Reject, d.Reason, d.Message = r.bool(), r.string(), r.string()
	d.Settings = r.strMap()
	d.ForceTx = r.bool()
	return r.done()
}

func appendString[S ~string](b []byte, s S) []byte {
	b = binary.AppendUvarint(b, uint64(len(s)))
	return append(b, s...)
}

func appendStrings(b []byte, l []string) []byte {
	b = binary.AppendUvarint(b, uint64(len(l)))
	for _, s := range l {
		b = appendString(b, s)
	}
	return b
}

func appendMap(b []byte, m map[string]string) []byte {
	b = binary.AppendUvarint(b, uint64(len(m)))
	for k, v := range m {
		b = appendString(b, k)
		b = appendString(b, v)
	}
	return b
}

func appendBool(b []byte, v bool) []byte {
	if v {
		return append(b, 1)
	}
	return append(b, 0)
}

// reader decodes the fields of a message in order. After a malformed field
// bad is set and every further read returns a zero value.
type reader struct {
	b   []byte
	s   string
	bad bool
}

func newReader(b []byte) *reader { return &reader{b: b, s: string(b)} }

func (r *reader) skip(n int) {
	r.b, r.s = r.b[n:], r.s[n:]
}

func (r *reader) fail() {
	r.b, r.s, r.bad = nil, "", true
}

func (r *reader) uvarint() uint64 {
	n, k := binary.Uvarint(r.b)
	if k <= 0 {
		r.fail()
		return 0
	}
	r.skip(k)
	return n
}

// length reads a length or count, which is at most the number of bytes
// left: every element takes at least one.
func (r *reader) length() int {
	n := r.uvarint()
	if n > uint64(len(r.b)) {
		r.fail()
		return 0
	}
	return int(n)
}

func (r *reader) string() string {
	if len(r.b) > 0 {
		if n := int(r.b[0]) + 1; n <= 0x80 && n <= len(r.b) {
			s := r.s[1:n]
			r.b, r.s = r.b[n:], r.s[n:]
			return s
		}
	}
	n := r.length()
	s := r.s[:n]
	r.skip(n)
	return s
}

func (r *reader) stringIf(set bool) string {
	if !set {
		return ""
	}
	return r.string()
}

func (r *reader) bool() bool {
	if len(r.b) == 0 || r.b[0] > 1 {
		r.fail()
		return false
	}
	v := r.b[0] == 1
	r.skip(1)
	return v
}

func (r *reader) strings() []string {
	n := r.length()
	if n == 0 {
		return nil
	}
	l := make([]string, n)
	for i := range l {
		l[i] = r.string()
	}
	return l
}

func (r *reader) strMap() map[string]string {
	n := r.length()
	if n == 0 {
		return nil
	}
	m := make(map[string]string, n)
	for range n {
		k := r.string()
		m[k] = r.string()
	}
	return m
}

func (r *reader) done() error {
	if r.bad || len(r.b) > 0 {
		return ErrMalformed
	}
	return nil
}
