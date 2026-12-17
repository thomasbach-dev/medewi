{
  description = "medewi: Go tooling for the leva! espresso-machine controller";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

  outputs =
    { self, nixpkgs, ... }:
    let
      system = "x86_64-linux";
      pkgs = nixpkgs.legacyPackages.${system};
      inherit (pkgs) lib;

      # Only what the build, lint and tests read: a docs-only change keeps
      # every check cached.
      goFiles = lib.fileset.toSource {
        root = ./.;
        fileset = lib.fileset.unions [
          ./go.mod
          ./go.sum
          ./.golangci.yml
          ./testdata
          ./daemon/panel # //go:embed: templates, styles, script
          # A cmd/medewid test checks its queries against the exported
          # metrics; the medewid build runs that test too.
          ./nix/grafana/medewi.json
          (lib.fileset.fileFilter (f: f.hasExt "go") ./.)
        ];
      };

      # htmx 4.0.2 (https://htmx.org, licence 0BSD): the one script the
      # panel does not write itself. nixpkgs has no package of it, so it is
      # fetched and pinned here. medewid embeds it; it is not in the
      # repository. fetchedStatic below says where the embed directives expect it.
      htmx = pkgs.fetchurl {
        url = "https://github.com/bigskysoftware/htmx/releases/download/v4.0.2/htmx.min.js";
        hash = "sha256-/SW6P+XkR2h1byOGKm2qT5KBkhmaEh6CXogucZvIqr0=";
      };

      # uPlot 1.6.32 (https://github.com/leeoniya/uPlot, licence MIT): the
      # chart library of the panel's shot view, pinned like htmx. Its script
      # and style sheet are embedded, not in the repository.
      uplotJs = pkgs.fetchurl {
        url = "https://raw.githubusercontent.com/leeoniya/uPlot/1.6.32/dist/uPlot.iife.min.js";
        hash = "sha256-GcjUxq2Ikpp59K5J1vcWFWbf0Lo9FcxJXpdPeH63jx8=";
      };
      uplotCss = pkgs.fetchurl {
        url = "https://raw.githubusercontent.com/leeoniya/uPlot/1.6.32/dist/uPlot.min.css";
        hash = "sha256-32MMao1vjur/JktQ9zzlsRT2Rv/ZoLt08EmwoAE1+gQ=";
      };

      # The fetched files and where the embed directives expect them.
      fetchedStatic = [
        {
          src = htmx;
          path = "daemon/panel/static/htmx.min.js";
        }
        {
          src = uplotJs;
          path = "daemon/panel/static/uplot.min.js";
        }
        {
          src = uplotCss;
          path = "daemon/panel/static/uplot.min.css";
        }
      ];

      # What every build and check compiles: the tracked files plus the
      # fetched ones.
      goSrc = pkgs.runCommand "medewi-src" { } ''
        cp -r ${goFiles} $out
        chmod -R u+w $out
        ${lib.concatMapStrings (f: ''
          install -m 644 ${f.src} $out/${f.path}
        '') fetchedStatic}
      '';

      build =
        name:
        pkgs.buildGoModule {
          pname = name;
          version = "0.1.0";
          src = goSrc;
          # proxyVendor: goModules is a module cache, so the checks can also
          # run `go mod tidy -diff` offline against it.
          proxyVendor = true;
          # tidy also resolves the test dependencies of dependencies, which a
          # plain build never downloads; fetch them into the same cache.
          overrideModAttrs = _: {
            postBuild = "go mod tidy";
          };
          vendorHash = "sha256-jVcBrwms/45DAg6SaBDVWvK7OtL5if17fYD3B/hXK10=";
          subPackages = [ "cmd/${name}" ];
          meta.mainProgram = name;
        };

      # One sandboxed derivation per gate step; it builds iff the step passes.
      check =
        name: script:
        pkgs.stdenv.mkDerivation {
          name = "medewi-${name}";
          src = goSrc;
          nativeBuildInputs = with pkgs; [
            go
            golangci-lint
            gofumpt
          ];
          dontConfigure = true;
          buildPhase = ''
            runHook preBuild
            export HOME=$TMPDIR GOPATH=$TMPDIR/go GOCACHE=$TMPDIR/go-cache
            export GOLANGCI_LINT_CACHE=$TMPDIR/lint-cache
            export GOPROXY=file://${self.packages.${system}.levacap.goModules}
            export GOSUMDB=off GOTOOLCHAIN=local GOFLAGS=-mod=mod CGO_ENABLED=1
            ${script}
            runHook postBuild
          '';
          installPhase = "touch $out";
        };
    in
    {
      packages.${system} = {
        levacap = build "levacap";
        levasim = build "levasim";
        medewid = build "medewid";
        # Ships the bash and zsh completion: NixOS links share/bash-completion
        # and share/zsh/site-functions of every system package.
        medewictl = (build "medewictl").overrideAttrs (old: {
          nativeBuildInputs = (old.nativeBuildInputs or [ ]) ++ [ pkgs.installShellFiles ];
          postInstall =
            (old.postInstall or "")
            + pkgs.lib.optionalString (pkgs.stdenv.buildPlatform.canExecute pkgs.stdenv.hostPlatform) ''
              installShellCompletion --cmd medewictl \
                --bash <($out/bin/medewictl completion bash) \
                --zsh <($out/bin/medewictl completion zsh)
            '';
        });
        levalog = build "levalog";
        levabak = build "levabak";
        levarestore = build "levarestore";

        # The Grafana dashboard for medewid's metrics, as a directory for
        # Grafana's file provider (services.grafana.provision.dashboards).
        grafana-dashboards =
          pkgs.runCommand "medewi-grafana-dashboards" { nativeBuildInputs = [ pkgs.jq ]; }
            ''
              mkdir $out
              jq -e . ${./nix/grafana/medewi.json} > /dev/null
              cp ${./nix/grafana/medewi.json} $out/medewi.json
            '';
      };

      nixosModules.medewid = import ./nix/module.nix self;

      checks.${system} = self.packages.${system} // {
        lint = check "lint" "golangci-lint run";
        fmt = check "fmt" "golangci-lint fmt --diff";
        vet = check "vet" "go vet ./...";
        test = check "test" "go test -race ./...";
        tidy = check "tidy" "go mod tidy -diff";

        # Boots the module against levasim; needs KVM.
        medewid-vm = import ./nix/vm-test.nix { inherit self pkgs; };

        # Forces evaluation of the unit without building a system closure.
        # Also checks that a path literal for a secret is refused: it would
        # copy the key or the vendor XML into the world-readable store.
        medewid-module =
          let
            evalWith =
              extra:
              nixpkgs.lib.nixosSystem {
                inherit system;
                modules = [
                  self.nixosModules.medewid
                  {
                    services.medewid.enable = true;
                    services.medewid.environmentFile = "/dev/null";
                    services.medewid.xmlFile = pkgs.lib.mkDefault "/run/secrets/leva!-65FCB201.xml";
                    services.medewid.tlsCert = pkgs.lib.mkDefault "/run/secrets/medewid.crt";
                    services.medewid.tlsKey = pkgs.lib.mkDefault "/run/secrets/medewid.key";
                    services.medewid.tlsClientCA = pkgs.lib.mkDefault "/run/secrets/clients-ca.crt";
                    fileSystems."/" = {
                      device = "none";
                      fsType = "tmpfs";
                    };
                    boot.loader.grub.enable = false;
                    system.stateVersion = "25.11";
                  }
                  extra
                ];
              };
            eval = evalWith { };
            refused =
              opt:
              !(builtins.tryEval (
                builtins.deepSeq
                  (evalWith { services.medewid.${opt} = ./flake.nix; })
                  .config.systemd.services.medewid.serviceConfig.LoadCredential
                  true
              )).success;
            pathLiteralsRefused = pkgs.lib.all refused [
              "xmlFile"
              "tlsCert"
              "tlsKey"
              "tlsClientCA"
            ];
          in
          pkgs.runCommand "medewid-module-eval"
            {
              json = builtins.toJSON eval.config.systemd.services.medewid.serviceConfig;
              passAsFile = [ "json" ];
              pathLiteralsRefused = if pathLiteralsRefused then "yes" else "no";
            }
            ''
              grep -q '"DynamicUser":true' "$jsonPath"
              ! grep -q -- '-insecure-http' "$jsonPath"
              if [ "$pathLiteralsRefused" != yes ]; then
                echo "a path literal for xmlFile/tlsCert/tlsKey/tlsClientCA was accepted" >&2
                exit 1
              fi
              cp "$jsonPath" $out
            '';
      };

      # `levalog`, `levabak` and `levarestore` in the dev shell always run
      # the working tree's code: it builds ./cmd/levalog from the repo root
      # into a cache, then execs it with the caller's arguments and working
      # directory. The cache is keyed on the repo path, so worktrees do not
      # overwrite each other's binary, and the build goes to a temporary
      # file moved into place, so a concurrent call never execs a
      # half-written one.
      devShells.${system}.default =
        let
          devWrapper = name: pkgs.writeShellScriptBin name ''
            repo=$(${pkgs.git}/bin/git rev-parse --show-toplevel 2>/dev/null) || repo=""
            [ -f "$repo/cmd/${name}/main.go" ] || repo=''${MEDEWI_REPO:-}
            if [ ! -f "$repo/cmd/${name}/main.go" ]; then
              echo "${name}: medewi repo not found (run from it, or set MEDEWI_REPO)" >&2
              exit 1
            fi
            key=$(printf '%s' "$repo" | ${pkgs.coreutils}/bin/sha256sum | ${pkgs.coreutils}/bin/cut -c1-12)
            cache=''${XDG_CACHE_HOME:-$HOME/.cache}/medewi/$key
            ${pkgs.coreutils}/bin/mkdir -p "$cache" || exit 1
            tmp=$(${pkgs.coreutils}/bin/mktemp -d "$cache/build.XXXXXX") || exit 1
            if ! ${pkgs.go}/bin/go build -C "$repo" -o "$tmp/${name}" ./cmd/${name}; then
              ${pkgs.coreutils}/bin/rm -rf "$tmp"
              exit 1
            fi
            ${pkgs.coreutils}/bin/mv -f "$tmp/${name}" "$cache/${name}"
            ${pkgs.coreutils}/bin/rmdir "$tmp"
            exec "$cache/${name}" "$@"
          '';
          # The per-commit gate: the lint, fmt, vet, test and tidy checks'
          # commands with the same tools, run in the working tree with warm
          # caches (seconds instead of minutes). `nix flake check` adds the
          # package builds, vendorHash, the VM test and the module eval.
          gate = pkgs.writeShellScriptBin "gate" ''
            set -e
            # The sandbox and CI run in UTC; a test that only passes in the
            # host's zone must fail here too.
            export TZ=UTC
            repo=$(${pkgs.git}/bin/git rev-parse --show-toplevel)
            cd "$repo"
            set -x
            golangci-lint run
            golangci-lint fmt --diff
            go vet ./...
            go test -race ./...
            go mod tidy -diff
          '';
        in
        pkgs.mkShell {
          packages = with pkgs; [
            go
            gopls
            golangci-lint
            gofumpt
            govulncheck
            (devWrapper "levalog")
            (devWrapper "levabak")
            (devWrapper "levarestore")
            gate
            # Terminal tools for docs/runbooks/eeprom-restore.md: the
            # connection with its wire log, the keyboard, the XMODEM sender.
            socat
            picocom
            lrzsz
          ];
          # htmx and uPlot are not in the repository (see above): put the
          # pinned files where medewid embeds them. Copies, because go:embed
          # refuses a symbolic link; nothing happens outside a checkout of
          # medewi.
          shellHook = ''
            export MEDEWI_REPO=$PWD
            repo=$(${pkgs.git}/bin/git rev-parse --show-toplevel 2>/dev/null) || repo=""
            ${lib.concatMapStrings (f: ''
              if [ -d "$repo/daemon/panel/static" ] &&
                ! ${pkgs.diffutils}/bin/cmp -s ${f.src} "$repo/${f.path}"; then
                ${pkgs.coreutils}/bin/install -m 644 ${f.src} "$repo/${f.path}"
              fi
            '') fetchedStatic}
          '';
        };
    };
}
