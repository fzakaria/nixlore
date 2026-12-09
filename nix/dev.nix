# `nix run .#dev`: serve the archive in ./data at http://localhost:8080.
#
# The first run creates the inbox. Every run imports whatever `nixlore mail`
# left in ./data/maildir before it starts the two servers: public-inbox on
# the port after the given one, and the site in front of it.
{ pkgs, inbox }:
pkgs.writeShellApplication {
  name = "nixlore-dev";
  runtimeInputs = [ inbox ];
  text = ''
    host=''${1:-127.0.0.1}
    port=''${2:-8080}
    listen=$host:$port
    lore=127.0.0.1:$((port + 1))
    state=$PWD/data
    nixlore-inbox setup "$state" "http://$listen"
    nixlore-inbox import "$state"

    # public-inbox runs until the site stops.
    nixlore-inbox serve "$state" "$lore" &
    trap 'kill %1' EXIT

    echo "nixlore: http://$listen/" >&2
    nixlore-inbox web "$state" "$listen" "$lore"
  '';
}
