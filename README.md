<p align="center">
  <img src="internal/web/static/mark.svg" width="64" height="64" alt="" />
</p>

<h1 align="center">nixlore</h1>

<p align="center">
  <b>The issues and pull requests of nixpkgs as a mailing list.</b>
</p>

<p align="center">
  <a href="#reading-it">Reading it</a> ·
  <a href="#replying">Replying</a> ·
  <a href="#how-github-becomes-mail">How GitHub becomes mail</a> ·
  <a href="#how-it-works">How it works</a> ·
  <a href="#running-it">Running it</a> ·
  <a href="#development">Development</a> ·
  <a href="#prior-art">Prior art</a> ·
  <a href="docs/design.md">Design</a>
</p>

<p align="center">
  <a href="https://nixlore.dev">nixlore.dev</a>
</p>

<p align="center">
  <a href="https://github.com/fzakaria/nixlore/actions/workflows/ci.yml"><img src="https://github.com/fzakaria/nixlore/actions/workflows/ci.yml/badge.svg?branch=main" alt="ci" /></a>
</p>

nixlore converts every issue and pull request of [NixOS/nixpkgs] into mail
and archives the mail with [public-inbox], the software behind
[lore.kernel.org]. A pull request becomes a patch series, a review becomes a
reply, and the archive is a set of git repositories anyone can clone.

That buys what the kernel has had for years: search by the file a patch
touches, threads you can pipe into `git am`, and a copy of the whole
discussion that works on a plane.

## Reading it

In a browser, every thread has a page at `/nixpkgs/<number>` with its state,
its patches and its discussion, linked back to GitHub. The search box takes
public-inbox's query language:

| Query                       | Finds                                      |
| --------------------------- | ------------------------------------------ |
| `dfn:pkgs/by-name/he/hello` | patches that touch a file under that path  |
| `login:r-ryantm`            | messages written by that GitHub account    |
| `s:"init at"`               | messages with those words in their subject |
| `d:2026-12-01..`            | messages since that day                    |

From a terminal, the archive speaks what lore speaks:

```console
# One pull request as an mbox, applied to a checkout of nixpkgs.
$ b4 am -o- https://nixlore.dev/nixpkgs/599895@nixpkgs.nixlore.dev | git am

# A search, kept up to date in a local Maildir.
$ lei q -o ~/mail/hello -O https://nixlore.dev/nixpkgs/ dfn:pkgs/by-name/he/hello

# The whole archive.
$ public-inbox-clone https://nixlore.dev/nixpkgs/
```

Stock public-inbox pages stay reachable under `/lore/`.

### The archive on GitHub

public-inbox cuts the archive into parts of about a gigabyte, and each part
is a git repository. Every part is mirrored to a repository at GitHub, and a
clone from nixlore.dev is redirected there:

| Part | Repository                   |
| ---- | ---------------------------- |
| 0    | [fzakaria/nixlore-nixpkgs-0] |
| 1    | [fzakaria/nixlore-nixpkgs-1] |

`nixlore-nixpkgs-2` to `nixlore-nixpkgs-9` exist already and stay empty until
the archive reaches them. The parts are numbered in the order the mail was
imported, which is not the order of the threads: the import began with the
newest threads and went back from there. In a part, every commit is one
message, stored as a file named `m`, so plain git reads the archive:

```console
$ git clone --mirror https://github.com/fzakaria/nixlore-nixpkgs-0
$ git -C nixlore-nixpkgs-0.git log --oneline
$ git -C nixlore-nixpkgs-0.git show HEAD:m
```

## Replying

The archive takes no mail, but a reply can still leave your mail client as
a GitHub comment. `nixlore sendmail` stands in for `sendmail`, reads which
message you replied to, and posts with your own token:

```console
$ export GITHUB_TOKEN=$(gh auth token)
$ NIXLORE_DRY_RUN=1 nixlore sendmail < reply.eml   # show, post nothing
$ mutt -e 'set sendmail="nixlore sendmail"' -f ~/mail/hello
```

A reply to a comment on the diff joins that review thread. A reply with a
`Reviewed-by:` line becomes an approving review.

## How GitHub becomes mail

| On GitHub                | In the archive                                             |
| ------------------------ | ---------------------------------------------------------- |
| pull request             | `[PATCH 0/n]` cover letter with the description            |
| commit of a pull request | `[PATCH i/n]`, as `git format-patch` writes it             |
| issue                    | the first message of a thread                              |
| comment                  | reply to the cover letter                                  |
| review                   | reply; an approval ends in a `Reviewed-by:` trailer        |
| comment on the diff      | reply to the patch that touches the file, quoting the hunk |
| merge, close, reopen     | one-line reply                                             |

Message-IDs are derived from GitHub's own identifiers
(`<599895.c7563451158@nixpkgs.nixlore.dev>`), so converting a thread twice
gives the same messages, and a message can be traced back to the comment it
came from.

