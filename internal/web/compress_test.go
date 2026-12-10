package web

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// gunzip returns the text a gzip stream holds.
func gunzip(t *testing.T, body io.Reader) string {
	t.Helper()
	reader, err := gzip.NewReader(body)
	if err != nil {
		t.Fatalf("the body is not gzip: %v", err)
	}
	text, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

// serve answers one GET through the compressing handler, with the given
// Accept-Encoding header when the header is not empty.
func serve(handler http.Handler, acceptEncoding string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	if acceptEncoding != "" {
		request.Header.Set("Accept-Encoding", acceptEncoding)
	}
	recorder := httptest.NewRecorder()
	compress(handler).ServeHTTP(recorder, request)
	return recorder
}

// TestCompressText checks that a page of text goes out as gzip to a client
// that accepts gzip, and plain to a client that does not. A thread page
// with a hundred patches is two megabytes of HTML. The handler here
// writes a page with a stale Content-Length, which must not survive.
func TestCompressText(t *testing.T) {
	page := strings.Repeat("<p>a line of a page</p>\n", 200)
	handler := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "text/html; charset=utf-8")
		writer.Header().Set("Content-Length", "4800")
		writer.WriteHeader(http.StatusNotFound)
		_, _ = writer.Write([]byte(page))
	})

	// A client that accepts gzip gets gzip, with the status kept.
	packed := serve(handler, "br, gzip")
	if packed.Code != http.StatusNotFound {
		t.Errorf("status = %d", packed.Code)
	}
	if packed.Header().Get("Content-Encoding") != "gzip" || packed.Header().Get("Content-Length") != "" {
		t.Errorf("headers = %v", packed.Header())
	}
	if !strings.Contains(packed.Header().Get("Vary"), "Accept-Encoding") {
		t.Errorf("Vary = %q", packed.Header().Get("Vary"))
	}
	if packed.Body.Len() >= len(page) {
		t.Errorf("the body is %d bytes, no smaller than the page", packed.Body.Len())
	}
	if gunzip(t, packed.Body) != page {
		t.Error("the page did not survive compression")
	}

	// A client that does not accept gzip gets the page as written.
	plain := serve(handler, "")
	if plain.Header().Get("Content-Encoding") != "" || plain.Body.String() != page {
		t.Errorf("a client without gzip got encoding %q", plain.Header().Get("Content-Encoding"))
	}
}

// TestCompressLeavesAlone checks the answers that must pass through
// untouched: one that is encoded already, as public-inbox's own gzip
// answers are, one that is not text, as an mbox download is, and one
// without a body. Each handler here writes one such answer.
func TestCompressLeavesAlone(t *testing.T) {
	cases := map[string]http.HandlerFunc{
		"already encoded": func(writer http.ResponseWriter, request *http.Request) {
			writer.Header().Set("Content-Type", "text/html")
			writer.Header().Set("Content-Encoding", "br")
			_, _ = writer.Write([]byte("encoded by someone else"))
		},
		"not text": func(writer http.ResponseWriter, request *http.Request) {
			writer.Header().Set("Content-Type", "application/gzip")
			_, _ = writer.Write([]byte("an mbox, gzipped"))
		},
		"no body": func(writer http.ResponseWriter, request *http.Request) {
			writer.Header().Set("Content-Type", "text/html")
			writer.WriteHeader(http.StatusNotModified)
		},
	}
	for name, handler := range cases {
		answer := serve(handler, "gzip")
		if answer.Header().Get("Content-Encoding") == "gzip" {
			t.Errorf("%s: the answer was compressed", name)
		}
		if name != "no body" && strings.HasPrefix(answer.Body.String(), "\x1f\x8b") {
			t.Errorf("%s: the body is gzip", name)
		}
	}
}

// TestSiteCompresses checks that the site's own pages go through the
// compression: the front page, asked for with gzip accepted, comes back
// as gzip that holds the page.
func TestSiteCompresses(t *testing.T) {
	handler, _ := newSite(t, inboxImported)
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.Header.Set("Accept", browserAccept)
	request.Header.Set("Accept-Encoding", "gzip")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("Content-Encoding = %q", recorder.Header().Get("Content-Encoding"))
	}
	if !strings.Contains(gunzip(t, recorder.Body), "<title>nixlore") {
		t.Error("the compressed body is not the front page")
	}
}
