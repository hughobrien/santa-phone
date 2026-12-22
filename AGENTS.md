# santa-phone

Forge rules (read first): @~/src/ci/FORGE.md

Asterisk AudioSocket-to-Gemini Live API bridge for a vintage rotary telephone.

## Architecture

- **Asterisk AudioSocket (`internal/audiosocket`)**: TCP server speaking Asterisk's 3-byte framed AudioSocket protocol (`0x00` hangup, `0x01` 16-byte UUID, `0x03` DTMF, `0x10` 8 kHz 16-bit LE mono PCM, `0x12` 16 kHz 16-bit LE mono PCM, `0xff` error).
- **Audio resampling and pacing (`internal/audio`)**: Stateful 8 kHz -> 16 kHz linear interpolation upsampler, stateful 24 kHz -> 8 kHz low-pass FIR decimator (3:1 integer decimation, 21-tap windowed-sinc), and a thread-safe frame queue with immediate flush on interruption.
- **Gemini Live Interactions client (`internal/gemini`)**: Connects to Google's Live Interactions API (`POST /v1beta/interactions` + `WSS /v1beta/interactions/live` with `x-goog-api-key`), supporting `gemini-live-1` (default, turn-based with `output.interrupted` barge-in flush and discrete greeting turn) and `gemini-live-duplex-1` (full-duplex). Also wraps `POST /v1beta/models/{model}:generateContent` for post-call memory summarization and `GET /v1beta/voices?type=prebuilt` for voice discovery.
- **Persistent call memory (`internal/memory`)**: Stores raw call transcripts in `<state-dir>/calls/` and atomically maintains `<state-dir>/memory.md`, which is injected into the system prompt on subsequent calls.
- **Bridge (`internal/bridge`)**: Accepts AudioSocket connections, runs bidirectional audio + transcript capture with a hard max-call-duration guard (protects against an off-hook handset), handles `interaction.requires_reconnection`, and summarizes finished calls asynchronously.
- **NixOS module (`nix/module.nix`)**: Hardened systemd service using `LoadCredential` for the Gemini API key and `StateDirectory=santa-phone` for transcripts and memory.

## Commands

- Fast local checks: `nix run .#test-fast`
- Full local gate: `nix run .#test-all`
- List available prebuilt voices: `nix run . -- --list-voices` (requires `GEMINI_API_KEY` or `--api-key-file`)
