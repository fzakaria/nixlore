// Package reply turns a mail written in reply to a message of the archive
// into the comment or review the mail would be on GitHub, and posts it
// with the writer's own token.
//
// The archive cannot take mail. A reply goes the other way round: the
// writer's mail client hands the reply to "nixlore sendmail" in place of
// a mail server, GitHub gets a comment, and the comment reaches the
// archive with the next sync like any other.
package reply

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net/http"
	netmail "net/mail"
	"strconv"
	"strings"
	"time"

	"github.com/fzakaria/nixlore/internal/mail"
)

// Kind is what a reply becomes on GitHub.
type Kind int

const (
	// Comment is a comment on the issue or pull request.
	Comment Kind = iota

	// ReviewReply is a reply in the review thread of a comment on the
	// diff.
	ReviewReply

	// Approve is an approving review of the pull request.
	Approve
)

// String names the kind for a person, with its article.
func (k Kind) String() string {
	switch k {
	case ReviewReply:
		return "a reply to a comment on the diff"
	case Approve:
		return "an approving review"
	default:
		return "a comment"
	}
}

const (
	// DefaultEndpoint is GitHub's REST API.
	DefaultEndpoint = "https://api.github.com"

	// userAgent names the client to GitHub, which rejects a request
	// without one.
	userAgent = "nixlore"

	// acceptHeader and apiVersion are what GitHub asks a REST client
	// to send.
	acceptHeader     = "application/vnd.github+json"
	apiVersionHeader = "X-GitHub-Api-Version"
	apiVersion       = "2022-11-28"

	// approveEvent is the review event of an approval.
	approveEvent = "APPROVE"

	// postTimeout bounds one request to GitHub.
	postTimeout = 30 * time.Second

	// errorBodyLimit bounds how much of a refusal is read.
	errorBodyLimit = 64 * 1024

	// reasonSeparator goes between the reasons of one refusal.
	reasonSeparator = "; "

	// signatureSeparator is the line a mail client puts before the
	// signature.
	signatureSeparator = "-- "

	// reviewedByTrailer starts the line that makes a reply an approval.
	// The converter writes the same trailer for an approval on GitHub.
	reviewedByTrailer = "reviewed-by:"

	// plainMediaType is the only kind of body a reply may have.
	plainMediaType = "text/plain"

	// The transfer encodings a mail client may give a text body.
	encodingQuotedPrintable = "quoted-printable"
	encodingBase64          = "base64"
)

// Action is what a reply becomes on GitHub.
type Action struct {
	Kind Kind

	// Number is the issue or pull request.
	Number int

	// InReplyTo is the comment on the diff a ReviewReply answers.
	InReplyTo int64

	// Body is the Markdown to post.
	Body string
}

// Parse reads a mail and works out what the mail is on GitHub. The mail
// must reply to a message of the list: the Message-ID it replies to says
// which thread, and which comment on the diff, the reply belongs to.
func Parse(list mail.List, raw io.Reader) (Action, error) {
	message, err := netmail.ReadMessage(raw)
	if err != nil {
		return Action{}, fmt.Errorf("read the mail: %w", err)
	}

	// The message the mail replies to names the place on GitHub.
	parent := strings.TrimSpace(message.Header.Get("In-Reply-To"))
	if parent == "" {
		return Action{}, errors.New("the mail replies to nothing; only replies to messages of the archive can be posted")
	}
	ref, ours := list.ParseID(parent)
	if !ours {
		return Action{}, fmt.Errorf("the mail replies to %s, which is not a message of %s", parent, list.Address())
	}

	text, err := plainText(message)
	if err != nil {
		return Action{}, err
	}
	text, approves := cutTrailer(cutSignature(text))
	text = strings.TrimSpace(text)

	// A Reviewed-by trailer makes the reply an approval, wherever in the
	// thread the reply was written.
	action := Action{Number: ref.Number, Body: text}
	switch {
	case approves:
		action.Kind = Approve
	case ref.Kind == mail.RefReviewComment:
		action.Kind = ReviewReply
		action.InReplyTo = ref.ID
	default:
		action.Kind = Comment
	}
	if action.Body == "" && action.Kind != Approve {
		return Action{}, errors.New("the mail has no text to post")
	}
	return action, nil
}

// plainText returns the text of a mail whose body is plain text, decoded
// from its transfer encoding.
func plainText(message *netmail.Message) (string, error) {
	// A mail without a content type is plain text.
	if contentType := message.Header.Get("Content-Type"); contentType != "" {
		mediaType, _, err := mime.ParseMediaType(contentType)
		if err != nil || mediaType != plainMediaType {
			return "", fmt.Errorf("the mail is %q; only %s can be posted", contentType, plainMediaType)
		}
	}

	body := message.Body
	switch strings.ToLower(strings.TrimSpace(message.Header.Get("Content-Transfer-Encoding"))) {
	case encodingQuotedPrintable:
		body = quotedprintable.NewReader(body)
	case encodingBase64:
		body = base64.NewDecoder(base64.StdEncoding, body)
	}
	text, err := io.ReadAll(body)
	if err != nil {
		return "", fmt.Errorf("decode the mail: %w", err)
	}
	return strings.ReplaceAll(string(text), "\r\n", "\n"), nil
}

