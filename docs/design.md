# Design

## Why mail

nixpkgs gets a few hundred pull requests a day and its history lives behind
GitHub's search, which cannot answer "every patch that ever touched this
file" or "everything this reviewer said about `finalAttrs`". The kernel
solved the same problem for mail with public-inbox: store every message in
git, index it with Xapian, and serve it in formats mail tools understand.
A pull request already is a patch series with replies. nixlore writes it
down as one.

## The pipeline

Three steps, each restartable on its own.

`nixlore fetch` asks GitHub's GraphQL API for a thread and stores the raw
answer in the spool, one JSON file per thread. Fetching is the slow and
rate-limited step, so nothing derived is stored: a change to the conversion
never needs a second fetch. A watermark records the newest `updatedAt` seen,
and a sync asks only for threads updated since.

`nixlore mail` decodes a stored thread and writes its messages to a Maildir.
Patches come from `git format-patch` against a clone of nixpkgs that has
fetched `refs/pull/N/head`.

`import-maildir.perl` feeds the Maildir to public-inbox in process, in file
name order, which is chronological. public-inbox drops a message it already
holds, so an import can be repeated.

## Message-IDs

Every Message-ID is computed from the GitHub object it stands for:

| Object              | Message-ID                             |
| ------------------- | -------------------------------------- |
| thread              | `<N@nixpkgs.nixlore.dev>`              |
| commit              | `<N.patch.<12 hex of the commit>@...>` |
| comment             | `<N.c<comment id>@...>`                |
| review              | `<N.r<review id>@...>`                 |
| comment on the diff | `<N.rc<comment id>@...>`               |
| merge, close        | `<N.<event>.<unix time>@...>`          |

Two properties follow. Conversion is idempotent, and a Message-ID can be
parsed back into the thing on GitHub, which is what a write path needs to
know where a reply belongs.

The domain is part of every ID. Changing it after a public import orphans
every link anyone saved, so it has to be settled before the first one.

## The site

public-inbox's own pages are built for mail: a thread is a tree of
subjects, a body is preformatted text, and nothing knows that a pull
request was merged. `nixlore serve` sits in front and renders three pages
of its own.

A thread page comes from the stored JSON, so it can show the state, the
labels and GitHub's own rendering of each body. The patches on the page come
from the thread's mbox at public-inbox, not from git: the page shows what
a clone of the archive holds, and the server needs no clone of nixpkgs.

Search is public-inbox's. The site asks for the Atom feed of a query,
groups the hits by thread and adds what it knows about each thread.

Everything a program reads is passed through untouched: `/raw`, `t.mbox.gz`,
Atom feeds, `git clone` of the epochs. The address public-inbox gives
a message (`/nixpkgs/<message id>/`) redirects to the message on its
thread's page, so links from mail clients land somewhere readable.

The pages contain HTML that GitHub rendered from text anyone can type. The
site sends a Content-Security-Policy that allows no script at all, and
ships none of its own.

## Addresses and privacy

By default every message is from `login@users.noreply.github.com`. Patch
messages are the exception: they carry the author address of the commit,
which is already public in nixpkgs' git history.

GitHub's API pairs a commit's author address with the account that owns it.
`nixlore mail -real-addresses` uses that pairing to write an account's
comments from the address of its commits, skipping noreply addresses, with
a per-login opt-out file. The switch is off unless the operator turns it on.
public-inbox obfuscates addresses in its HTML either way.

Edits and deletions on GitHub are not propagated yet. A message, once
archived, stays as it was. An archive that ignores deletions is a real
privacy cost and needs an answer (`public-inbox-purge` exists for this)
before the archive covers all of history.

## Large patches

A patch over 256 KiB keeps its commit message, its diffstat and one
`diff --git` header per file, and loses its hunks. The message ends with a
link to the full patch on GitHub. `dfn:` search still finds the patch by
any file it touches. lore does the same in spirit: vger rejects oversized
mail, and tree-wide series are posted as a cover letter plus a git URL.

## Writing back

The archive takes no mail. A reply travels the other way: `nixlore
sendmail` stands in for `sendmail` in mutt or `git send-email`, on the
writer's own machine. The command reads `In-Reply-To`, parses the
Message-ID back into the GitHub object, and posts with the writer's own
token.

| Reply                      | On GitHub                            |
| -------------------------- | ------------------------------------ |
| anywhere in a thread       | comment on the issue or pull request |
| to a comment on the diff   | reply in that review thread          |
| with a `Reviewed-by:` line | approving review                     |

The signature is dropped and quoted lines stay, since `>` is a quote in
Markdown too. The comment shows up in the archive with the next sync, as
written by the account that owns the token. No server ever holds anyone's
credentials. GitHub's API only accepts a reply to the first comment of
a review thread, so a reply to a later one is refused with GitHub's error.

Server-side reply-by-mail, where a mail sent to the list address becomes a
comment, is not built and may not be worth building. The server would need
inbound SMTP with DKIM and DMARC checks to know who sent a message, a
GitHub token per sender obtained through OAuth, and approval of the OAuth
app by the NixOS organization before a token could comment there. Posting
as a bot on behalf of a sender avoids the tokens and loses the attribution
a review exists for.

## Open

- Backfill. All of nixpkgs is about 600,000 threads. One thread takes about
  0.6 s to fetch sequentially, which is four days. The fetch needs
  concurrency within GitHub's point budget, or a bulk export from
  Maintainer Mode, which already archives every thread in the same shape.
- Pagination. Comments are paged. Commits, reviews and timeline events past
  the first hundred are left out with a warning.
- Force pushes. A pull request is archived at its current head. Earlier
  versions of a series could become `[PATCH v2]` threads.
- Labels are stored and shown but not searchable. public-inbox can index
  an extra header, which is how `login:` works.
