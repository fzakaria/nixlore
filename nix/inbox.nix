# `nixlore-inbox`: everything that touches public-inbox, as one command.
#
#   nixlore-inbox setup  <state dir> <public url>   create or update the inbox
#   nixlore-inbox import <state dir>                import the Maildir queue
#   nixlore-inbox sync   <state dir>                fetch, convert, import
#   nixlore-inbox serve  <state dir> <listen>       run public-inbox-httpd
#   nixlore-inbox web    <state dir> <listen> <public-inbox address>
#                                                   run the site in front
#
# The state directory holds everything that is not in the Nix store:
#
#   config        the public-inbox config ($PI_CONFIG)
#   inbox/        the inbox: git epochs, Xapian and SQLite indexes
#   spool/        what GitHub answered, one JSON file per thread
#   maildir/      converted messages waiting for an import
#   nixpkgs.git   the commits of the pull requests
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
in
pkgs.writeShellApplication {
  name = "nixlore-inbox";
  runtimeInputs = [
    nixlore
    perl
    pkgs.public-inbox
    pkgs.gitMinimal
    pkgs.coreutils
  ];
  text = ''
    usage() {
      echo "usage: nixlore-inbox setup <state dir> <public url>" >&2
      echo "       nixlore-inbox import <state dir>" >&2
      echo "       nixlore-inbox sync <state dir>" >&2
      echo "       nixlore-inbox serve <state dir> <listen address>" >&2
      echo "       nixlore-inbox web <state dir> <listen address> <public-inbox address>" >&2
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

    case "$action" in
      setup)
        if [ "$#" -ne 3 ]; then
          usage
        fi
        url=$3
        mkdir -p "$state/inbox"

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
        ;;

      import)
        mkdir -p "$state/maildir/new" "$state/maildir/cur" "$state/maildir/tmp"
        perl ${../tools/import-maildir.perl} ${inbox} "$state/maildir"
        ;;

      sync)
        # The numbers `nixlore fetch` prints are the threads that changed,
        # which are the ones `nixlore mail` converts.
        nixlore fetch -spool "$state/spool" -repo ${repository} \
          | nixlore mail -spool "$state/spool" -repo ${repository} \
              -domain ${domain} -maildir "$state/maildir" \
              -git "$state/nixpkgs.git" -remote https://github.com/${repository} -
        perl ${../tools/import-maildir.perl} ${inbox} "$state/maildir"
        ;;

      serve)
        if [ "$#" -ne 3 ]; then
          usage
        fi
        exec public-inbox-httpd -l "http://$3"
        ;;

      web)
        if [ "$#" -ne 4 ]; then
          usage
        fi
        exec nixlore serve -spool "$state/spool" -repo ${repository} \
          -domain ${domain} -listen "$3" -upstream "http://$4"
        ;;

      *)
        usage
        ;;
    esac
  '';
}