// cutSignature drops the signature of a mail: the separator line and
// everything after.
func cutSignature(text string) string {
	if strings.HasPrefix(text, signatureSeparator+"\n") {
		return ""
	}
	before, _, _ := strings.Cut(text, "\n"+signatureSeparator+"\n")
	return before
}

// cutTrailer drops every Reviewed-by line of a text and says whether
// there was one.
func cutTrailer(text string) (string, bool) {
	var kept []string
	found := false
	for line := range strings.SplitSeq(text, "\n") {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), reviewedByTrailer) {
			found = true
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n"), found
}

// Poster posts actions to a repository on GitHub.
type Poster struct {
	// Endpoint is the URL of the REST API. Empty means DefaultEndpoint.
	Endpoint string

	// Token is the token of whoever wrote the reply.
	Token string

	// Owner and Repo name the repository.
	Owner string
	Repo  string

	// HTTP makes the requests. Nil means a client with postTimeout.
	HTTP *http.Client
}

// Path returns the path of the REST API an action is posted to.
func (p Poster) Path(action Action) string {
	repository := "/repos/" + p.Owner + "/" + p.Repo
	number := strconv.Itoa(action.Number)
	switch action.Kind {
	case ReviewReply:
		return repository + "/pulls/" + number + "/comments/" + strconv.FormatInt(action.InReplyTo, 10) + "/replies"
	case Approve:
		return repository + "/pulls/" + number + "/reviews"
	default:
		return repository + "/issues/" + number + "/comments"
	}
}

// Post posts an action and returns the address of what GitHub created.
func (p Poster) Post(ctx context.Context, action Action) (string, error) {
	// An approval names its event. A comment is only its body.
	payload := map[string]string{"body": action.Body}
	if action.Kind == Approve {
		payload["event"] = approveEvent
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}

	endpoint := p.Endpoint
	if endpoint == "" {
		endpoint = DefaultEndpoint
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+p.Path(action), bytes.NewReader(encoded))
	if err != nil {
		return "", err
	}
	request.Header.Set("Authorization", "Bearer "+p.Token)
	request.Header.Set("Accept", acceptHeader)
	request.Header.Set(apiVersionHeader, apiVersion)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", userAgent)

	client := p.HTTP
	if client == nil {
		client = &http.Client{Timeout: postTimeout}
	}
	response, err := client.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(response.Body, errorBodyLimit))
	if err != nil {
		return "", err
	}

	isSuccess := response.StatusCode >= http.StatusOK && response.StatusCode < http.StatusMultipleChoices
	if !isSuccess {
		return "", fmt.Errorf("GitHub answered %s: %s", response.Status, refusal(response.StatusCode, answer))
	}

	// What GitHub created has an address a person can open.
	var created struct {
		HTMLURL string `json:"html_url"`
	}
	_ = json.Unmarshal(answer, &created)
	return created.HTMLURL, nil
}

// refusal words why GitHub refused a request, from the answer to the
// request. GitHub gives a message and, for a request it understood and
// would not carry out, a list of reasons. The message of such an answer
// often only repeats the status, and is then left out.
func refusal(status int, answer []byte) string {
	var decoded struct {
		Message string            `json:"message"`
		Errors  []json.RawMessage `json:"errors"`
	}
	_ = json.Unmarshal(answer, &decoded)

	var reasons []string
	for _, raw := range decoded.Errors {
		if reason := refusalReason(raw); reason != "" {
			reasons = append(reasons, reason)
		}
	}
	if len(reasons) == 0 {
		return decoded.Message
	}

	listed := strings.Join(reasons, reasonSeparator)
	if decoded.Message == "" || decoded.Message == http.StatusText(status) {
		return listed
	}
	return decoded.Message + ": " + listed
}

// refusalReason words one reason of a refusal. GitHub writes a reason as
// a text, or as an object that names what was wrong with which field of
// which resource, with or without a message of its own.
func refusalReason(raw json.RawMessage) string {
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text
	}

	var detail struct {
		Resource string `json:"resource"`
		Field    string `json:"field"`
		Code     string `json:"code"`
		Message  string `json:"message"`
	}
	if err := json.Unmarshal(raw, &detail); err != nil {
		return ""
	}
	if detail.Message != "" {
		return detail.Message
	}
	return strings.Join(strings.Fields(detail.Resource+" "+detail.Field+" "+detail.Code), " ")
}
