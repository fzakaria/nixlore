package mail

import (
	"strconv"
	"strings"
	"time"
)

// The Message-ID of every message is made from the GitHub object it stands
// for, so the same object always gets the same ID and an ID reads back as
// its object:
//
//	<4242@nixpkgs.nixlore.dev>                    the issue or pull request
//	<4242.patch.0123456789ab@nixpkgs.nixlore.dev> one commit of the pull request
//	<4242.c900@nixpkgs.nixlore.dev>               a comment on the thread
//	<4242.r700@nixpkgs.nixlore.dev>               a review
//	<4242.rc800@nixpkgs.nixlore.dev>              a comment on the diff
//	<4242.merged.1796810400@nixpkgs.nixlore.dev>  a merge, close or reopen
const (
	// idSeparator sits between the parts of a Message-ID's local part.
	idSeparator = "."

	// patchLabel marks the Message-ID of a commit.
	patchLabel = "patch"

	// The prefixes that mark a comment, a review and a review comment.
	// reviewCommentPrefix starts with reviewPrefix, so it is tried first.
	commentPrefix       = "c"
	reviewPrefix        = "r"
	reviewCommentPrefix = "rc"

	// oidLength is how much of a commit's ID goes into a Message-ID.
	// Twelve hex digits is what the kernel uses for a Fixes: tag.
	oidLength = 12

	// decimal is the base of the numbers in a Message-ID.
	decimal = 10

	// int64Bits is the size of a GitHub database ID.
	int64Bits = 64
)

// RefKind is the kind of GitHub object a Message-ID stands for.
type RefKind int

const (
	RefThread RefKind = iota
	RefPatch
	RefComment
	RefReview
	RefReviewComment
	RefEvent
)

// Ref is the GitHub object a Message-ID stands for.
type Ref struct {
	// Number is the issue or pull request the object belongs to.
	Number int
	Kind   RefKind

	// ID is GitHub's database ID of a comment, review or review comment.
	ID int64

	// OID is the abbreviated commit ID of a patch.
	OID string
}

// messageID builds a Message-ID of the list from the parts of its local
// part.
func (l List) messageID(parts ...string) string {
	return "<" + strings.Join(parts, idSeparator) + "@" + l.ID() + ">"
}

// ThreadID is the Message-ID of the issue or pull request itself.
func (l List) ThreadID(number int) string {
	return l.messageID(strconv.Itoa(number))
}

// PatchID is the Message-ID of one commit of a pull request.
func (l List) PatchID(number int, oid string) string {
	if len(oid) > oidLength {
		oid = oid[:oidLength]
	}
	return l.messageID(strconv.Itoa(number), patchLabel, oid)
}

// objectID is the Message-ID of a comment, review or review comment.
func (l List) objectID(number int, prefix string, id int64) string {
	return l.messageID(strconv.Itoa(number), prefix+strconv.FormatInt(id, decimal))
}

// CommentID is the Message-ID of a comment on the thread.
func (l List) CommentID(number int, id int64) string {
	return l.objectID(number, commentPrefix, id)
}

// ReviewID is the Message-ID of a review's verdict and summary.
func (l List) ReviewID(number int, id int64) string {
	return l.objectID(number, reviewPrefix, id)
}

// ReviewCommentID is the Message-ID of a comment on the diff.
func (l List) ReviewCommentID(number int, id int64) string {
	return l.objectID(number, reviewCommentPrefix, id)
}

// EventID is the Message-ID of a merge, close or reopen.
func (l List) EventID(number int, kind string, at time.Time) string {
	return l.messageID(strconv.Itoa(number), kind, unix(at))
}

// unix formats an instant as seconds since the epoch.
func unix(at time.Time) string {
	return strconv.FormatInt(at.Unix(), decimal)
}

// ParseID reads a Message-ID of the list back into the object it stands
// for. It reports false for a Message-ID the list did not mint.
func (l List) ParseID(id string) (Ref, bool) {
	// The ID has to be in angle brackets and on this list's host.
	inner, ok := strings.CutPrefix(strings.TrimSpace(id), "<")
	if !ok {
		return Ref{}, false
	}
	local, ok := strings.CutSuffix(inner, "@"+l.ID()+">")
	if !ok {
		return Ref{}, false
	}

	// The first part is always the number of the thread.
	parts := strings.Split(local, idSeparator)
	number, err := strconv.Atoi(parts[0])
	if err != nil || number <= 0 {
		return Ref{}, false
	}
	ref := Ref{Number: number}

	switch len(parts) {
	case 1:
		ref.Kind = RefThread
		return ref, true
	case 2:
		return parseObject(ref, parts[1])
	case 3:
		// A patch names its commit. Anything else with three parts is
		// an event, whose kind and time the caller has no use for.
		if parts[1] == patchLabel {
			ref.Kind = RefPatch
			ref.OID = parts[2]
			return ref, true
		}
		if _, err := strconv.ParseInt(parts[2], decimal, int64Bits); err != nil {
			return Ref{}, false
		}
		ref.Kind = RefEvent
		return ref, true
	default:
		return Ref{}, false
	}
}

// parseObject reads the "c900", "r700" or "rc800" part of a Message-ID
// into the ref.
func parseObject(ref Ref, part string) (Ref, bool) {
	kinds := []struct {
		prefix string
		kind   RefKind
	}{
		{reviewCommentPrefix, RefReviewComment},
		{reviewPrefix, RefReview},
		{commentPrefix, RefComment},
	}
	for _, candidate := range kinds {
		digits, ok := strings.CutPrefix(part, candidate.prefix)
		if !ok {
			continue
		}
		id, err := strconv.ParseInt(digits, decimal, int64Bits)
		if err != nil {
			continue
		}
		ref.Kind = candidate.kind
		ref.ID = id
		return ref, true
	}
	return Ref{}, false
}
