package web

import (
	"compress/gzip"
	"mime"
	"net/http"
	"strings"
)

const (
	// encodingGzip is the one content encoding the site applies.
	encodingGzip = "gzip"

	headerAcceptEncoding  = "Accept-Encoding"
	headerContentEncoding = "Content-Encoding"
	headerContentLength   = "Content-Length"
	headerContentType     = "Content-Type"
	headerVary            = "Vary"
)

// compressible holds the media types that shrink under gzip: the text the
// site and public-inbox write. An mbox download is gzip already, and an
// image is compressed by its own format.
var compressible = map[string]bool{
	"text/html":            true,
	"text/css":             true,
	"text/plain":           true,
	"image/svg+xml":        true,
	"application/atom+xml": true,
	"application/json":     true,
}

// compress wraps a handler so that a text answer goes out as gzip to a
// client that accepts gzip. A thread page with a hundred patches is two
// megabytes of HTML and a seventh of that compressed.
//
// An answer passes through untouched when it carries an encoding already,
// when its media type is not text, or when its status allows no body.
func compress(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		// A HEAD request has no body to compress.
		acceptsGzip := strings.Contains(request.Header.Get(headerAcceptEncoding), encodingGzip)
		if !acceptsGzip || request.Method == http.MethodHead {
			next.ServeHTTP(writer, request)
			return
		}

		packing := &gzipWriter{ResponseWriter: writer}
		defer packing.close()
		next.ServeHTTP(packing, request)
	})
}

// gzipWriter is a response writer that decides, when the status is
// written, whether the body is compressed, and compresses the body from
// then on.
type gzipWriter struct {
	http.ResponseWriter

	// packer is the gzip stream, or nil for an answer that passes
	// through untouched.
	packer *gzip.Writer

	// decided says that the status has been written.
	decided bool
}

// WriteHeader decides about compression from the status and the headers
// the handler has set, then sends the status.
func (g *gzipWriter) WriteHeader(status int) {
	if g.decided {
		g.ResponseWriter.WriteHeader(status)
		return
	}
	g.decided = true

	// An answer that will be compressed has a length nobody knows yet.
	if g.wantsGzip(status) {
		header := g.Header()
		header.Set(headerContentEncoding, encodingGzip)
		header.Add(headerVary, headerAcceptEncoding)
		header.Del(headerContentLength)
		g.packer = gzip.NewWriter(g.ResponseWriter)
	}
	g.ResponseWriter.WriteHeader(status)
}

// wantsGzip says whether an answer with this status and the headers set
// so far is compressed.
func (g *gzipWriter) wantsGzip(status int) bool {
	// These statuses carry no body, or a part of one that a client
	// asked for by byte range.
	switch status {
	case http.StatusNoContent, http.StatusNotModified, http.StatusPartialContent:
		return false
	}
	if status < http.StatusOK {
		return false
	}

	// An answer from public-inbox may be encoded already.
	header := g.Header()
	if header.Get(headerContentEncoding) != "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(header.Get(headerContentType))
	if err != nil {
		return false
	}
	return compressible[mediaType]
}

// Write sends body bytes, through the gzip stream when there is one. A
// handler that never wrote a status gets the status every handler gets.
func (g *gzipWriter) Write(body []byte) (int, error) {
	if !g.decided {
		g.WriteHeader(http.StatusOK)
	}
	if g.packer == nil {
		return g.ResponseWriter.Write(body)
	}
	return g.packer.Write(body)
}

// Flush sends what has been written so far, which the proxy asks for
// while public-inbox streams an answer.
func (g *gzipWriter) Flush() {
	if g.packer != nil {
		_ = g.packer.Flush()
	}
	if flusher, ok := g.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// Unwrap returns the writer underneath, for http.ResponseController.
func (g *gzipWriter) Unwrap() http.ResponseWriter {
	return g.ResponseWriter
}

// close ends the gzip stream, if the answer had one.
func (g *gzipWriter) close() {
	if g.packer == nil {
		return
	}
	_ = g.packer.Close()
}
