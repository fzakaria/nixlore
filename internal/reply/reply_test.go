package reply

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fzakaria/nixlore/internal/mail"
)

// list is the list the replies under test are written to.
var list = mail.List{Name: "nixpkgs", Domain: "nixlore.dev"}

// message builds a reply to a Message-ID of the list with a body.
func message(inReplyTo, body string) string {
	return "From: Alice <alice@example.org>\n" +
		"To: nixpkgs@nixlore.dev\n" +
		"Subject: Re: [PATCH 0/2] hello: 2.12 -> 2.13\n" +
		"In-Reply-To: " + inReplyTo + "\n" +
		"Content-Type: text/plain; charset=UTF-8\n" +
		"\n" + body
}

// TestParse checks what each kind of reply becomes: a reply to anything on
// the thread is a comment, a reply to a comment on the diff joins that
// review thread, and a reply that ends in a Reviewed-by trailer is an
// approval without the trailer, which may be all the reply says. It
// parses one mail per case.
func TestParse(t *testing.T) {
	cases := []struct {
		name      string
		inReplyTo string
		body      string
		want      Action
	}{
		{
			name:      "reply to the cover letter",
			inReplyTo: "<4242@nixpkgs.nixlore.dev>",
			body:      "Looks fine to me.\n",
			want:      Action{Kind: Comment, Number: 4242, Body: "Looks fine to me."},
		},
		{
			name:      "reply to a comment",
			inReplyTo: "<4242.c4900000001@nixpkgs.nixlore.dev>",
			body:      "> Builds for me.\n\nSame here.\n",
			want:      Action{Kind: Comment, Number: 4242, Body: "> Builds for me.\n\nSame here."},
		},
		{
			name:      "reply to a patch",
			inReplyTo: "<4242.patch.111111111111@nixpkgs.nixlore.dev>",
			body:      "Why the new file?\n",
			want:      Action{Kind: Comment, Number: 4242, Body: "Why the new file?"},
		},
		{
			name:      "reply to a comment on the diff",
			inReplyTo: "<4242.rc800@nixpkgs.nixlore.dev>",
			body:      "Because overrideAttrs is enough here.\n",
			want:      Action{Kind: ReviewReply, Number: 4242, InReplyTo: 800, Body: "Because overrideAttrs is enough here."},
		},
		{
			name:      "approval",
			inReplyTo: "<4242@nixpkgs.nixlore.dev>",
			body:      "Tested on aarch64-linux.\n\nReviewed-by: Alice <alice@example.org>\n",
			want:      Action{Kind: Approve, Number: 4242, Body: "Tested on aarch64-linux."},
		},
		{
			name:      "approval with nothing else",
			inReplyTo: "<4242.patch.111111111111@nixpkgs.nixlore.dev>",
			body:      "Reviewed-by: Alice <alice@example.org>\n",
			want:      Action{Kind: Approve, Number: 4242},
		},
		{
			name:      "signature",
			inReplyTo: "<4242@nixpkgs.nixlore.dev>",
			body:      "Thanks.\n-- \nAlice\nSent from my terminal\n",
			want:      Action{Kind: Comment, Number: 4242, Body: "Thanks."},
		},
	}
	for _, test := range cases {
		got, err := Parse(list, strings.NewReader(message(test.inReplyTo, test.body)))
		if err != nil {
			t.Errorf("%s: %v", test.name, err)
			continue
		}
		if got != test.want {
			t.Errorf("%s: got %+v, want %+v", test.name, got, test.want)
		}
	}
}

