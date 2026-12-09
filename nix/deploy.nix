# `nix run .#deploy -- <ssh host> <public url>`: copy the bundle and its
# closure to a machine and run the machine's own setup with it.
{ pkgs, bundle }:
let
  # Every store path the bundle needs to run, one per line.
  closure = pkgs.closureInfo { rootPaths = [ bundle ]; };
in
pkgs.writeShellApplication {
  name = "nixlore-deploy";
  runtimeInputs = [
    pkgs.openssh
    pkgs.rsync
  ];
  text = ''
    if [ "$#" -ne 2 ]; then
      echo "usage: deploy <ssh host> <public url>" >&2
      exit 2
    fi
    host=$1
    url=$2

    # A store path never changes once it exists, so a path the machine
    # already has is skipped whole, and nothing is ever deleted. --files-from
    # turns recursion off, so -r turns it back on.
    rsync --archive --recursive --ignore-existing --rsync-path="sudo rsync" \
      --files-from=${closure}/store-paths / "$host":/

    # /opt/nixlore always names the bundle that is deployed.
    # shellcheck disable=SC2029
    ssh "$host" sudo ln -sfn ${bundle} /opt/nixlore

    # shellcheck disable=SC2029
    ssh "$host" sudo /opt/nixlore/deploy/setup.sh "$url"
  '';
}
