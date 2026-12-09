# Minimal Go source fileset so doc and deploy edits don't trigger rebuilds.
{ lib }:
lib.fileset.toSource {
  root = ../.;
  fileset = lib.fileset.unions [
    ../go.mod
    ../cmd
    ../internal
  ];
}
