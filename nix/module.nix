# NixOS module for medewid. Imported as `nixosModules.medewid` by the flake,
# which supplies `self` so the package default can point at this flake.
self:
{
  config,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.services.medewid;
  xmlName = baseNameOf cfg.xmlFile;
  # ":8443", "0.0.0.0:8443" and "[::]:8443" all end in the port.
  listenPort = lib.toInt (lib.last (lib.splitString ":" cfg.listen));
  # An absolute path string outside the store: a path literal (./medewid.key)
  # would copy the key or the vendor XML into the world-readable store.
  secretPath = lib.types.pathWith {
    inStore = false;
    absolute = true;
  };
  # Quote one ExecStart word for systemd, keeping `%d` (the credentials
  # directory specifier) live while neutralising other specifiers.
  credArg =
    name:
    "\"%d/${lib.replaceStrings [ "%" "$" "\"" ] [ "%%" "$$" "\\\"" ] name}\"";
in
{
  options.services.medewid = {
    enable = lib.mkEnableOption "medewid, the leva! espresso-machine daemon";

    package = lib.mkOption {
      type = lib.types.package;
      default = self.packages.${pkgs.stdenv.hostPlatform.system}.medewid;
      defaultText = lib.literalExpression "medewi.packages.\${system}.medewid";
      description = "The medewid package to run.";
    };

    environmentFile = lib.mkOption {
      type = lib.types.path;
      example = "/run/secrets/medewid.env";
      description = ''
        systemd EnvironmentFile with the remaining instance settings:
        `MEDEWID_MACHINE_ADDR` (required) and optionally
        `MEDEWID_EVENT_EXEC`, `MEDEWID_RAW_*`, `MEDEWID_DISPLAY_*` and
        `MEDEWID_RECONNECT_MAX` (see the README). A `MEDEWID_DB` override
        must stay under
        `/var/lib/medewid` (the only writable path), as must
        `MEDEWID_RAW_DIR`. The XML and TLS files
        are not read from here; see `xmlFile` and the `tls*` options. The
        service never passes `--insecure-http`.
      '';
    };

    xmlFile = lib.mkOption {
      type = secretPath;
      example = "/run/secrets/leva!-65FCB201.xml";
      description = ''
        The firmware's vendor Status-Monitor XML. Delivered via systemd
        credentials, so it may be root-owned 0600 and live anywhere
        (including /home or /run/secrets). Its base name (without
        extension) must match the machine's `XML=` reply, so it is kept
        as the credential name.
      '';
    };

    tlsCert = lib.mkOption {
      type = secretPath;
      example = "/run/secrets/medewid.crt";
      description = "Server certificate PEM, delivered via systemd credentials.";
    };

    tlsKey = lib.mkOption {
      type = secretPath;
      example = "/run/secrets/medewid.key";
      description = "Server key PEM, delivered via systemd credentials (may be root-owned 0600).";
    };

    tlsClientCA = lib.mkOption {
      type = secretPath;
      example = "/run/secrets/clients-ca.crt";
      description = ''
        CA PEM that admin client certificates chain to, delivered via
        systemd credentials. Every certificate it signs may switch the
        machine and download the license-key backups.
      '';
    };

    tlsMetricsCA = lib.mkOption {
      type = lib.types.nullOr secretPath;
      default = null;
      example = "/run/secrets/medewid-metrics-ca.crt";
      description = ''
        Optional CA PEM for scrape-only client certificates, delivered via
        systemd credentials: a certificate that chains to it, and not to
        `tlsClientCA`, may only `GET /metrics` and gets 403 elsewhere.
        Must be a separate root: medewid refuses to start if either CA
        signs the other.
      '';
    };

    bootloader = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "192.168.178.50:2323";
      description = ''
        The machine's bootloader address `HOST:PORT`, which an apply sends
        the EEPROM image to. Its host must be the machine's host, and it
        must not be the machine's own address. `null` (the default) takes
        the host of `MEDEWID_MACHINE_ADDR` with port 2323.
      '';
    };

    wifiAddr = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "192.168.178.50:80";
      description = ''
        The web interface `HOST:PORT` of the machine's Wifi chip, which
        medewid reads the signal strength from (`GET /mqtt`). `null` (the
        default) takes the host of `MEDEWID_MACHINE_ADDR` with port 80.
        A port of the serial line (23, 2323) is refused.
      '';
    };

    wifiEvery = lib.mkOption {
      type = lib.types.nullOr lib.types.str;
      default = null;
      example = "0";
      description = ''
        How often medewid reads the Wifi signal strength, a
        `systemd.time(7)` span of at least 10s; `"0"` turns it off. `null`
        keeps medewid's default of 5min.
      '';
    };

    listen = lib.mkOption {
      type = lib.types.str;
      default = ":8443";
      description = "Address of the mTLS API listener.";
    };

    healthAddr = lib.mkOption {
      type = lib.types.str;
      default = "127.0.0.1:9114";
      description = "Address of the plaintext /healthz listener.";
    };

    openFirewall = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = "Open the `listen` port in the firewall.";
    };

    ipAddressAllow = lib.mkOption {
      type = lib.types.nullOr (lib.types.listOf lib.types.str);
      default = null;
      example = [
        "192.168.178.0/24"
        "10.100.0.0/24"
      ];
      description = ''
        Networks the daemon may exchange packets with, besides loopback
        (systemd `IPAddressAllow`; everything else is denied). Must cover the
        machine, the API clients (Prometheus, phones, `medewictl`), the DNS
        server if `MEDEWID_MACHINE_ADDR` is a name, and any host the event
        hook talks to. A compromised daemon then cannot reach the rest of
        the network. `null` (the default) applies no IP filter.
      '';
    };
  };

  config = lib.mkIf cfg.enable {
    systemd.services.medewid = {
      description = "medewid leva! espresso-machine daemon";
      wantedBy = [ "multi-user.target" ];
      after = [
        "network-online.target"
        "time-sync.target"
      ];
      wants = [ "network-online.target" ];
      serviceConfig = {
        ExecStart = lib.concatStringsSep " " [
          "${cfg.package}/bin/medewid"
          "--log-flavour systemd"
          "--listen ${lib.escapeShellArg cfg.listen}"
          "--health-addr ${lib.escapeShellArg cfg.healthAddr}"
          "--xml ${credArg xmlName}"
          "--tls-cert ${credArg "tls-cert"}"
          "--tls-key ${credArg "tls-key"}"
          "--tls-client-ca ${credArg "tls-client-ca"}"
        ]
        + lib.optionalString (cfg.tlsMetricsCA != null) " --tls-metrics-ca ${credArg "tls-metrics-ca"}"
        + lib.optionalString (cfg.bootloader != null) " --bootloader ${lib.escapeShellArg cfg.bootloader}"
        + lib.optionalString (cfg.wifiAddr != null) " --wifi-addr ${lib.escapeShellArg cfg.wifiAddr}"
        + lib.optionalString (cfg.wifiEvery != null) " --wifi-every ${lib.escapeShellArg cfg.wifiEvery}";
        EnvironmentFile = cfg.environmentFile;
        LoadCredential = [
          "${xmlName}:${cfg.xmlFile}"
          "tls-cert:${cfg.tlsCert}"
          "tls-key:${cfg.tlsKey}"
          "tls-client-ca:${cfg.tlsClientCA}"
        ]
        ++ lib.optional (cfg.tlsMetricsCA != null) "tls-metrics-ca:${cfg.tlsMetricsCA}";
        DynamicUser = true;
        StateDirectory = "medewid";
        Restart = "always";
        RestartSec = 5;
        # A stop must not cut a bootloader session: medewid finishes a
        # running transfer first. The session's own limit is 5 minutes.
        TimeoutStopSec = "6min";
        NoNewPrivileges = true;
        ProtectSystem = "strict";
        ProtectHome = true;
        PrivateTmp = true;
        # Sandbox: a bug in medewid must not become a foothold on the host.
        # The event hook runs inside the same sandbox.
        UMask = "0077";
        CapabilityBoundingSet = "";
        PrivateDevices = true;
        PrivateUsers = true;
        ProtectClock = true;
        ProtectControlGroups = true;
        ProtectHostname = true;
        ProtectKernelLogs = true;
        ProtectKernelModules = true;
        ProtectKernelTunables = true;
        ProtectProc = "invisible";
        ProcSubset = "pid";
        LockPersonality = true;
        MemoryDenyWriteExecute = true;
        RestrictAddressFamilies = [
          "AF_INET"
          "AF_INET6"
          "AF_UNIX"
        ];
        RestrictNamespaces = true;
        RestrictRealtime = true;
        SystemCallArchitectures = "native";
        SystemCallFilter = [
          "@system-service"
          "~@privileged"
        ];
        SystemCallErrorNumber = "EPERM";
      }
      // lib.optionalAttrs (cfg.ipAddressAllow != null) {
        IPAddressDeny = "any";
        IPAddressAllow = [ "localhost" ] ++ cfg.ipAddressAllow;
      };
    };

    # The raw-log decoder for troubleshooting (`sudo levalog events -s …`),
    # with the vendor XML built in: sudo drops MEDEWI_XML_PATH.
    environment.systemPackages = [
      (pkgs.writeShellScriptBin "levalog" ''
        exec ${
          self.packages.${pkgs.stdenv.hostPlatform.system}.levalog
        }/bin/levalog --xml ${lib.escapeShellArg cfg.xmlFile} "$@"
      '')
      # Offline settings-backup tool (check, show, diff, layout, write);
      # it needs no XML.
      self.packages.${pkgs.stdenv.hostPlatform.system}.levabak
      # Sends an EEPROM image to the machine's bootloader. It needs medewid
      # released, and each run needs the barista's yes (decision 0009).
      self.packages.${pkgs.stdenv.hostPlatform.system}.levarestore
      # The client for the daemon on this host; the package carries the bash
      # and zsh completion, which NixOS links into the system profile.
      self.packages.${pkgs.stdenv.hostPlatform.system}.medewictl
    ];

    networking.firewall.allowedTCPPorts = lib.mkIf cfg.openFirewall [ listenPort ];
  };
}