## How it works

```
GitHub GraphQL ──fetch──▶ spool ──mail──▶ Maildir ──import──▶ public-inbox
                            │                                     ▲
                            └──────────▶ nixlore serve ───────────┘
                                         (pages)        (search, raw, mbox, git)
```

`nixlore fetch` stores GitHub's answer for each thread as JSON. `nixlore
mail` turns a stored thread into messages, with patches from a git clone of
nixpkgs. public-inbox indexes them. `nixlore serve` renders the pages from
the stored JSON and the archived patches, and passes every request a program
makes to public-inbox.

[docs/design.md](docs/design.md) covers the mapping, addresses and privacy,
large patches, and the write path.

## Running it

```console
# A few threads into ./data, then both servers at http://localhost:8080.
$ export GITHUB_TOKEN=$(gh auth token)
$ nix run . -- fetch -spool data/spool 599895 306159 \
    | nix run . -- mail -spool data/spool -maildir data/maildir \
        -git ~/src/nixpkgs -remote https://github.com/NixOS/nixpkgs -
$ nix run .#dev
```

To put it on a server, `nix run .#deploy -- <ssh host> <public url>` copies
the bundle and its closure into the machine's `/nix/store` and installs
nine systemd units. The machine needs no Nix. A GitHub token in
`/etc/nixlore/github.env` turns on the sync, which runs every minute and
fetches only the threads that changed. Older threads come from
`nixlore-backfill.service`, which walks a range of numbers given in
`/etc/nixlore/backfill.env`.

The same token turns on the mirror. Every ten minutes each part of the
archive is pushed to a repository at GitHub, part 0 to
`fzakaria/nixlore-nixpkgs-0`, and while those pushes succeed the site
redirects a `git clone` of a part to its repository, so GitHub pays for
the bandwidth of a clone. The repositories are made by hand ahead of the
parts, and the token needs "Contents: read and write" on them and nothing
else.

An address in `/etc/nixlore/alert.env`, as `NIXLORE_ALERT_TO=...`, turns on
the watcher. Every five minutes it checks that the sync is under half an
hour behind, that the last push to the mirror is under an hour old, and
that the site answers. It mails that address when one of those stops being
true, when the set of problems changes, once a day while they last, and
when they are over. The mail leaves through the gateway exe.dev gives its
machines, which delivers to the owner of the machine; `nixlore watch
-gateway` names another.

## Development

```console
$ nix develop          # go, gopls, public-inbox
$ go test ./...
$ nix flake check -L   # Go tests, plus a real public-inbox filled and queried
$ nix fmt
```

## Prior art

Putting GitHub activity into mail is not a new idea. Leah Neukirchen has run
[void-packages through public-inbox][voidlinux-github] since 2019, with
[gh-mailinglist-notifications] turning webhook deliveries into mail.
[hubmail] exports issues and pull requests as mail through the API, and
[issue2mbox] and [gien] do the same for issues. [GitGitGadget] and
[pull-request-mailer] go the other way and send a pull request to a real
list for review.

nixlore polls the API, so it needs no webhook or admin rights and can go
back through history. Each commit is its own patch message with review
comments threaded under the patch that touches the file, and Message-IDs
parse back into GitHub objects, which is what makes replying work.

## Status

The instance holds a slice of nixpkgs history, not all 600,000 threads.
`nixlore sendmail` has posted comments and a reply in a review thread to
GitHub, on a test issue and a test pull request of this repository, one of
them through `git send-email`. An approval has only reached GitHub's
refusal to let an account approve its own pull request. Maintainers' queues
and package health are better served by [Maintainer Mode], which each pull
request page links to.

Not affiliated with NixOS or GitHub.

[NixOS/nixpkgs]: https://github.com/NixOS/nixpkgs
[public-inbox]: https://public-inbox.org/README.html
[lore.kernel.org]: https://lore.kernel.org
[Maintainer Mode]: https://maintainermode.org
[fzakaria/nixlore-nixpkgs-0]: https://github.com/fzakaria/nixlore-nixpkgs-0
[fzakaria/nixlore-nixpkgs-1]: https://github.com/fzakaria/nixlore-nixpkgs-1
[voidlinux-github]: https://inbox.vuxu.org/voidlinux-github/
[gh-mailinglist-notifications]: https://github.com/leahneukirchen/gh-mailinglist-notifications
[hubmail]: https://github.com/psvenk/hubmail
[issue2mbox]: https://github.com/abbbi/issue2mbox
[gien]: https://pypi.org/project/gien/
[GitGitGadget]: https://gitgitgadget.github.io/
[pull-request-mailer]: https://github.com/google/pull-request-mailer

---

<p align="center">
  Made with ❤️ by <a href="https://fzakaria.com">Farid Zakaria</a> · <a href="LICENSE">MIT</a>
</p>
