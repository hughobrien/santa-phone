{
  description = "santa-phone — Asterisk AudioSocket bridge to Gemini Live";

  inputs = {
    ci.url = "git+https://forgejo.wg/hughobrien/ci.git?ref=main";
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
  };

  outputs =
    {
      self,
      ci,
      nixpkgs,
    }:
    let
      forEachSystem = nixpkgs.lib.genAttrs ci.lib.systems;

      version = "0.1.0";

      pkgFor =
        pkgs:
        pkgs.buildGoModule {
          pname = "santa-phone";
          inherit version;
          src = ./.;
          vendorHash = "sha256-99HNwyCfdXwFOczWtV2CQccXyF1+gILC0f1rJZby3os=";
          subPackages = [ "cmd/santa-phone" ];
          ldflags = [
            "-s"
            "-w"
            "-X main.version=${version}"
          ];
          doCheck = true;
          meta = with pkgs.lib; {
            description = "Asterisk AudioSocket bridge to Gemini Live API";
            license = licenses.gpl3Plus;
            platforms = platforms.unix;
            mainProgram = "santa-phone";
          };
        };

      defaultModule =
        { pkgs, lib, ... }:
        {
          imports = [ ./nix/module.nix ];
          services.santa-phone.package =
            lib.mkDefault
              self.packages.${pkgs.stdenv.hostPlatform.system}.default;
        };

      moduleCheck =
        let
          sys = nixpkgs.lib.nixosSystem {
            system = "x86_64-linux";
            modules = [
              self.nixosModules.default
              {
                boot.isContainer = true;
                system.stateVersion = "26.05";
                networking.hostName = "test-host";
                services.santa-phone = {
                  enable = true;
                  listen = "[::1]:9883";
                  credentialsFile = "/persist/santa-phone/credentials";
                  model = "gemini-live-1";
                  voice = "Charon";
                  prompt = "Be Santa.";
                };
              }
            ];
          };
          inherit (nixpkgs) lib;
          svc = sys.config.systemd.services.santa-phone.serviceConfig;
        in
        assert lib.hasInfix "--listen" svc.ExecStart;
        assert lib.hasInfix "--api-key-file %d/gemini-api-key" svc.ExecStart;
        assert lib.hasInfix "--state-dir /var/lib/santa-phone" svc.ExecStart;
        assert lib.hasInfix "--prompt-file" svc.ExecStart;
        assert svc.StateDirectory == "santa-phone";
        sys.config.systemd.units."santa-phone.service".unit;
    in
    ci.lib.repo {
      inherit self nixpkgs;
      packages =
        p:
        with p;
        [
          go
          gopls
          gotools
        ]
        # On aarch64-darwin pkgs.clang shadows Xcode's clang and breaks cgo linking.
        ++ lib.optionals stdenv.hostPlatform.isLinux [ clang ];
      env.GOTOOLCHAIN = "local";
      checks =
        p:
        let
          inBuildOf = pkgFor p;
        in
        {
          vet = {
            command = "go vet ./...";
            quick = true;
            inherit inBuildOf;
          };
          test = {
            command = "go test ./...";
            quick = true;
            inherit inBuildOf;
          };
          race = {
            command = "CGO_ENABLED=1 CC=clang go test -race ./...";
            linuxOnly = true;
            inherit inBuildOf;
          };
          module = {
            drv = p.runCommand "santa-phone-module-check" { unit = moduleCheck; } ''
              mkdir -p "$out"
              ln -s "$unit" "$out/unit"
            '';
            linuxOnly = true;
          };
        };
      outputs = {
        nixosModules = {
          default = defaultModule;
          santa-phone = defaultModule;
        };
        packages = forEachSystem (
          system:
          let
            pkg = pkgFor nixpkgs.legacyPackages.${system};
          in
          {
            default = pkg;
            santa-phone = pkg;
          }
        );
        apps = forEachSystem (
          system:
          let
            pkg = self.packages.${system}.default;
          in
          {
            default = {
              type = "app";
              program = nixpkgs.lib.getExe pkg;
              inherit (pkg) meta;
            };
          }
        );
      };
    };
}
