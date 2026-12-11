package web

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	// partValue names the part of the archive in the pattern of a route.
	partValue = "part"

	// refsPath is what git asks of a repository first: the refs.
	refsPath = "/info/refs"

	// serviceParameter and uploadPackService are how git names a clone
	// or a fetch over the smart protocol when git asks for the refs.
	serviceParameter  = "service"
	uploadPackService = "git-upload-pack"

	// repositorySuffix ends the name of a part where public-inbox names
	// the part as a repository: git/0.git.
	repositorySuffix = ".git"

	// partsDirectory is where public-inbox keeps the parts, under the
	// address of the list.
	partsDirectory = "git/"

	// firstPart is the number of the part every archive has.
	firstPart = 0

	// mirrorFreshness is how old the last push of a part may be for the
	// part's clones to go to the mirror. The mirroring pushes every part
	// each time it runs, a full part included, so an older push means
	// that the mirroring has stopped and the mirror falls behind.
	mirrorFreshness = time.Hour
)

// Mirror says where the parts of the archive are mirrored, so that a
// clone costs the mirror's bandwidth and not the site's. The zero Mirror
// is no mirror.
type Mirror struct {
	// Prefix is the address of a part's repository at the mirror,
	// without the number of the part, which goes at the end.
	Prefix string

	// Marks is the directory the mirroring keeps a file in for each
	// part, named by the part's number and touched after each push of
	// the part that succeeded.
	Marks string
}

// partName is how a part is named, in a file of Marks and at the end of a
// repository's address at the mirror.
func partName(part int) string {
	return strconv.Itoa(part)
}

// parsePart reads the number of a part from a segment of a path: "0", or
// "0.git" where public-inbox names the part as a repository. A segment
// that is not a part's number written the one way partName writes the
// number, such as a Message-ID or "00", is not a part.
func parsePart(segment string) (int, bool) {
	segment = strings.TrimSuffix(segment, repositorySuffix)
	part, err := strconv.Atoi(segment)
	if err != nil || part < firstPart || partName(part) != segment {
		return 0, false
	}
	return part, true
}

// mirrorOf returns the address of a part's repository at the mirror. A
// part has none when the site knows of no mirror, when the part was never
// pushed, and when the last push is older than mirrorFreshness.
func (s *Server) mirrorOf(part int) (string, bool) {
	if s.Mirror.Prefix == "" {
		return "", false
	}
	mark, err := os.Stat(filepath.Join(s.Mirror.Marks, partName(part)))
	if err != nil {
		return "", false
	}
	if s.now().Sub(mark.ModTime()) > mirrorFreshness {
		return "", false
	}
	return s.Mirror.Prefix + partName(part), true
}

// partRefs answers git's request for the refs of a part. A clone or a
// fetch of a mirrored part is sent to the mirror: git follows a redirect
// of this first request and makes every later request of the clone at the
// new address. Every other request for refs goes to rest, which is
// public-inbox.
func (s *Server) partRefs(rest http.Handler) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		// Only the smart protocol learns a new address from a redirect.
		if request.URL.Query().Get(serviceParameter) != uploadPackService {
			rest.ServeHTTP(writer, request)
			return
		}

		part, ok := parsePart(request.PathValue(partValue))
		if !ok {
			rest.ServeHTTP(writer, request)
			return
		}
		mirror, ok := s.mirrorOf(part)
		if !ok {
			rest.ServeHTTP(writer, request)
			return
		}

		// git takes the new address from a Location that ends the way
		// the request did.
		target := mirror + refsPath + "?" + request.URL.RawQuery
		http.Redirect(writer, request, target, http.StatusFound)
	}
}
