# `nix fmt`: tree-wide formatter (nixfmt, gofmt, and prettier for css/markdown).
{ pkgs }:
pkgs.nixfmt-tree.override {
  runtimeInputs = [
    pkgs.go
    pkgs.prettier
  ];
  settings = {
    formatter.gofmt = {
      command = "gofmt";
      options = [ "-w" ];
      includes = [ "*.go" ];
    };
    formatter.prettier = {
      command = "prettier";
      options = [
        "--write"
        "--print-width"
        "100"
      ];
      includes = [ "*.css" ];
    };
    # Keep default proseWrap=preserve so hand-wrapped markdown doesn't reflow on every edit.
    formatter.prettier-markdown = {
      command = "prettier";
      options = [
        "--write"
        "--print-width"
        "80"
      ];
      includes = [ "*.md" ];
    };
  };
}
