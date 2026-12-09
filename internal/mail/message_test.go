package mail

import (
	"bytes"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRender checks the exact bytes of a rendered reply: the order of the
// headers, the threading headers, and the body. A fixed order matters
// because public-inbox drops a message only when its bytes repeat. The
// test renders one message and compares it with the expected text.
func TestRender(t *testing.T) {
	message := Message{
		ID:         "<4242.c900@nixpkgs.nixlore.dev>",
		InReplyTo:  "<4242@nixpkgs.nixlore.dev>",
		References: []string{"<4242@nixpkgs.nixlore.dev>"},
		From:       Address{Name: "bob", Addr: "bob@users.noreply.github.com"},
		Login:      "bob",
		Subject:    "Re: [PATCH 0/2] hello: 2.12 -> 2.13",
		Date:       at(5),
		URL:        "https://github.com/NixOS/nixpkgs/pull/4242#issuecomment-900",
		Body:       "Builds for me.\n",
	}
	want := strings.Join([]string{
		`From: "bob" <bob@users.noreply.github.com>`,
		"To: nixpkgs@nixlore.dev",
		"Subject: Re: [PATCH 0/2] hello: 2.12 -> 2.13",
		"Date: Wed, 09 Dec 2026 10:05:00 +0000",
		"Message-ID: <4242.c900@nixpkgs.nixlore.dev>",
		"In-Reply-To: <4242@nixpkgs.nixlore.dev>",
		"References: <4242@nixpkgs.nixlore.dev>",
		"List-Id: <nixpkgs.nixlore.dev>",
		"X-GitHub-URL: https://github.com/NixOS/nixpkgs/pull/4242#issuecomment-900",
		"X-GitHub-Login: bob",
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=UTF-8",
		"Content-Transfer-Encoding: 8bit",
		"",
		"Builds for me.",
		"",
	}, "\n")

	got := string(message.Render(testList))
	if got != want {
		t.Errorf("rendered message:\n%s\nwant:\n%s", got, want)
	}
}

// TestRenderNonASCII checks that a subject and a sender's name outside
// ASCII survive a round trip through a mail parser, and that a subject
// cannot smuggle in a second header. It renders a message and parses it
// back with net/mail.
func TestRenderNonASCII(t *testing.T) {
	message := Message{
		ID:      "<1@nixpkgs.nixlore.dev>",
		From:    Address{Name: "Zoë Müller", Addr: "zoe@example.org"},
		Subject: "café: init at 1.0\r\nX-Injected: yes",
		Date:    at(0),
		Body:    "naïve\n",
	}

	parsed, err := mail.ReadMessage(bytes.NewReader(message.Render(testList)))
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Header.Get("X-Injected") != "" {
		t.Error("a newline in the subject became a header")
	}

	// The parser decodes the encoded words back to the original text.
	from, err := parsed.Header.AddressList("From")
	if err != nil {
		t.Fatal(err)
	}
	if from[0].Name != "Zoë Müller" {
		t.Errorf("from name = %q", from[0].Name)
	}
	decoder := decodeHeader(parsed.Header.Get("Subject"))
	if decoder != "café: init at 1.0 X-Injected: yes" {
		t.Errorf("subject = %q", decoder)
	}
}

// TestMaildirDeliver checks that a delivered message lands in new/ under a
// name made from its date and its Message-ID, so that names sort in the
// order of the dates, and that delivering it again replaces the file. It
// delivers into a temporary directory and lists new/.
func TestMaildirDeliver(t *testing.T) {
	dir := t.TempDir()
	maildir, err := OpenMaildir(dir)
	if err != nil {
		t.Fatal(err)
	}
	message := Message{ID: "<4242.c900@nixpkgs.nixlore.dev>", Date: at(0), Body: "one\n"}

	// The same Message-ID is delivered twice, the second time with a new body.
	if err := maildir.Deliver(message, testList); err != nil {
		t.Fatal(err)
	}
	message.Body = "two\n"
	if err := maildir.Deliver(message, testList); err != nil {
		t.Fatal(err)
	}

	entries, err := os.ReadDir(filepath.Join(dir, "new"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("new/ holds %d files, want 1", len(entries))
	}
	if entries[0].Name() != unix(at(0))+".4242.c900@nixpkgs.nixlore.dev" {
		t.Errorf("file name = %q", entries[0].Name())
	}
	content, err := os.ReadFile(filepath.Join(dir, "new", entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(content), "\n\ntwo\n") {
		t.Errorf("file does not hold the second delivery: %q", content)
	}

	// Nothing is left behind in tmp/.
	leftovers, err := os.ReadDir(filepath.Join(dir, "tmp"))
	if err != nil {
		t.Fatal(err)
	}
	if len(leftovers) != 0 {
		t.Errorf("tmp/ holds %d files", len(leftovers))
	}
}
