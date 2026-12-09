# The nixlore command: fetches threads from GitHub and converts them to mail.
{ pkgs }:
let
  go = import ./go.nix;
  lib = pkgs.lib;
in
pkgs.buildGoModule {
  pname = "nixlore";
  inherit (go) version vendorHash;

  src = import ./source.nix { inherit lib; };
  subPackages = [ "cmd/nixlore" ];

  env.CGO_ENABLED = 0;
  ldflags = [
    "-s"
    "-w"
    "-X main.version=${go.version}"
    "-X main.build=${placeholder "out"}"
  ];

  # The tests of internal/patch commit to real git repositories.
  nativeCheckInputs = [ pkgs.gitMinimal ];
  nativeBuildInputs = [ pkgs.makeWrapper ];

  # Run tests across all packages, not just subPackages.
  checkPhase = ''
    runHook preCheck
    go test ./...
    runHook postCheck
  '';

  # `nixlore mail` asks git for the patch of every commit.
  postInstall = ''
    wrapProgram $out/bin/nixlore --prefix PATH : ${lib.makeBinPath [ pkgs.gitMinimal ]}
  '';

  meta = {
    description = "The issues and pull requests of nixpkgs as a mailing list";
    homepage = "https://github.com/fzakaria/nixlore";
    license = lib.licenses.mit;
    mainProgram = "nixlore";
    platforms = lib.platforms.linux;
  };
}
