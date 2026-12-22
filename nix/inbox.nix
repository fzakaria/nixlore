# `nixlore-inbox`: everything that touches public-inbox, as one command.
#
#   nixlore-inbox setup  <state dir> <public url>   create or update the inbox
#   nixlore-inbox import <state dir>                import the Maildir queue
#   nixlore-inbox sync   <state dir>                fetch, convert, import
#   nixlore-inbox backfill <state dir> <newest> <oldest>
#                                                   fetch a range of numbers
#   nixlore-inbox mirror <state dir>                push the parts to GitHub
#   nixlore-inbox watch  <state dir> <listen>       mail the owner if the
#                                                   archive has stopped
#   nixlore-inbox probe  <state dir> <public-inbox address>
#                                                   fail if public-inbox drops
#                                                   new connections
#   nixlore-inbox serve  <state dir> <listen>       run public-inbox-httpd
#   nixlore-inbox web    <state dir> <listen> <public-inbox address>
#                                                   run the site in front
#   nixlore-inbox guard  <state dir> <listen> <site address>
#                                                   run Anubis in front of
#                                                   the site
#
# The state directory holds everything that is not in the Nix store:
#
#   config        the public-inbox config ($PI_CONFIG)
#   inbox/        the inbox: git epochs, Xapian and SQLite indexes
#   spool/        what GitHub answered, one JSON file per thread
#   maildir/      converted messages waiting for an import
#   pending       numbers of fetched threads waiting for a conversion,
#                 and pending-backfill, the same for a backfill
#   nixpkgs.git   the commits of the pull requests
#   mirrored/     one file per part, touched when the part was pushed
#   watch.json    the problems the owner was last mailed about
#   guard.key     the key Anubis signs its cookies with
#
# The local run (`nix run .#dev`), the end-to-end check and the server all
# go through this command, so they cannot drift apart.
{ pkgs, nixlore }:
let
  # A Perl that finds PublicInbox::* and what those modules need. nixpkgs
  # wraps public-inbox's own commands with their modules and propagates
  # none of them, so the modules are named here. withPackages keeps the
  # Perl modules of the list and drops the rest.
  perl = pkgs.perl.withPackages (_: [ pkgs.public-inbox ] ++ pkgs.public-inbox.buildInputs);

  # The inbox, the repository it archives, and the host of the list.
  inbox = "nixpkgs";
  repository = "NixOS/nixpkgs";
  domain = "nixlore.dev";

  # Where the parts of the inbox are mirrored: the repository of part 0
  # is this address with a 0 at the end, and so on. The repositories are
  # made by hand, ahead of the parts, so the token of the machine needs
  # no right to make any. NIXLORE_MIRROR in the environment names
  # another mirror, which the end-to-end check uses.
  defaultMirror = "https://github.com/fzakaria/nixlore-${inbox}-";

  # The branch public-inbox keeps the messages of a part on.
  partBranch = "refs/heads/master";

  # A backfill fetches this many thread numbers before it converts them.
  backfillChunk = 500;

  # Points of GitHub's hourly budget of 5,000 a backfill leaves unspent.
  # The sync, which uses the same token, spends a few hundred an hour.
  backfillReserve = 1000;

  # public-inbox serves one request at a time in each worker, and the
  # machine has two processors.
  inboxWorkers = 2;

  # A probe of public-inbox makes this many connections. The workers take
  # the connections between them, and one worker can drop its connections
  # while the other answers, so one connection is not enough to tell. A
  # public-inbox that drops connections does so at once, so an attempt need
  # not wait long for an answer.
  probeAttempts = 6;
  probeTimeoutSeconds = 10;
  probePauseSeconds = 1;

  # The key Anubis signs its cookies with is this many random bytes,
  # written as hexadecimal digits.
  guardKeyBytes = 32;

  # What Anubis logs: warnings and errors. At the level below, Anubis
  # logs a line for every challenge and every refused request, and
  # crawlers make tens of requests a second, which left the journal of the
  # machine room for half a day.
  guardLogLevel = "WARN";

  # The status curl exits with when the time of --max-time is over.
  curlTimedOut = 28;
