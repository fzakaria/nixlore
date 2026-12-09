// Package mail converts a thread into the mail messages a mailing list
// would have carried, and writes them where public-inbox reads them.
//
// The conversion is a pure function of the thread and its patches: the same
// input gives the same bytes. public-inbox skips a message it already holds
// only when the bytes repeat, so that property is what makes a second
// conversion of a thread safe.
package mail

import (
	"mime"
	"net/mail"
	"strings"
	"time"
)

const (
	// dateLayout is the RFC 5322 date format.
	dateLayout = "Mon, 02 Jan 2006 15:04:05 -0700"

	// headerCharset is the charset of an encoded header word.
	headerCharset = "utf-8"

	// noreplyDomain is where GitHub hosts the address of an account that
	// shows no other. Mail sent there goes nowhere.
	noreplyDomain = "users.noreply.github.com"
)

// List names the mailing list the messages belong to.
type List struct {
	// Name is the inbox, such as "nixpkgs".
	Name string

	// Domain is the host the list lives on, such as "nixlore.dev".
	Domain string
}

// Address is the address in the To header of every message.
func (l List) Address() string {
	return l.Name + "@" + l.Domain
}

// ID is the value of the List-Id header, and the right-hand side of every
// Message-ID the list mints.
func (l List) ID() string {
	return l.Name + "." + l.Domain
}

// Address is one person in a From header.
type Address struct {
	Name string
	Addr string
}

// noreply is the address of a GitHub login that shows no real one.
func noreply(login string) Address {
	return Address{Name: login, Addr: login + "@" + noreplyDomain}
}

// String formats the address as a header value, quoting or encoding the
// name as it needs.
func (a Address) String() string {
	formatted := mail.Address{Name: a.Name, Address: a.Addr}
	return formatted.String()
}

// Message is one mail message before it is rendered.
type Message struct {
	// ID, InReplyTo and References hold Message-IDs with their angle
	// brackets.
	ID         string
	InReplyTo  string
	References []string

	From    Address
	Subject string
	Date    time.Time

	// Login is the GitHub account the message is from. The From address
	// stops naming the account once it is a real address, and a search
	// by account needs the name.
	Login string

	// URL is the place on GitHub the message came from.
	URL string

	// Body is plain text that ends in a newline.
	Body string
}

// Render returns the message as RFC 5322 text for the list. The headers
// come in a fixed order, and a header with no value is left out.
func (m Message) Render(list List) []byte {
	var out strings.Builder
	header := func(name, value string) {
		if value == "" {
			return
		}
		out.WriteString(name)
		out.WriteString(": ")
		out.WriteString(value)
		out.WriteString("\n")
	}

	// Who, what and when.
	header("From", m.From.String())
	header("To", list.Address())
	header("Subject", encodeHeader(m.Subject))
	header("Date", m.Date.UTC().Format(dateLayout))

	// Where the message sits in its thread.
	header("Message-ID", m.ID)
	header("In-Reply-To", m.InReplyTo)
	header("References", strings.Join(m.References, " "))

	// Where the message came from.
	header("List-Id", "<"+list.ID()+">")
	header("X-GitHub-URL", m.URL)
	header("X-GitHub-Login", m.Login)

	// The body is always UTF-8 text sent as is.
	header("MIME-Version", "1.0")
	header("Content-Type", "text/plain; charset=UTF-8")
	header("Content-Transfer-Encoding", "8bit")
	out.WriteString("\n")
	out.WriteString(m.Body)
	return []byte(out.String())
}

// encodeHeader makes free text safe as a header value: line breaks become
// spaces, so the text cannot start a header of its own, and words outside
// ASCII are RFC 2047 encoded.
func encodeHeader(value string) string {
	flat := strings.Join(strings.Fields(value), " ")
	return mime.QEncoding.Encode(headerCharset, flat)
}

// decodeHeader reverses encodeHeader's encoding, and returns the value
// unchanged when it does not decode.
func decodeHeader(value string) string {
	decoded, err := new(mime.WordDecoder).DecodeHeader(value)
	if err != nil {
		return value
	}
	return decoded
}
