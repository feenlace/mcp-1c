package dump

import (
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func TestParseBoundedFormXMLCountsTheWholeStream(t *testing.T) {
	const formAtLimit = "<Form><Title>At limit</Title></Form>"
	limit := int64(len(formAtLimit))
	for _, tc := range []struct {
		name, xml   string
		error       error
		wantTitle   string
		wantPartial bool
	}{
		{name: "exact boundary", xml: formAtLimit, wantTitle: "At limit"},
		{name: "stream grows past boundary", xml: formAtLimit + " ", error: ErrFormXMLTooLarge},
		{name: "malformed under boundary", xml: "<Form><Title>Useful</Title></wrong>", wantTitle: "Useful", wantPartial: true},
		{name: "malformed with long unread tail", xml: "</wrong>" + strings.Repeat("x", 8192), error: ErrFormXMLTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			form, err := parseBoundedFormXML(iotest.OneByteReader(strings.NewReader(tc.xml)), "", limit)
			if tc.error != nil {
				if form != nil || !errors.Is(err, tc.error) {
					t.Fatalf("form=%+v err=%v, want nil and %v", form, err, tc.error)
				}
			} else if err != nil || form == nil || form.Title != tc.wantTitle || form.ParseIncomplete != tc.wantPartial || form.NoFormRoot {
				t.Fatalf("form=%+v err=%v, want title %q and partial=%v", form, err, tc.wantTitle, tc.wantPartial)
			}
		})
	}
}

type readFormInputFunc func([]byte) (int, error)

func (read readFormInputFunc) Read(p []byte) (int, error) { return read(p) }

func TestParseBoundedFormXMLPreservesReadErrors(t *testing.T) {
	readError := errors.New("injected local I/O error")
	for _, tc := range []struct {
		name  string
		input io.Reader
		limit int64
	}{
		{"inside an XML section", io.MultiReader(strings.NewReader("<Form><ChildItems>"), iotest.ErrReader(readError)), 64},
		{"while draining malformed XML", io.MultiReader(strings.NewReader("</invalid>"), iotest.ErrReader(readError)), 64},
		{"buffered data and error", readFormInputFunc(func(p []byte) (int, error) {
			return copy(p, "</invalid>"), readError
		}), 64},
		{"error on the extra byte", readFormInputFunc(func(p []byte) (int, error) {
			return copy(p, "<Form/> "), readError
		}), int64(len("<Form/>"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			form, err := parseBoundedFormXML(tc.input, "", tc.limit)
			if form != nil || err != ErrFormXMLUnreadable {
				t.Fatalf("form=%+v err=%v, want nil and a path-free read refusal", form, err)
			}
		})
	}
	form, err := parseBoundedFormXML(iotest.DataErrReader(strings.NewReader("<Form/>")), "", int64(len("<Form/>")))
	if err != nil || form == nil || form.ParseIncomplete || form.NoFormRoot {
		t.Fatalf("normal EOF with data was refused: form=%+v err=%v", form, err)
	}
}
