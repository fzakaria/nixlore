{
  description = "The issues and pull requests of nixpkgs as a mailing list";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
  };

  outputs =
    {
      self,
      nixpkgs,
    }:
    let
      system = "x86_64-linux";
      pkgs = nixpkgs.legacyPackages.${system};
      packages = self.packages.${system};

      # Wrap a derivation as a `nix run` app.
      app = program: {
        type = "app";
        program = pkgs.lib.getExe program;
      };
    in
    {
      packages.${system} = rec {
        # The command that fetches threads from GitHub, converts them to
        # mail, and serves the site.
        nixlore = import ./nix/package.nix { inherit pkgs; };
        default = nixlore;

        # Creates, fills and serves the public-inbox of a state directory.
        inbox = import ./nix/inbox.nix { inherit pkgs nixlore; };

        # Deployable bundle: the inbox command and the systemd/setup files.
        bundle = import ./nix/bundle.nix { inherit pkgs inbox; };
      };

      apps.${system} = {
        # Serve ./data locally at http://localhost:8080 (`nix run .#dev`).
        dev = app (
          import ./nix/dev.nix {
            inherit pkgs;
            inherit (packages) inbox;
          }
        );

        # Deploy the bundle over SSH (`nix run .#deploy -- nixlore.exe.xyz https://nixlore.exe.xyz`).
        deploy = app (
          import ./nix/deploy.nix {
            inherit pkgs;
            inherit (packages) bundle;
          }
        );
      };

      checks.${system} = {
        # Building `nixlore` runs the Go tests.
        inherit (packages) nixlore inbox bundle;

        # A real public-inbox, filled, searched and served.
        archive = import ./nix/check-archive.nix {
          inherit pkgs;
          inherit (packages) nixlore inbox;
        };
      };

      formatter.${system} = import ./nix/formatter.nix { inherit pkgs; };

      devShells.${system}.default = pkgs.mkShell {
        packages = [
          pkgs.go
          pkgs.gopls
          pkgs.public-inbox
        ];
      };
    };
}