in
pkgs.writeShellApplication {
  name = "nixlore-inbox";
  runtimeInputs = [
    nixlore
    perl
    pkgs.public-inbox
    pkgs.anubis
    pkgs.gitMinimal
    pkgs.coreutils
    pkgs.curl
    pkgs.util-linux
  ];
  text = ''
    usage() {
      echo "usage: nixlore-inbox setup <state dir> <public url>" >&2
      echo "       nixlore-inbox import <state dir>" >&2
      echo "       nixlore-inbox sync <state dir>" >&2
      echo "       nixlore-inbox backfill <state dir> <newest number> <oldest number>" >&2
      echo "       nixlore-inbox mirror <state dir>" >&2
      echo "       nixlore-inbox watch <state dir> <listen address of the site>" >&2
      echo "       nixlore-inbox probe <state dir> <public-inbox address>" >&2
      echo "       nixlore-inbox serve <state dir> <listen address>" >&2
      echo "       nixlore-inbox web <state dir> <listen address> <public-inbox address>" >&2
      echo "       nixlore-inbox guard <state dir> <listen address> <address of the site>" >&2
      exit 2
    }
    if [ "$#" -lt 2 ]; then
      usage
    fi
    action=$1
    state=$(realpath --canonicalize-missing "$2")

    # git looks for a repository from the working directory upwards, and
    # fails when it may not read a directory on the way. The service user
    # can always read the state directory.
    mkdir -p "$state"
    cd "$state"

    # Every public-inbox tool reads its config from here.
    export PI_CONFIG="$state/config"

    # public-inbox-init and the indexer want a home directory to exist.
    export HOME="$state"

    # The address of a part's repository at the mirror, without the
    # number of the part.
    mirror=''${NIXLORE_MIRROR:-${defaultMirror}}

    # import: put the messages of the Maildir into the inbox. A sync and a
    # backfill share the Maildir, and an import removes the files it has
    # imported, so only one import reads the Maildir at a time.
    import() {
      mkdir -p "$state/maildir/new" "$state/maildir/cur" "$state/maildir/tmp"
      flock "$state/import.lock" \
        perl ${../tools/import-maildir.perl} ${inbox} "$state/maildir"
    }

    # convert <file of thread numbers>: turn fetched threads into mail and
    # import the mail. The numbers stay in their file until `nixlore mail`
    # has converted them, so a conversion that fails is tried again.
    convert() {
      if [ -s "$1" ]; then
        nixlore mail -spool "$state/spool" -repo ${repository} \
          -domain ${domain} -maildir "$state/maildir" \
          -git "$state/nixpkgs.git" -remote origin - < "$1"
        rm "$1"
      fi
      import
    }

    case "$action" in
      setup)
        if [ "$#" -ne 3 ]; then
          usage
        fi
        url=$3
        mkdir -p "$state/inbox"

        # Anubis signs the cookie of a visitor who solved its challenge.
        # The key is kept, so a restart of Anubis does not send every
        # visitor back to the challenge.
        if [ ! -s "$state/guard.key" ]; then
          (
            umask 077
            od --address-radix=n --format=x1 --read-bytes=${toString guardKeyBytes} /dev/urandom \
              | tr --delete ' \n' > "$state/guard.key"
          )
        fi

        # Creating the inbox a second time only updates its config.
        public-inbox-init -V2 -L full \
          ${inbox} "$state/inbox/${inbox}" "$url/${inbox}" ${inbox}@${domain}
        cp ${../deploy/description} "$state/inbox/${inbox}/description"

        # The archive cannot take mail, so the page of a message does not
        # tell the reader to reply to the list address.
        git config --file "$PI_CONFIG" publicinbox.${inbox}.replyto \
          ":none=read-only mirror of github.com/${repository}"

        # A search by GitHub account: login:r-ryantm. The header is
        # indexed as a phrase and not as a boolean term, because a
        # boolean term is matched with its case, and public-inbox 2.1
        # never finds one that starts with a capital letter.
        git config --file "$PI_CONFIG" publicinbox.${inbox}.indexheader \
          "phrase:login:X-GitHub-Login"

        # Addresses are not handed to scrapers in the clear.
        git config --file "$PI_CONFIG" publicinbox.${inbox}.obfuscate true

        # The root of the site lists the inbox, in the site's own colors.
        git config --file "$PI_CONFIG" publicinbox.wwwlisting all
        git config --file "$PI_CONFIG" publicinbox.css "${../deploy/style.css} title=nixlore"

        # The git repository the patches come from. Its alternates, if
        # any, are the business of whoever made it first.
        if [ ! -d "$state/nixpkgs.git" ]; then
          git init --quiet --bare "$state/nixpkgs.git"
        fi

        # The repository is a blobless partial clone: a fetch brings
        # commits and trees, and git asks GitHub for the few blobs a
        # patch needs when the patch is made. All of nixpkgs with its
        # blobs is several times the size and almost never read.
        if ! git -C "$state/nixpkgs.git" remote get-url origin > /dev/null 2>&1; then
          git -C "$state/nixpkgs.git" remote add origin https://github.com/${repository}
          git -C "$state/nixpkgs.git" config remote.origin.promisor true
          git -C "$state/nixpkgs.git" config remote.origin.partialclonefilter blob:none
        fi
        ;;

      import)
        import
        ;;

      sync)
        # A new archive starts with the threads of the last hour. After
        # the first sync the spool remembers where the last one ended.
        since=()
        if [ ! -e "$state/spool/state.json" ]; then
          since=(-since "$(date --utc --date='1 hour ago' +%Y-%m-%dT%H:%M:%SZ)")
        fi

        # The numbers `nixlore fetch` prints are the threads that changed.
        nixlore fetch -spool "$state/spool" -repo ${repository} "''${since[@]}" \
          >> "$state/pending"
        convert "$state/pending"
        ;;

      backfill)
        if [ "$#" -ne 4 ]; then
          usage
        fi
        newest=$3
        oldest=$4

        # From the newest number down, a chunk at a time, so the archive
        # grows backwards from the present and a stopped backfill has
        # converted all it fetched but the last chunk. Numbers the spool
        # holds are skipped, so a backfill can be started again.
        while [ "$newest" -ge "$oldest" ]; do
          lowest=$((newest - ${toString backfillChunk} + 1))
          if [ "$lowest" -lt "$oldest" ]; then
            lowest=$oldest
          fi
          echo "nixlore-inbox: backfilling #$newest down to #$lowest" >&2

          # The backfill leaves part of the hourly budget to the sync,
          # which uses the same token, and keeps its own list of numbers
          # so neither removes what the other has yet to convert.
          # shellcheck disable=SC2046
          nixlore fetch -spool "$state/spool" -repo ${repository} \
            -missing -reserve ${toString backfillReserve} $(seq "$lowest" "$newest") \
            >> "$state/pending-backfill"
          convert "$state/pending-backfill"
          newest=$((lowest - 1))
        done
        ;;

      mirror)
        if [ -z "''${GITHUB_TOKEN:-}" ]; then
          echo "nixlore-inbox: mirror needs GITHUB_TOKEN" >&2
          exit 1
        fi
        mkdir -p "$state/mirrored"

        # git asks this helper for the password of a push. The helper
        # reads the token from the environment when git runs the helper,
        # so the token is in no command line and in no file.
        # shellcheck disable=SC2016
        helper='!f() { echo username=x-access-token; echo "password=$GITHUB_TOKEN"; }; f'

        # Every part is pushed each time, a full part too, for which the
        # push sends nothing. The file of a part is touched after each
        # push that succeeded, and the site sends clones of a part to
        # the mirror only while that file is fresh. A push is never
        # forced: history that was rewritten here needs a person to look.
        for part in "$state/inbox/${inbox}"/git/*.git; do
          # An inbox without mail has no part, and the pattern is left
          # as it was written.
          if [ ! -d "$part" ]; then
            continue
          fi
          number=$(basename "$part" .git)
          git -C "$part" -c credential.helper= -c credential.helper="$helper" \
            push --quiet "$mirror$number" ${partBranch}:${partBranch}
          touch "$state/mirrored/$number"
        done
        ;;

      watch)
        if [ "$#" -ne 3 ]; then
          usage
        fi
        if [ -z "''${NIXLORE_ALERT_TO:-}" ]; then
          echo "nixlore-inbox: watch needs NIXLORE_ALERT_TO, the address to mail" >&2
          exit 1
        fi

        # The site is asked on the loopback address, whatever address
        # Anubis listens on in front of the site. The front page is the
        # site's own, and the feed comes through the site from
        # public-inbox, so the two together show that all three servers
        # answer.
        port=''${3##*:}
        exec nixlore watch -spool "$state/spool" -mirrored "$state/mirrored" \
          -state "$state/watch.json" -name ${domain} -to "$NIXLORE_ALERT_TO" \
          -probe "http://127.0.0.1:$port/" \
          -probe "http://127.0.0.1:$port/${inbox}/new.atom"
        ;;

      probe)
        if [ "$#" -ne 3 ]; then
          usage
        fi

        # public-inbox is asked directly, on a new connection for every
        # attempt. The site keeps connections to public-inbox open, and
        # an open connection can still answer after public-inbox has
        # begun to drop every new one.
        dropped=0
        for attempt in $(seq 1 ${toString probeAttempts}); do
          status=0
          curl --silent --show-error --output /dev/null \
            --max-time ${toString probeTimeoutSeconds} "http://$3/${inbox}/new.atom" || status=$?

          # No answer in time means that public-inbox is busy: a worker
          # has a long search to finish, or more visitors than the
          # workers can serve. A restart would drop the requests that
          # wait and keep everybody out for longer, so a busy
          # public-inbox does not fail the probe, and is not asked again.
          if [ "$status" -eq ${toString curlTimedOut} ]; then
            echo "nixlore-inbox: public-inbox is busy: no answer in ${toString probeTimeoutSeconds} seconds" >&2
            break
          fi

          # Any answer shows that a worker took the connection. Every
          # other failure is a connection that was dropped or refused.
          if [ "$status" -ne 0 ]; then
            dropped=$((dropped + 1))
            echo "nixlore-inbox: attempt $attempt of ${toString probeAttempts}: public-inbox drops or refuses the connection" >&2
          fi

          # No attempt follows the last one, so no pause does either.
          if [ "$attempt" -lt ${toString probeAttempts} ]; then
            sleep ${toString probePauseSeconds}
          fi
        done

        # One dropped connection is enough: a worker that drops one
        # connection drops every connection it takes.
        if [ "$dropped" -gt 0 ]; then
          exit 1
        fi
        exit 0
        ;;

      serve)
        if [ "$#" -ne 3 ]; then
          usage
        fi
        exec public-inbox-httpd -W ${toString inboxWorkers} -l "http://$3"
        ;;

      web)
        if [ "$#" -ne 4 ]; then
          usage
        fi
        exec nixlore serve -spool "$state/spool" -repo ${repository} \
          -domain ${domain} -listen "$3" -upstream "http://$4" \
          -mirror "$mirror" -mirrored "$state/mirrored"
        ;;

      guard)
        if [ "$#" -ne 4 ]; then
          usage
        fi

        # Anubis reads every option from the environment as well, under
        # the option's name in capitals. PUBLIC_URL is in the environment
        # of the machine's units for setup.sh, and as an option of Anubis
        # it means a mode in which Anubis passes nothing on to the site.
        unset PUBLIC_URL

        # The numbers Anubis counts are for nobody outside the machine,
        # so they are served on a socket in the state directory and not
        # on a port.
        exec anubis -bind "$3" -target "http://$4" \
          -policy-fname ${../deploy/anubis-policy.yaml} \
          -ed25519-private-key-hex-file "$state/guard.key" \
          -metrics-bind-network unix -metrics-bind "$state/guard-metrics.sock" \
          -slog-level ${guardLogLevel}
        ;;

      *)
        usage
        ;;
    esac
  '';
}
