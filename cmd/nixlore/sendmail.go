package main

import (
	"context"
	"fmt"
	"os"

	"github.com/fzakaria/nixlore/internal/mail"
	"github.com/fzakaria/nixlore/internal/reply"
)

// A mail client calls its sendmail with flags of its own (-oi, -t, -f and
// the recipients), so "nixlore sendmail" reads none of its arguments and
// takes its settings from the environment.
const (
	// repositoryVariable names the repository replies are posted to.
	repositoryVariable = "NIXLORE_REPO"

	// domainVariable names the host of the list.
	domainVariable = "NIXLORE_DOMAIN"

	// dryRunVariable, when set to anything, prints what would be posted
	// and posts nothing.
	dryRunVariable = "NIXLORE_DRY_RUN"

	// apiVariable overrides the address of GitHub's REST API.
	apiVariable = "NIXLORE_GITHUB_API"

	sendmailUsage = `usage: nixlore sendmail [arguments of sendmail, all ignored] < mail

Stands in for sendmail in a mail client. Reads one mail from stdin, which
must reply to a message of the archive, and posts the mail's text to
GitHub with the token in $%s:

  a reply anywhere in a thread        a comment on the issue or pull request
  a reply to a comment on the diff    a reply in that review thread
  a reply with a Reviewed-by: line    an approving review

  mutt:            set sendmail = "nixlore sendmail"
  git send-email:  git send-email --sendmail-cmd="nixlore sendmail" ...

environment:
  $%s   the token to post with
  $%s   the repository, as owner/name (default %s)
  $%s the host of the list (default %s)
  $%s set to anything: print what would be posted, post nothing
`
)

// helpArgument asks for the usage. No sendmail has such a flag, so a mail
// client never sends it.
const helpArgument = "--help"

// environment returns the value of a variable, or a fallback when the
// variable is empty.
func environment(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

// runSendmail is "nixlore sendmail": one mail from stdin becomes one
// comment or review on GitHub.
func runSendmail(args []string) error {
	if len(args) == 1 && args[0] == helpArgument {
		fmt.Fprintf(os.Stderr, sendmailUsage, tokenVariable, tokenVariable, repositoryVariable, defaultRepository, domainVariable, defaultDomain, dryRunVariable)
		return nil
	}

	// Where the reply goes.
	repo, err := parseRepository(environment(repositoryVariable, defaultRepository))
	if err != nil {
		return err
	}
	list := mail.List{Name: repo.Name, Domain: environment(domainVariable, defaultDomain)}

	action, err := reply.Parse(list, os.Stdin)
	if err != nil {
		return err
	}
	poster := reply.Poster{
		Endpoint: os.Getenv(apiVariable),
		Token:    os.Getenv(tokenVariable),
		Owner:    repo.Owner,
		Repo:     repo.Name,
	}
	target := fmt.Sprintf("%s/%s#%d", repo.Owner, repo.Name, action.Number)

	// A dry run shows the request and makes none.
	if os.Getenv(dryRunVariable) != "" {
		fmt.Fprintf(os.Stderr, "nixlore: would post %s on %s (POST %s):\n\n%s\n", action.Kind, target, poster.Path(action), action.Body)
		return nil
	}
	if poster.Token == "" {
		return fmt.Errorf("$%s is not set", tokenVariable)
	}

	created, err := poster.Post(context.Background(), action)
	if err != nil {
		return fmt.Errorf("post %s on %s: %w", action.Kind, target, err)
	}
	fmt.Fprintf(os.Stderr, "nixlore: posted %s on %s: %s\n", action.Kind, target, created)
	return nil
}