// TestParseEncoded checks that a body a mail client encoded is decoded
// before it is posted. It parses a quoted-printable reply.
func TestParseEncoded(t *testing.T) {
	raw := "In-Reply-To: <4242@nixpkgs.nixlore.dev>\n" +
		"Content-Type: text/plain; charset=UTF-8\n" +
		"Content-Transfer-Encoding: quoted-printable\n" +
		"\n" +
		"na=C3=AFve =3D fine\n"
	got, err := Parse(list, strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if got.Body != "naïve = fine" {
		t.Errorf("body = %q", got.Body)
	}
}

// TestParseRefuses checks the mails that must not become anything on
// GitHub: one that replies to nothing, one that replies to a message of
// another list, one with no text, and one that is not plain text.
func TestParseRefuses(t *testing.T) {
	cases := map[string]string{
		"new thread": "Subject: hello\n\nA new thread.\n",
		"other list": message("<20260101.1234@lists.example.org>", "Hello.\n"),
		"empty body": message("<4242@nixpkgs.nixlore.dev>", "\n-- \nAlice\n"),
		"not plain":  "In-Reply-To: <4242@nixpkgs.nixlore.dev>\nContent-Type: text/html\n\n<p>Hi</p>\n",
	}
	for name, raw := range cases {
		if got, err := Parse(list, strings.NewReader(raw)); err == nil {
			t.Errorf("%s: parsed as %+v, want an error", name, got)
		}
	}
}

// recorded is one request the stand-in for GitHub's API got.
type recorded struct {
	Method        string
	Path          string
	Authorization string
	Body          map[string]any
}

// TestPost checks the request each action makes: its path, its JSON body
// and the token. A stand-in for GitHub's REST API records the requests and
// answers with the address of what was created.
func TestPost(t *testing.T) {
	var requests []recorded
	api := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		raw, _ := io.ReadAll(request.Body)
		entry := recorded{Method: request.Method, Path: request.URL.Path, Authorization: request.Header.Get("Authorization")}
		_ = json.Unmarshal(raw, &entry.Body)
		requests = append(requests, entry)
		writer.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(writer, `{"html_url": "https://github.com/NixOS/nixpkgs/pull/4242#created"}`)
	}))
	defer api.Close()
	poster := Poster{Endpoint: api.URL, Token: "secret", Owner: "NixOS", Repo: "nixpkgs"}

	cases := []struct {
		action Action
		path   string
		body   map[string]any
	}{
		{
			action: Action{Kind: Comment, Number: 4242, Body: "Hello."},
			path:   "/repos/NixOS/nixpkgs/issues/4242/comments",
			body:   map[string]any{"body": "Hello."},
		},
		{
			action: Action{Kind: ReviewReply, Number: 4242, InReplyTo: 800, Body: "Because."},
			path:   "/repos/NixOS/nixpkgs/pulls/4242/comments/800/replies",
			body:   map[string]any{"body": "Because."},
		},
		{
			action: Action{Kind: Approve, Number: 4242, Body: "Tested."},
			path:   "/repos/NixOS/nixpkgs/pulls/4242/reviews",
			body:   map[string]any{"body": "Tested.", "event": "APPROVE"},
		},
	}
	for index, test := range cases {
		created, err := poster.Post(context.Background(), test.action)
		if err != nil {
			t.Fatalf("%s: %v", test.path, err)
		}
		if !strings.HasSuffix(created, "#created") {
			t.Errorf("%s: created = %q", test.path, created)
		}

		got := requests[index]
		if got.Method != http.MethodPost || got.Path != test.path || got.Authorization != "Bearer secret" {
			t.Errorf("request = %s %s with %q", got.Method, got.Path, got.Authorization)
		}
		if len(got.Body) != len(test.body) {
			t.Errorf("%s: body = %v", test.path, got.Body)
		}
		for key, value := range test.body {
			if got.Body[key] != value {
				t.Errorf("%s: body[%s] = %v, want %v", test.path, key, got.Body[key], value)
			}
		}
	}
}

// TestPostFailure checks that GitHub's refusal comes back as an error
// that carries GitHub's message. The stand-in answers 403.
func TestPostFailure(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(writer, `{"message": "Resource not accessible by personal access token"}`)
	}))
	defer api.Close()
	poster := Poster{Endpoint: api.URL, Token: "secret", Owner: "NixOS", Repo: "nixpkgs"}

	_, err := poster.Post(context.Background(), Action{Kind: Comment, Number: 4242, Body: "Hello."})
	if err == nil || !strings.Contains(err.Error(), "not accessible") {
		t.Errorf("err = %v", err)
	}
}

// TestPostFailureReasons checks that the reasons GitHub lists for a
// refusal reach the error, since the message of such a refusal only
// repeats the status. The stand-in answers 422 the two ways GitHub does:
// with the reasons as texts, which is how GitHub refuses an approval of
// one's own pull request, and with the reasons as objects.
func TestPostFailureReasons(t *testing.T) {
	cases := map[string]string{
		`{"message": "Unprocessable Entity", "errors": ["Review Can not approve your own pull request"]}`: "GitHub answered 422 Unprocessable Entity: Review Can not approve your own pull request",
		`{"message": "Validation Failed", "errors": [{"resource": "PullRequestReviewComment", "code": "invalid", "field": "in_reply_to", "message": "in_reply_to is not a comment of this pull request"}, {"resource": "Issue", "code": "missing_field", "field": "body"}]}`: "GitHub answered 422 Unprocessable Entity: Validation Failed: in_reply_to is not a comment of this pull request; Issue body missing_field",
	}
	for answer, wanted := range cases {
		api := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			writer.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = io.WriteString(writer, answer)
		}))
		poster := Poster{Endpoint: api.URL, Token: "secret", Owner: "NixOS", Repo: "nixpkgs"}

		_, err := poster.Post(context.Background(), Action{Kind: Approve, Number: 4242})
		if err == nil || err.Error() != wanted {
			t.Errorf("err = %v, want %s", err, wanted)
		}
		api.Close()
	}
}
