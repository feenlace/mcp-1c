package jsonshape

import (
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
)

// TestTypeMismatch drives the real decoder rather than constructing
// json.UnmarshalTypeError by hand.
//
// Hand-built fixtures are how a mapping passes against a shape encoding/json
// never produces: the Value field is "number 5" and not "number", and a fixture
// written from the doc comment would have missed that. Every case here is the
// error the decoder actually returned.
func TestTypeMismatch(t *testing.T) {
	type args struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}

	cases := []struct {
		name              string
		decode            func() error
		wantOK            bool
		wantField         string
		wantWant, wantGot string
	}{
		{"number into string field", func() error {
			var a args
			return json.Unmarshal([]byte(`{"query":123}`), &a)
		}, true, "query", kindString, kindNumber},
		{"string into int field", func() error {
			var a args
			return json.Unmarshal([]byte(`{"limit":"пятьдесят"}`), &a)
		}, true, "limit", kindInteger, kindString},
		{"array into struct field", func() error {
			var a args
			return json.Unmarshal([]byte(`{"query":[1]}`), &a)
		}, true, "query", kindString, kindArray},
		{"object into struct field", func() error {
			var a args
			return json.Unmarshal([]byte(`{"query":{}}`), &a)
		}, true, "query", kindString, kindObject},
		{"bool into struct field", func() error {
			var a args
			return json.Unmarshal([]byte(`{"query":true}`), &a)
		}, true, "query", kindString, kindBool},
		{"array at the root of a map", func() error {
			var m map[string][]string
			return json.Unmarshal([]byte(`["a"]`), &m)
		}, true, "", kindObject, kindArray},
		{"syntax error is not a type mismatch", func() error {
			var a args
			return json.Unmarshal([]byte(`not json`), &a)
		}, false, "", "", ""},
		{"nil error is not a type mismatch", func() error { return nil }, false, "", "", ""},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.decode()
			if c.wantOK && err == nil {
				t.Fatal("the fixture decoded cleanly, so this case measures nothing")
			}
			field, want, got, ok := TypeMismatch(err)
			if ok != c.wantOK {
				t.Fatalf("ok = %v, want %v (err = %v)", ok, c.wantOK, err)
			}
			if !ok {
				return
			}
			if field != c.wantField || want != c.wantWant || got != c.wantGot {
				t.Errorf("got (field=%q want=%q got=%q), expected (field=%q want=%q got=%q); err = %v",
					field, want, got, c.wantField, c.wantWant, c.wantGot, err)
			}
		})
	}
}

// TestTypeMismatchUnderMapValue: the field under a map value depends on the Go
// release. Up to Go 1.26 the decoder leaves Field EMPTY there (it took Field from
// struct field names only, and a map key is not one), which is why the
// field-less branch in both callers is not decoration; Go 1.27 reports the map
// key. Both are what the caller wrote, so both are accepted.
func TestTypeMismatchUnderMapValue(t *testing.T) {
	var m map[string][]string
	err := json.Unmarshal([]byte(`{"k":{"a":1}}`), &m)
	if err == nil {
		t.Fatal("the fixture decoded cleanly, so this case measures nothing")
	}
	field, want, got, ok := TypeMismatch(err)
	if !ok {
		t.Fatalf("not recognised as a type mismatch: %v", err)
	}
	if (field != "" && field != "k") || want != kindArray || got != kindObject {
		t.Errorf("got (field=%q want=%q got=%q), expected (field=\"\" or \"k\" want=%q got=%q); err = %v",
			field, want, got, kindArray, kindObject, err)
	}
}

