package onec

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPublicationURL(t *testing.T) {
	a, err := PublicationURL("http://Example.test:80/region/%40archive/")
	if err != nil {
		t.Fatal(err)
	}
	b, err := PublicationURL("http://example.test/region/%40archive")
	if err != nil || !SamePublication(a, b) || a.EscapedPath() != "/region/%40archive" {
		t.Fatal("address spelling or final slash changed publication identity")
	}
	c, err := PublicationURL("http://example.test/region/archive")
	if err != nil || SamePublication(b, c) {
		t.Fatal("another path shares publication identity")
	}

	for _, raw := range []string{
		"https://user@example.test/base",
		"https://example.test/base?",
		"https://example.test/base#",
		"https://example.test/base//",
		"https://example.test/base%2fother",
		"https://example.test/Регион/Архив%2FМай",
		"https://example.test/base/%2E%2e",
		"/base",
	} {
		if _, err := PublicationURL(raw); !errors.Is(err, ErrPublicationURL) {
			t.Error("accepted an address outside the supported publication format")
		}
	}
}

func TestPublicationRedirects(t *testing.T) {
	var neighbor atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/1c/configuration":
			http.Redirect(w, r, "stable/configuration", http.StatusTemporaryRedirect)
		case "/1c/stable/configuration", "/configuration/":
			fmt.Fprintln(w, `{"name":"Test configuration"}`)
		case "/1c/version", "/version":
			http.Redirect(w, r, "/1c-neighbor/version", http.StatusTemporaryRedirect)
		case "/configuration":
			http.Redirect(w, r, "/configuration/", http.StatusPermanentRedirect)
		case "/1c-neighbor/version":
			neighbor.Add(1)
			fmt.Fprintln(w, `{"version":"0.4.10"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	for _, base := range []string{upstream.URL + "/1c", upstream.URL} {
		c := NewClient(base, "reader", "", WithPublicationScope())
		var conf ConfigurationInfo
		if err := c.Get(context.Background(), "/configuration", &conf); err != nil || conf.Name != "Test configuration" {
			t.Fatalf("configuration read failed: %v", err)
		}
		if err := c.Get(context.Background(), "/version", new(VersionInfo)); !errors.Is(err, ErrPublicationRedirect) {
			t.Fatalf("version had an unexpected redirect outcome: %v", err)
		}
	}
	if got := neighbor.Load(); got != 0 {
		t.Fatalf("neighbor publication received %d requests", got)
	}
	var v VersionInfo
	if err := NewClient(upstream.URL+"/1c", "", "").Get(context.Background(), "/version", &v); err != nil || v.Version != "0.4.10" || neighbor.Load() != 1 {
		t.Fatal("legacy same-origin redirect changed")
	}
}

// TestObjectNotFoundMark: a direct client and a profile client mark the same answers, and
// the profile client reports nothing else about the body.
func TestObjectNotFoundMark(t *testing.T) {
	const notFound = `{"error":"Object not found"}`
	for _, tc := range []struct {
		status int
		body   string
		want   bool
	}{
		{404, notFound, true},
		{404, `{"error":"Form not found"}`, false},
		{404, `{"error":"Route not found"}`, false},
		{404, `{"error":{"message":"Object not found"}}`, false},
		{404, `<h1>Object not found</h1>`, false},
		{404, "", false},
		{401, notFound, false},
		{503, notFound, false},
	} {
		srv := statusServer(t, tc.status, "application/json", tc.body)
		for _, opts := range [][]Option{nil, {WithPublicationScope()}} {
			const endpoint = "/object/Subsystem/Sales"
			err := NewClient(srv.URL, "", "", opts...).Get(context.Background(), endpoint, new(ObjectStructure))
			var refusal *StatusError
			if !errors.As(err, &refusal) || refusal.ObjectNotFound != tc.want {
				t.Fatalf("%d %s, profile=%t: got %#v, want ObjectNotFound=%t", tc.status, tc.body, opts != nil, err, tc.want)
			}
			if opts != nil && *refusal != (StatusError{StatusCode: tc.status, Endpoint: endpoint, Base: DisplayBase(srv.URL), ObjectNotFound: tc.want}) {
				t.Errorf("a profile error describes the body: %#v", refusal)
			}
		}
	}
}

// TestProfileRefusalDoesNotWaitForBody: a profile client tells a refusal by its code as
// soon as the headers arrive. Only the 404 for the structure of a subsystem is read further.
func TestProfileRefusalDoesNotWaitForBody(t *testing.T) {
	for _, tc := range []struct {
		status   int
		endpoint string
	}{
		{401, "/configuration"},
		{404, "/configuration"},
		{404, "/object/Catalog/Goods"},
		{401, "/object/Subsystem/Sales"},
		{503, "/object/Subsystem/Sales"},
	} {
		t.Run(fmt.Sprintf("%d %s", tc.status, tc.endpoint), func(t *testing.T) {
			release := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				w.(http.Flusher).Flush()
				<-release
			}))
			defer srv.Close()
			defer close(release)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			err := NewClient(srv.URL, "", "", WithPublicationScope()).Get(ctx, tc.endpoint, new(ObjectStructure))
			var refusal *StatusError
			if !errors.As(err, &refusal) || refusal.StatusCode != tc.status {
				t.Fatalf("got %v, want HTTP %d", err, tc.status)
			}
			if ctx.Err() != nil {
				t.Error("the refusal waited for the body")
			}
		})
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		w.(http.Flusher).Flush()
		time.Sleep(50 * time.Millisecond)
		fmt.Fprint(w, `{"error":"Object not found"}`)
	}))
	defer srv.Close()
	err := NewClient(srv.URL, "", "", WithPublicationScope()).Get(context.Background(), "/object/Subsystem/Sales", new(ObjectStructure))
	var refusal *StatusError
	if !errors.As(err, &refusal) || !refusal.ObjectNotFound {
		t.Errorf("a late body of a subsystem 404 is not read: %#v", err)
	}
}

// TestObjectNotFoundMarkNeedsWholeBody: a 404 is marked only when its body was read to the
// end. A lost connection, a timeout and a body over the limit leave a plain refusal.
func TestObjectNotFoundMarkNeedsWholeBody(t *testing.T) {
	const notFound = `{"error":"Object not found"}`
	padded := func(size int) string {
		const head, tail = `{"error":"Object not found","pad":"`, `"}`
		return head + strings.Repeat("a", size-len(head)-len(tail)) + tail
	}
	for _, tc := range []struct {
		name, body string
		length     int
		stall      bool
		want       bool
	}{
		{"whole", notFound, len(notFound), false, true},
		{"invalid suffix", notFound + "\xd0", len(notFound) + 1, false, false},
		{"up to the limit", padded(maxErrorBodyBytes), maxErrorBodyBytes, false, true},
		{"lost connection", notFound, len(notFound) + 1, false, false},
		{"timeout", notFound, len(notFound) + 1, true, false},
		{"over the limit", padded(maxErrorBodyBytes) + `{"error":"Route not found"}`, maxErrorBodyBytes + 27, false, false},
	} {
		for connection, opts := range map[string][]Option{"base": nil, "profile": {WithPublicationScope()}} {
			t.Run(tc.name+"/"+connection, func(t *testing.T) {
				release := make(chan struct{})
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Length", strconv.Itoa(tc.length))
					w.WriteHeader(http.StatusNotFound)
					fmt.Fprint(w, tc.body)
					w.(http.Flusher).Flush()
					if tc.stall {
						<-release
					}
				}))
				defer srv.Close()
				defer close(release)
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				if tc.stall {
					ctx, cancel = context.WithTimeout(context.Background(), 200*time.Millisecond)
				}
				defer cancel()
				err := NewClient(srv.URL, "", "", opts...).Get(ctx, "/object/Subsystem/Sales", new(ObjectStructure))
				var refusal *StatusError
				if !errors.As(err, &refusal) || refusal.StatusCode != http.StatusNotFound || refusal.ObjectNotFound != tc.want {
					t.Fatalf("got %#v, want HTTP 404 with ObjectNotFound=%t", err, tc.want)
				}
			})
		}
	}
}

func TestPublicationURLPreservesEscapesWithUnicode(t *testing.T) {
	parsed, err := PublicationURL("http://example.test:8080/Регион/%40архив/")
	if err != nil {
		t.Fatal(err)
	}
	saved := parsed.String()
	reopened, err := PublicationURL(saved)
	if err != nil || !SamePublication(reopened, parsed) || reopened.String() != saved ||
		!strings.Contains(saved, "%40") {
		t.Fatal("address changed after reparsing the saved URL")
	}
}

func TestPublicationKeepsDistinctUnicodeHostsSeparate(t *testing.T) {
	a, err := PublicationURL("https://δοκιμήσ.example/1c")
	if err != nil {
		t.Fatal(err)
	}
	b, err := PublicationURL("https://δοκιμής.example/1c")
	if err != nil || SamePublication(a, b) {
		t.Fatal("different DNS labels shared a publication")
	}
}

func TestProfileClientChecksInitialTargetBeforeTransport(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		c := NewClient("http://example.test/1c", "reader", "synthetic", WithPublicationScope())
		c.BaseURL = "http://example.test/other"
		req, err := http.NewRequest(method, c.BaseURL+"/configuration", nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.do(req, "/configuration", nil); !errors.Is(err, errPublicationRequest) {
			t.Fatal("a request outside the profile publication reached the transport path")
		}
		if req.Header.Get("Authorization") != "" {
			t.Fatal("authorization was set before the target was verified")
		}
	}
}
