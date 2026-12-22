# End-to-end check with a real public-inbox and a real Anubis: the two
# threads of the Go fixtures are converted to mail and imported, then the
# three servers start as on the machine and are asked for what a visitor,
# a mail client and a crawler would ask for.
{
  pkgs,
  nixlore,
  inbox,
}:
let
  fixtures = ../internal/github/testdata;
  site = "http://127.0.0.1:8080";

  # The addresses behind Anubis: the site, and public-inbox.
  siteListen = "127.0.0.1:8082";
  loreListen = "127.0.0.1:8081";

  # An address nothing listens on, and the address of a stand-in server.
  nobodyListens = "127.0.0.1:8083";
  standInListen = "127.0.0.1:8084";

  # The visitor the proxy in front of the machine would name. Anubis
  # refuses a request that names no client. The address is one of those
  # set aside for examples.
  visitor = "X-Forwarded-For: 203.0.113.7";

  # What a browser calls itself, and so does a crawler that poses as one.
  browser = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/142.0.0.0 Safari/537.36";

  # How hard the challenge of Anubis is for a browser: for a page of the
  # site, and for a page of public-inbox's interface under /lore/.
  siteDifficulty = 2;
  loreDifficulty = 5;

  # public-inbox runs a process that starts the workers, and the workers.
  inboxProcesses = 3;
