{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.services.santa-phone;

  promptPath =
    if cfg.promptFile != null then
      toString cfg.promptFile
    else if cfg.prompt != null then
      toString (pkgs.writeText "santa-phone-prompt.txt" cfg.prompt)
    else
      null;

  sandbox = {
    NoNewPrivileges = true;
    ProtectSystem = "strict";
    ProtectHome = true;
    PrivateTmp = true;
    PrivateDevices = true;
    ProtectKernelTunables = true;
    ProtectKernelModules = true;
    ProtectKernelLogs = true;
    ProtectControlGroups = true;
    ProtectClock = true;
    ProtectHostname = true;
    ProtectProc = "invisible";
    RestrictNamespaces = true;
    RestrictRealtime = true;
    RestrictSUIDSGID = true;
    LockPersonality = true;
    MemoryDenyWriteExecute = true;
    SystemCallArchitectures = "native";
  };
in
{
  options.services.santa-phone = {
    enable = lib.mkEnableOption "santa-phone — Asterisk AudioSocket bridge to Gemini Live";

    package = lib.mkOption {
      type = lib.types.package;
      default =
        pkgs.santa-phone
          or (throw "services.santa-phone.package is unset. Set it explicitly or import inputs.santa-phone.nixosModules.default.");
      defaultText = lib.literalExpression "pkgs.santa-phone";
      description = "The santa-phone package providing /bin/santa-phone.";
    };

    listen = lib.mkOption {
      type = lib.types.str;
      default = "[::1]:9883";
      description = "AudioSocket TCP listen address.";
    };

    credentialsFile = lib.mkOption {
      type = lib.types.nullOr lib.types.path;
      default = null;
      description = ''
        File containing the Gemini API key (bare key or GEMINI_API_KEY=<key>).
        Passed to systemd via LoadCredential so it can remain root-only.
      '';
    };

    model = lib.mkOption {
      type = lib.types.str;
      default = "gemini-live-1";
      description = "Gemini Live model ID (e.g. gemini-live-1 or gemini-live-duplex-1).";
    };

    summaryModel = lib.mkOption {
      type = lib.types.str;
      default = "gemini-3.5-flash-lite";
      description = "Gemini text model ID used to summarize calls into memory.md.";
    };

    voice = lib.mkOption {
      type = lib.types.str;
      default = "en-us-podcaster-1";
      description = "Prebuilt Gemini voice ID or name.";
    };

    language = lib.mkOption {
      type = lib.types.str;
      default = "en-US";
      description = "BCP-47 language code for speech_config.";
    };

    thinkingLevel = lib.mkOption {
      type = lib.types.enum [
        "minimal"
        "low"
        "medium"
        "high"
      ];
      default = "minimal";
      description = "Gemini Live thinking level.";
    };

    prompt = lib.mkOption {
      type = lib.types.nullOr lib.types.lines;
      default = null;
      description = "Inline custom system prompt text. Mutually exclusive with promptFile.";
    };

    promptFile = lib.mkOption {
      type = lib.types.nullOr lib.types.path;
      default = null;
      description = "Path to a custom system prompt file on disk. Mutually exclusive with prompt.";
    };

    greeting = lib.mkOption {
      type = lib.types.str;
      default = "The phone just rang and you picked it up. Greet the caller warmly as Santa Claus!";
      description = "Initial prompt sent on connect for turn-based models (empty to wait for caller).";
    };

    maxCallDuration = lib.mkOption {
      type = lib.types.str;
      default = "10m";
      description = "Maximum duration of a single call (Go duration) to guard against off-hook handsets.";
    };

    extraArgs = lib.mkOption {
      type = lib.types.listOf lib.types.str;
      default = [ ];
      description = "Extra command-line arguments passed to santa-phone.";
    };
  };

  config = lib.mkIf cfg.enable {
    assertions = [
      {
        assertion = !(cfg.prompt != null && cfg.promptFile != null);
        message = "services.santa-phone.prompt and services.santa-phone.promptFile are mutually exclusive.";
      }
      {
        assertion = cfg.credentialsFile != null;
        message = "services.santa-phone.credentialsFile must be set.";
      }
    ];

    users.users.santa-phone = {
      isSystemUser = true;
      group = "santa-phone";
      description = "santa-phone daemon user";
    };
    users.groups.santa-phone = { };

    systemd.services.santa-phone = {
      description = "Santa Phone — Asterisk AudioSocket to Gemini Live bridge";
      wants = [ "network-online.target" ];
      after = [ "network-online.target" ];
      wantedBy = [ "multi-user.target" ];

      serviceConfig = sandbox // {
        ExecStart = lib.concatStringsSep " " (
          [
            "${cfg.package}/bin/santa-phone"
            "--listen"
            (lib.escapeShellArg cfg.listen)
            "--api-key-file"
            "%d/gemini-api-key"
            "--model"
            (lib.escapeShellArg cfg.model)
            "--summary-model"
            (lib.escapeShellArg cfg.summaryModel)
            "--voice"
            (lib.escapeShellArg cfg.voice)
            "--language"
            (lib.escapeShellArg cfg.language)
            "--thinking-level"
            (lib.escapeShellArg cfg.thinkingLevel)
            "--greeting"
            (lib.escapeShellArg cfg.greeting)
            "--max-call-duration"
            (lib.escapeShellArg cfg.maxCallDuration)
            "--state-dir"
            "/var/lib/santa-phone"
          ]
          ++ lib.optionals (promptPath != null) [
            "--prompt-file"
            (lib.escapeShellArg promptPath)
          ]
          ++ map lib.escapeShellArg cfg.extraArgs
        );
        LoadCredential = [ "gemini-api-key:${cfg.credentialsFile}" ];
        StateDirectory = "santa-phone";
        StateDirectoryMode = "0750";
        User = "santa-phone";
        Group = "santa-phone";
        Restart = "on-failure";
        RestartSec = "5s";
        RestrictAddressFamilies = [
          "AF_INET"
          "AF_INET6"
          "AF_UNIX"
        ];
        SystemCallFilter = [
          "@system-service"
          "~@privileged"
        ];
      };
    };
  };
}
