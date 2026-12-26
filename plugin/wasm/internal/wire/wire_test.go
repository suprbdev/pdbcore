package wire

import (
	"errors"
	"reflect"
	"testing"

	"github.com/suprbdev/pdbcore/inflect"
)

type message interface {
	Append(b []byte) []byte
	Decode(b []byte) error
}

var messages = []message{
	&Settings{"claim": {"tenant"}, "roles": {"a", "b"}, "empty": nil},
	&Name{Kind: "field_name", Name: "n", In: inflect.Input{Schema: "s", Table: "t", Column: "c", Columns: []string{"x", "y"},
		Constraint: "k", Function: "f", Enum: "e", Domain: "d", Value: "v", IsList: true, ConstraintSchema: "cs", ConstraintTable: "ct"}},
	&Request{Operation: "Q", Type: "query", Contract: "public", Targets: []string{"allUsers"}, Role: "app",
		Claims: map[string]string{"sub": "é", "n": "1"}, Headers: map[string]string{"x-region": "eu"}},
	&Decision{Reject: true, Reason: "c", Message: "m", Settings: map[string]string{"a.b": "c"}, ForceTx: true},
}

func empty(m message) message {
	return reflect.New(reflect.TypeOf(m).Elem()).Interface().(message)
}

func TestRoundTrip(t *testing.T) {
	for _, m := range messages {
		got := empty(m)
		if err := got.Decode(m.Append(nil)); err != nil || !reflect.DeepEqual(got, m) {
			t.Errorf("%T: got %+v, %v, want %+v", m, got, err, m)
		}
	}
}

// TestNameCarriesEveryInputField fails when inflect.Input gains a field the
// format does not carry.
func TestNameCarriesEveryInputField(t *testing.T) {
	v := reflect.ValueOf(messages[1].(*Name).In)
	for i := range v.NumField() {
		if v.Field(i).IsZero() {
			t.Errorf("the round trip does not cover inflect.Input.%s", v.Type().Field(i).Name)
		}
	}
}

func TestMalformed(t *testing.T) {
	for _, m := range messages {
		b := m.Append(nil)
		for n := range b {
			if err := empty(m).Decode(b[:n]); !errors.Is(err, ErrMalformed) {
				t.Errorf("%T cut at %d of %d: %v", m, n, len(b), err)
			}
		}
		if err := empty(m).Decode(append(b, 0)); !errors.Is(err, ErrMalformed) {
			t.Errorf("%T with a trailing byte: %v", m, err)
		}
	}
}

func FuzzDecode(f *testing.F) {
	for _, m := range messages {
		f.Add(m.Append(nil))
	}
	f.Add([]byte{0, 0, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01})
	f.Fuzz(func(t *testing.T, b []byte) {
		for _, m := range messages {
			got := empty(m)
			if got.Decode(b) != nil {
				continue
			}
			again := empty(m)
			if err := again.Decode(got.Append(nil)); err != nil || !reflect.DeepEqual(got, again) {
				t.Errorf("%T: %+v became %+v, %v", m, got, again, err)
			}
		}
	})
}

func TestSettings(t *testing.T) {
	s := Settings{"s": {"x"}, "n": {"-7"}, "b": {"true"}, "l": {"x", "y"}}
	if s.String("s") != "x" || s.Int("n") != -7 || !s.Bool("b") || len(s.Strings("l")) != 2 {
		t.Errorf("values of %v", s)
	}
	if s.String("none") != "" || s.Int("none") != 0 || s.Bool("none") || s.Strings("none") != nil {
		t.Error("a missing setting has a value")
	}
}

func TestNameWithUnknownField(t *testing.T) {
	b := append(appendString(appendString(nil, "kind"), "name"), 0x80, 0x20)
	if err := new(Name).Decode(b); !errors.Is(err, ErrMalformed) {
		t.Errorf("got %v", err)
	}
}
