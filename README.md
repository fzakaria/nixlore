<p align="center">
  <img src="internal/web/static/mark.svg" width="64" height="64" alt="" />
</p>

<h1 align="center">nixlore</h1>

<p align="center">
  <b>The issues and pull requests of nixpkgs as a mailing list.</b>
</p>

<p align="center">
  <a href="#reading-it">Reading it</a> ·
  <a href="#how-github-becomes-mail">How GitHub becomes mail</a> ·
  <a href="#how-it-works">How it works</a> ·
  <a href="#running-it">Running it</a> ·
  <a href="#development">Development</a> ·
  <a href="docs/design.md">Design</a>
</p>

<p align="center">
  <a href="https://nixlore.exe.xyz">nixlore.exe.xyz</a>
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
$ b4 am -o- https://nixlore.exe.xyz/nixpkgs/599895@nixpkgs.nixlore.dev | git am

# A search, kept up to date in a local Maildir.
$ lei q -o ~/mail/hello -O https://nixlore.exe.xyz/nixpkgs/ dfn:pkgs/by-name/he/hello

# The whole archive.
$ public-inbox-clone https://nixlore.exe.xyz/nixpkgs/
```

Stock public-inbox pages stay reachable under `/lore/`.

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
large patches, and what a write path would take.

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
three systemd units. The machine needs no Nix. A GitHub token in
`/etc/nixlore/github.env` turns on the ten-minute sync.

## Development

```console
$ nix develop          # go, gopls, public-inbox
$ go test ./...
$ nix flake check -L   # Go tests, plus a real public-inbox filled and queried
$ nix fmt
```

## Status

The archive is read-only and the public instance holds a slice of nixpkgs
history, not all 600,000 threads. Maintainers' queues and package health
are better served by [Maintainer Mode], which each pull request page links
to.

Not affiliated with NixOS or GitHub.

[NixOS/nixpkgs]: https://github.com/NixOS/nixpkgs
[public-inbox]: https://public-inbox.org/README.html
[lore.kernel.org]: https://lore.kernel.org
[Maintainer Mode]: https://maintainermode.org

---

<p align="center">
  Made with ❤️ by <a href="https://fzakaria.com">Farid Zakaria</a> · <a href="LICENSE">MIT</a>
</p>