in
pkgs.runCommand "nixlore-archive-check"
  {
    nativeBuildInputs = [
      nixlore
      inbox
      pkgs.curl
      pkgs.gitMinimal
      pkgs.netcat-openbsd
      pkgs.procps
    ];
  }
  ''
    state=$PWD/state

    # The mirror of the check is a repository in the build directory for
    # the one part the inbox will have. Both the mirroring and the site
    # read the mirror's address from the environment.
    export NIXLORE_MIRROR=file://$PWD/mirror/nixpkgs-
    git init --quiet --bare "$PWD/mirror/nixpkgs-0"
    nixlore-inbox setup "$state" ${site}

    # The spool as `nixlore fetch` lays it out: one file per thread, in
    # a directory per thousand numbers.
    mkdir -p "$state/spool/threads/4" "$state/spool/threads/0"
    cp ${fixtures}/pull.json "$state/spool/threads/4/4242.json"
    cp ${fixtures}/issue.json "$state/spool/threads/0/17.json"

    nixlore mail -spool "$state/spool" -maildir "$state/maildir" -all
    nixlore-inbox import "$state"

    nixlore-inbox serve "$state" ${loreListen} &
    nixlore-inbox web "$state" ${siteListen} ${loreListen} &

    # What Anubis logs goes to the log of the build and to a file, for
    # the check of what Anubis logs.
    nixlore-inbox guard "$state" 127.0.0.1:8080 ${siteListen} 2> >(tee "$PWD/guard.log" >&2) &

    # The three servers must answer before the first question.
    for address in ${loreListen}/nixpkgs/ ${siteListen}/static/style.css 127.0.0.1:8080/static/style.css; do
      for attempt in $(seq 1 50); do
        if curl --silent --fail --output /dev/null --header '${visitor}' "http://$address"; then
          break
        fi
        sleep 0.2
      done
    done

    # holds <text>: the standard input must hold the text. The input is
    # read to its end before the search. A search that stops at the first
    # match closes the pipe while curl still writes a long answer, curl
    # fails, and the pipeline fails with curl whatever the search found.
    holds() {
      local answer
      answer=$(cat)
      grep --quiet --fixed-strings -- "$1" <<< "$answer"
    }

    # ask <path> <text>: the answer to the path must hold the text. The
    # request goes through Anubis and calls itself curl, as a program
    # does.
    ask() {
      if ! curl --silent --show-error --fail --header '${visitor}' "${site}$1" | holds "$2"; then
        echo "FAIL: $1 lacks: $2" >&2
        exit 1
      fi
      echo "ok: $1"
    }

    # browse <path>: what a client that calls itself a browser gets.
    browse() {
      curl --silent --show-error --header '${visitor}' --user-agent '${browser}' "${site}$1"
    }

    # public-inbox runs the workers the machine has processors for.
    running=$(grep --files-with-matches 'public-inbox-http[d]' /proc/[0-9]*/cmdline | wc --lines)
    if [ "$running" -ne ${toString inboxProcesses} ]; then
      echo "FAIL: $running processes of public-inbox-httpd, want ${toString inboxProcesses}" >&2
      exit 1
    fi
    echo "ok: public-inbox runs its workers"

    # The page of a thread, from the spool.
    ask /nixpkgs/4242 '<p>Bumps hello.</p>'
    ask /nixpkgs/17 'hello: segfault on aarch64'

    # A search by account and by subject, answered by public-inbox and
    # shown under the thread.
    ask '/nixpkgs/?q=login:alice' 'href="/nixpkgs/4242'
    ask '/nixpkgs/?q=s:segfault' 'href="/nixpkgs/17'

    # What a mail client reads: one message, and public-inbox's own pages.
    ask /nixpkgs/4242@nixpkgs.nixlore.dev/raw 'X-GitHub-Login: alice'
    ask /lore/nixpkgs/ 'hello: 2.12'

    # A client that calls itself a browser must first pass the challenge
    # of Anubis: the answer is the challenge and not the page. A crawler
    # that poses as a browser and runs no script gets no further.
    if browse /nixpkgs/4242 | holds '<p>Bumps hello.</p>'; then
      echo "FAIL: a browser gets a page without a challenge" >&2
      exit 1
    fi
    if ! browse /nixpkgs/4242 | holds 'anubis'; then
      echo "FAIL: a browser gets something other than the challenge of Anubis" >&2
      exit 1
    fi
    echo "ok: a browser is challenged"

    # challenged <path> <difficulty>: a browser must get a challenge of
    # the difficulty for the path. Anubis writes the rules of a challenge
    # into the page that solves the challenge.
    challenged() {
      if ! browse "$1" | holds '"rules":{"algorithm":"fast","difficulty":'"$2"'}'; then
        echo "FAIL: the challenge for $1 is not of difficulty $2" >&2
        exit 1
      fi
      echo "ok: the challenge for $1 is of difficulty $2"
    }

    # A page of public-inbox's interface costs public-inbox more than a
    # page of the site costs the site, and the crawlers that solve a
    # challenge for every page ask for the pages under /lore/. The
    # challenge there is the harder one.
    challenged /nixpkgs/4242 ${toString siteDifficulty}
    challenged /lore/nixpkgs/ ${toString loreDifficulty}
    challenged /lore/nixpkgs/4242@nixpkgs.nixlore.dev/T/ ${toString loreDifficulty}

    # A feed is for a program, and many feed readers call themselves a
    # browser, so nobody is challenged for a feed: the feed of the list,
    # the feed of a thread and the feed of a search, and the feed of the
    # list under /lore/.
    for feed in /nixpkgs/new.atom /nixpkgs/4242@nixpkgs.nixlore.dev/t.atom '/nixpkgs/?q=s:segfault&x=A' /lore/nixpkgs/new.atom; do
      if ! browse "$feed" | holds '<feed'; then
        echo "FAIL: $feed is no feed for a client that calls itself a browser" >&2
        exit 1
      fi
      echo "ok: $feed is not challenged"
    done

    # What crawlers are asked to leave alone is for every client,
    # whatever the client calls itself.
    ask /robots.txt 'Disallow: /lore/'
    if ! browse /robots.txt | holds 'Disallow: /lore/'; then
      echo "FAIL: a client that calls itself a browser gets no /robots.txt" >&2
      exit 1
    fi
    echo "ok: /robots.txt is not challenged"

    # The link public-inbox gives every message, to the list at the time
    # of the message, leads to public-inbox's listing under /lore/.
    if ! curl --silent --show-error --output /dev/null --dump-header - --header '${visitor}' '${site}/nixpkgs/?t=20260101000000' \
      | holds 'Location: /lore/nixpkgs/?t=20260101000000'; then
      echo "FAIL: the list at a time does not lead to /lore/" >&2
      exit 1
    fi
    ask '/lore/nixpkgs/?t=20991231000000' 'hello: 2.12'

    # Before the first push, git gets the refs of the part from
    # public-inbox, through Anubis.
    refs='/nixpkgs/0/info/refs?service=git-upload-pack'
    ask "$refs" 'refs/heads/master'
    if ! git -c http.extraHeader='${visitor}' ls-remote ${site}/nixpkgs/0 | holds 'refs/heads/master'; then
      echo "FAIL: git cannot list the refs of the part" >&2
      exit 1
    fi
    echo "ok: git lists the refs of the part"

    # The mirroring pushes the part: the mirror then holds the commit
    # the inbox holds.
    GITHUB_TOKEN=unused nixlore-inbox mirror "$state"
    held=$(git -C "$state/inbox/nixpkgs/git/0.git" rev-parse refs/heads/master)
    pushed=$(git -C "$PWD/mirror/nixpkgs-0" rev-parse refs/heads/master)
    if [ "$held" != "$pushed" ]; then
      echo "FAIL: the mirror holds $pushed, the inbox $held" >&2
      exit 1
    fi
    echo "ok: the mirror holds the part"

    # After the push, the site sends git to the mirror for the refs.
    if ! curl --silent --show-error --output /dev/null --dump-header - --header '${visitor}' "${site}$refs" \
      | holds "Location: ''${NIXLORE_MIRROR}0/info/refs?service=git-upload-pack"; then
      echo "FAIL: $refs does not lead to the mirror" >&2
      exit 1
    fi
    echo "ok: $refs leads to the mirror"

    # The watcher finds nothing wrong with a site that answers through
    # Anubis and a mirror that was just pushed, so it mails nobody, and
    # remembers that it reported no problem.
    NIXLORE_ALERT_TO=owner@example.com nixlore-inbox watch "$state" 127.0.0.1:8080
    if ! grep --quiet --fixed-strings '"problems": null' "$state/watch.json"; then
      echo "FAIL: the watcher found a problem: $(cat "$state/watch.json")" >&2
      exit 1
    fi
    echo "ok: the watcher finds nothing wrong"

    # Anubis logs what goes wrong and not every challenge. A crawler
    # asks for tens of pages a second, and a line for each challenge
    # pushes everything else out of the journal of the machine.
    if holds 'new challenge issued' < "$PWD/guard.log"; then
      echo "FAIL: Anubis logs every challenge" >&2
      exit 1
    fi
    echo "ok: Anubis does not log every challenge"

    # The probe passes while public-inbox answers, and fails on an
    # address where no server listens. The failure is what makes systemd
    # restart public-inbox on the machine.
    if ! nixlore-inbox probe "$state" ${loreListen}; then
      echo "FAIL: the probe fails on a public-inbox that answers" >&2
      exit 1
    fi
    if nixlore-inbox probe "$state" ${nobodyListens}; then
      echo "FAIL: the probe passes without a public-inbox" >&2
      exit 1
    fi

    # One worker of public-inbox can drop its connections while the
    # other worker answers, so one dropped connection fails the probe.
    # The stand-in answers one connection and drops the next.
    while true; do
      printf 'HTTP/1.0 200 OK\r\n\r\n' | nc -l -N ${
        builtins.replaceStrings [ ":" ] [ " " ] standInListen
      } > /dev/null
      nc -l -N ${builtins.replaceStrings [ ":" ] [ " " ] standInListen} < /dev/null > /dev/null
    done &
    halfBroken=$!
    sleep 1
    if nixlore-inbox probe "$state" ${standInListen}; then
      echo "FAIL: the probe passes on a public-inbox that drops every other connection" >&2
      exit 1
    fi
    kill "$halfBroken"
    pkill -x nc || true

    # A server that takes the connection and does not answer in time is
    # busy, which a restart makes worse, so the probe passes there too.
    # The stand-in for the busy server is a listener that never writes.
    sleep infinity | nc -l ${builtins.replaceStrings [ ":" ] [ " " ] standInListen} > /dev/null &
    sleep 1
    if ! nixlore-inbox probe "$state" ${standInListen}; then
      echo "FAIL: the probe fails on a public-inbox that is busy" >&2
      exit 1
    fi
    echo "ok: the probe tells whether public-inbox answers"

    touch $out
  ''
