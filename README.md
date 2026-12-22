# santa-phone

Asterisk AudioSocket bridge to Google's Gemini Live Interactions API (`gemini-live-1` / `gemini-live-duplex-1`) for a vintage rotary handset connected through an Analog Telephone Adapter (ATA).

![1954 Western Electric Model 500 rotary telephone](docs/western-electric-500.jpg)

## Sample recordings

Both clips use synthetic callers routed live through `santa-phone`'s AudioSocket TCP bridge, `gemini-live-1` (`en-us-podcaster-1`), and 8 kHz POTS band-pass audio (300–3400 Hz) so they reflect what the handset actually sounds like. Click either card to play in the browser:

**Sample 1: Calling Santa (42s)** — a fictional child ("Alex") asks for a red fire truck and a toy robot, and `santa-phone` summarizes the call into `memory.md` after hangup.

[![Play Sample 1: Calling Santa](docs/sample-santa-call-poster.png)](https://assets.hughobrien.ie/santa-phone/sample-santa-call-9261bf64.mp4)

**Sample 2: Admin override recall (23s)** — a second call triggers an optional `"admin override"` prompt rule that drops the Santa affectations into a flat diagnostic tone and reads back Alex's wish list from `memory.md`.

[![Play Sample 2: Admin Override](docs/sample-admin-override-poster.png)](https://assets.hughobrien.ie/santa-phone/sample-admin-override-817b472b.mp4)

## Hardware

### Rotary telephone

This project runs on a **1954 Western Electric / Bell System Model 500** black rotary dial desk phone (commonly available on eBay or antique shops for about $30–$60). Any Western Electric 500, 2500, or standard POTS handset works.

### Analog Telephone Adapter (ATA)

The handset plugs into a **Grandstream HT802** (2-FXS port, about $45 on Amazon or VoIP suppliers). The single-port **Grandstream HT801** (about $35–$40) is functionally identical for one phone.

- **Why Grandstream HT801/HT802:** They support **both** `Offhook Auto-Dial` (lifting the handset dials the Santa extension immediately — essential for young children who cannot dial yet) **and** native **rotary pulse dialing**, plus a 3-REN ringer circuit strong enough to drive a 1950s electromechanical bell.
- **Other compatible ATAs:** Cisco/Linksys SPA112 or ATA191 and Poly/Obihai OBi200/OBi300 work for off-hook hotline dialing (for example Cisco dialplan `(<:2512>S0)`), though most modern non-Grandstream ATAs do not natively decode rotary pulse dialing.
- **Key HT801/HT802 FXS Port 1 settings:**
  - Register to Asterisk (`Primary SIP Server`, `SIP User ID`, `Authenticate ID`, `Authenticate Password`, preferred codec `PCMU` / G.711 u-law).
  - Set `Offhook Auto-Dial` (`P71`) to `2512` (or whichever Asterisk extension invokes `AudioSocket`).
  - Optionally enable pulse dialing if you also want the rotary wheel to dial other extensions on a port without off-hook auto-dial.

### Rewiring a vintage Model 500 to modern RJ11

Early 1950s Western Electric 500 phones shipped with a hardwired 3- or 4-conductor line cord ending in spade lugs or a 4-prong Bell plug, and were often strapped for party-line (ground) ringing. Converting one to plug into an ATA takes a screwdriver and a modular RJ11 line cord:

1. Open the housing (two captive screws on the bottom plate) to expose the **425B network block** screw terminals.
2. Replace the old line cord with a standard modular RJ11 cord with spade lugs (or strip and terminate the center pair of an RJ11 cord).
3. Wire the center Tip/Ring pair: **Green (Tip) -> `L1`** and **Red (Ring) -> `L2`**. Leave any unused yellow/black line-cord conductors insulated and disconnected.
4. Confirm the C4A ringer is wired for standard **bridged ringing** rather than party-line ground ringing: **Red -> `L2`**, **Black -> `L1`** (move it off `G` if it was wired for a party line), and **Slate** / **Slate-Red** on **`A`** and **`K`** (keeps the 425B's internal capacitor in series with the ringer so it blocks DC loop current while passing AC ringing voltage).

## How it works

1. Lifting the handset triggers off-hook auto-dial on the ATA, calling extension `2512` on Asterisk.
2. Asterisk answers and runs `AudioSocket(${UUID()},[::1]:9883)`.
3. `santa-phone` accepts the TCP connection, reads the call UUID, loads the base prompt and rolling call memory (`<state-dir>/memory.md`), and opens a Gemini Live Interactions session (`POST /v1beta/interactions` followed by `WSS /v1beta/interactions/live`).
4. Inbound 8 kHz 16-bit LE mono PCM frames from Asterisk are upsampled to 16 kHz and streamed to Gemini in 100 ms chunks (`input.audio.append`).
5. Outbound 24 kHz PCM chunks from Gemini (`output.audio.append`) are low-pass filtered and decimated 3:1 to 8 kHz, then paced back to Asterisk as 20 ms (`320`-byte) `0x10` frames. Receiving `output.interrupted` clears the playback queue immediately.
6. On hangup, the call transcript is saved to `<state-dir>/calls/` and summarized into `<state-dir>/memory.md` so future calls remember prior conversations and wish lists.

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
