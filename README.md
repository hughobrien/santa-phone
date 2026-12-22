# santa-phone

Asterisk AudioSocket bridge to Google's Gemini Live Interactions API (`gemini-live-1` / `gemini-live-duplex-1`) for a vintage rotary handset connected through an ATA.

## How it works

1. Asterisk answers the extension and runs `AudioSocket(${UUID()},[::1]:9883)`.
2. `santa-phone` accepts the TCP connection, reads the call UUID, loads the base prompt and rolling call memory (`<state-dir>/memory.md`), and opens a Gemini Live Interactions session (`POST /v1beta/interactions` followed by `WSS /v1beta/interactions/live`).
3. Inbound 8 kHz 16-bit LE mono PCM frames from Asterisk are upsampled to 16 kHz and streamed to Gemini in 100 ms chunks (`input.audio.append`).
4. Outbound 24 kHz PCM chunks from Gemini (`output.audio.append`) are low-pass filtered and decimated 3:1 to 8 kHz, then paced back to Asterisk as 20 ms (`320`-byte) `0x10` frames. Receiving `output.interrupted` clears the playback queue immediately.
5. On hangup, the call transcript is saved to `<state-dir>/calls/` and summarized into `<state-dir>/memory.md` so future calls remember prior conversations and wish lists.

## Asterisk dialplan example

```ini
exten = 2512,1,Answer()
same = n,Wait(0.5)
same = n,AudioSocket(${UUID()},[::1]:9883)
same = n,Hangup()
```

## NixOS configuration

```nix
{
  imports = [ inputs.santa-phone.nixosModules.default ];

  services.santa-phone = {
    enable = true;
    listen = "[::1]:9883";
    credentialsFile = "/persist/santa-phone/credentials";
    model = "gemini-live-1";
    voice = "en-us-podcaster-1";
  };
}
```

## Voice selection

List or filter Gemini's prebuilt voices with an API key:

```sh
GEMINI_API_KEY=... santa-phone --list-voices --voice-filter male
```
