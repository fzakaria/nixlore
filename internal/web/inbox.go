package web

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	netmail "net/mail"
	"strings"
)

const (
	// mboxLimit bounds how much of a thread's mbox is read, unpacked.
	// A pull request of a hundred patches at their largest is 26 MiB.
	mboxLimit = 64 * 1024 * 1024

	// mboxSeparatorPrefix starts the line that opens every message of
	// an mbox.
	mboxSeparatorPrefix = "From "

	// mboxQuote is what mboxrd puts before a body line that would read
	// as a separator, and before a line that is already quoted so.
	mboxQuote = ">"
)

// archived is one message of a thread, as public-inbox holds it.
type archived struct {
	Subject string

	// Author is the name the message is from.
	Author string
	Body   string
}

// archivedThread asks public-inbox for the mbox of a thread and returns
// the thread's messages by Message-ID. The patches on a thread's page come
// from here, so the page shows what a clone of the archive holds, and the
// site needs no copy of the repository the patches are of.
func (s *Server) archivedThread(ctx context.Context, number int) (map[string]archived, error) {
	target := *s.Upstream
	target.Path = strings.TrimSuffix(target.Path, "/") + s.messagePath(s.List.ThreadID(number), mboxSuffix)

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, err
	}
	response, err := s.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("public-inbox answered %s for the mbox of #%d", response.Status, number)
	}

	unpacked, err := gzip.NewReader(response.Body)
	if err != nil {
		return nil, err
	}
	content, err := io.ReadAll(io.LimitReader(unpacked, mboxLimit))
	if err != nil {
		return nil, err
	}
	return parseMbox(content), nil
}

// parseMbox reads an mbox in the mboxrd format into its messages, by
// Message-ID. A message that cannot be read is left out.
func parseMbox(content []byte) map[string]archived {
	messages := map[string]archived{}

	// A separator line ends the message before it.
	var current bytes.Buffer
	flush := func() {
		defer current.Reset()
		if current.Len() == 0 {
			return
		}
		id, message, ok := parseArchived(current.Bytes())
		if !ok {
			return
		}
		messages[id] = message
	}
	for line := range bytes.Lines(content) {
		if bytes.HasPrefix(line, []byte(mboxSeparatorPrefix)) {
			flush()
			continue
		}

		// A quoted line loses one level of quoting.
		unquoted := bytes.TrimLeft(line, mboxQuote)
		isQuoted := len(unquoted) < len(line) && bytes.HasPrefix(unquoted, []byte(mboxSeparatorPrefix))
		if isQuoted {
			line = line[len(mboxQuote):]
		}
		current.Write(line)
	}
	flush()
	return messages
}

// parseArchived reads one message of an mbox.
func parseArchived(raw []byte) (string, archived, bool) {
	parsed, err := netmail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return "", archived{}, false
	}
	id := strings.TrimSpace(parsed.Header.Get("Message-ID"))
	if id == "" {
		return "", archived{}, false
	}
	body, err := io.ReadAll(parsed.Body)
	if err != nil {
		return "", archived{}, false
	}

	// A subject that does not decode is shown as it was sent.
	message := archived{Subject: parsed.Header.Get("Subject"), Body: string(body)}
	if decoded, err := new(mime.WordDecoder).DecodeHeader(message.Subject); err == nil {
		message.Subject = decoded
	}
	if from, err := parsed.Header.AddressList("From"); err == nil && len(from) > 0 {
		message.Author = from[0].Name
	}
	return id, message, true
}
