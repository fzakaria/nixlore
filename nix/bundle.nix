# Deployable bundle: the nixlore-inbox command and the machine's setup files.
#
# public-inbox is Perl with compiled modules, so unlike a static Go binary
# it cannot be copied to a machine as one file. The bundle is copied
# together with its whole closure into the machine's /nix/store, where
# every path it refers to then exists. The machine needs no Nix for that.
{
  pkgs,
  inbox,
}:
pkgs.runCommand "nixlore-bundle" { } ''
  mkdir -p $out/bin
  ln -s ${pkgs.lib.getExe inbox} $out/bin/nixlore-inbox

  cp -r ${../deploy} $out/deploy
  chmod -R u+w $out
  chmod +x $out/deploy/*.sh
''
