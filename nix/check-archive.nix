# End-to-end check with a real public-inbox: the two threads of the Go
# fixtures are converted to mail and imported, then both servers start and
# are asked for what a visitor and a mail client would ask for.
{
  pkgs,
  nixlore,
  inbox,
}:
let
  fixtures = ../internal/github/testdata;
  site = "http://127.0.0.1:8080";
in
pkgs.runCommand "nixlore-archive-check"
  {
    nativeBuildInputs = [
      nixlore
      inbox
      pkgs.curl
    ];
  }
  ''
    state=$PWD/state
    nixlore-inbox setup "$state" ${site}

    # The spool as `nixlore fetch` lays it out: one file per thread, in
    # a directory per thousand numbers.
    mkdir -p "$state/spool/threads/4" "$state/spool/threads/0"
    cp ${fixtures}/pull.json "$state/spool/threads/4/4242.json"
    cp ${fixtures}/issue.json "$state/spool/threads/0/17.json"

    nixlore mail -spool "$state/spool" -maildir "$state/maildir" -all
    nixlore-inbox import "$state"

    nixlore-inbox serve "$state" 127.0.0.1:8081 &
    nixlore-inbox web "$state" 127.0.0.1:8080 127.0.0.1:8081 &

    # Both servers must answer before the first question.
    for address in 127.0.0.1:8081/nixpkgs/ 127.0.0.1:8080/static/style.css; do
      for attempt in $(seq 1 50); do
        if curl --silent --fail --output /dev/null "http://$address"; then
          break
        fi
        sleep 0.2
      done
    done

    # ask <path> <text>: the answer to the path must hold the text.
    ask() {
      if ! curl --silent --show-error --fail "${site}$1" | grep --quiet --fixed-strings -- "$2"; then
        echo "FAIL: $1 lacks: $2" >&2
        exit 1
      fi
      echo "ok: $1"
    }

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

    touch $out
  ''