func TestTypeMismatchArrayElementPath(t *testing.T) {
	var input struct {
		Event []string `json:"event"`
	}
	err := json.Unmarshal([]byte(`{"event":[42]}`), &input)
	var ute *json.UnmarshalTypeError
	if !errors.As(err, &ute) {
		t.Fatalf("expected a type mismatch, got %v", err)
	}
	if ute.Field != "event" && ute.Field != "event.0" {
		t.Fatalf("unexpected decoder field %q", ute.Field)
	}
	field, want, got, ok := TypeMismatch(err)
	if !ok || field != ute.Field || want != kindString || got != kindNumber {
		t.Fatalf("got (%q, %q, %q, %v), want (%q, %q, %q, true)",
			field, want, got, ok, ute.Field, kindString, kindNumber)
	}
}

// TestNoGoTypeNameSurvives is the property the package exists for.
func TestNoGoTypeNameSurvives(t *testing.T) {
	type inner struct {
		Query string `json:"query"`
	}
	var v map[string][]inner
	err := json.Unmarshal([]byte(`{"k":[{"query":1}]}`), &v)
	if err == nil {
		t.Fatal("the fixture decoded cleanly")
	}

	// The control first: the decoder's own text DOES name Go, so a clean result
	// below is the package's doing and not the fixture's.
	raw := err.Error()
	if !strings.Contains(raw, "Go struct field") {
		t.Fatalf("the decoder did not produce the shape under repair, so nothing is proven: %q", raw)
	}

	field, want, got, ok := TypeMismatch(err)
	if !ok {
		t.Fatal("a genuine type mismatch was not recognised")
	}
	out := fmt.Sprintf("%s %s %s", field, want, got)
	for _, banned := range []string{"Go ", "struct", "inner", "map[", "[]"} {
		if strings.Contains(out, banned) {
			t.Errorf("the description carries %q: %q", banned, out)
		}
	}
}

// TestUnwrappedMismatchIsFound keeps errors.As load-bearing: both decode sites
// wrap before anyone reads the error.
func TestUnwrappedMismatchIsFound(t *testing.T) {
	var s string
	inner := json.Unmarshal([]byte(`5`), &s)
	if inner == nil {
		t.Fatal("the fixture decoded cleanly")
	}
	wrapped := fmt.Errorf("decoding: %w", inner)
	if _, _, _, ok := TypeMismatch(wrapped); !ok {
		t.Error("a wrapped mismatch was not recognised; both call sites wrap")
	}
	if _, _, _, ok := TypeMismatch(errors.New("decoding: something")); ok {
		t.Error("a plain error was reported as a type mismatch")
	}
}

// TestCallerFieldNameStripsTheEmbeddedGoType is the case the built binary found
// and the in-package guard did not.
func TestCallerFieldNameStripsTheEmbeddedGoType(t *testing.T) {
	type embedded struct {
		Query string `json:"query"`
	}
	type outer struct {
		embedded
		Extra string `json:"extra"`
	}
	var o outer
	err := json.Unmarshal([]byte(`{"query":[1,2]}`), &o)
	if err == nil {
		t.Fatal("the fixture decoded cleanly")
	}

	// The control: the decoder really does put the Go type name in the path, or
	// the strip below is removing something that was never there.
	var ute *json.UnmarshalTypeError
	if !errors.As(err, &ute) {
		t.Fatalf("not a type mismatch: %v", err)
	}
	if !strings.Contains(ute.Field, "embedded") {
		// Go 1.27 no longer puts the embedded Go type in the path, so there is
		// nothing to strip; the caller must still see its own key.
		if field, _, _, _ := TypeMismatch(err); field != "query" {
			t.Errorf("field = %q, want %q", field, "query")
		}
		t.Skipf("the decoder's path %q carries no embedded Go type name on %s, so the "+
			"defect under repair is not reproduced here", ute.Field, runtime.Version())
	}
	if !strings.Contains(ute.Field, ".") {
		t.Fatalf("the decoder produced no dotted path (%q), so this test measures nothing "+
			"about stripping one", ute.Field)
	}

	field, _, _, ok := TypeMismatch(err)
	if !ok {
		t.Fatal("a genuine type mismatch was not recognised")
	}
	if field != "query" {
		t.Errorf("field = %q, want %q; the caller wrote \"query\" and never saw the Go type", field, "query")
	}
}
