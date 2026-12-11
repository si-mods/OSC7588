# OSC 7588 — Multi-Viewport Surface Protocol (MVS)

**Status:** Draft Revision `0.2` (`v=0, rev=2`) — open for feedback from multiplexer, session-server, and TUI maintainers before freezing `v=1`.

> **Read the full specification:** [`SPEC.md`](SPEC.md) · **Design & rationale essay:** [A Terminal Protocol for Multi-Viewport Sessions (OSC 7588)](https://blog.yibo.si/posts/multi-viewport-sessions-osc7588/)

## Live Example

![OSC 7588 live simultaneous dual-viewport demo](assets/example-dual-viewport.gif)

> **Full-resolution downloads:** [1080p 30fps MP4 video (`example-dual-viewport.mp4`, 640 KB)](assets/example-dual-viewport.mp4) · [Static 2× PNG (`example-dual-viewport.png`)](assets/example-dual-viewport.png)

A single `omp` process running inside one GoRex session simultaneously renders a `140×40` dark desktop surface and a `45×25` light mobile surface over one PTY — demonstrating live synchronized typing, independent phone resizing (`45 → 54 → 64 → 52 → 36 → 45` cols with `0` bytes redrawn on desktop), and live per-viewport light/dark theme switching.

## Why OSC 7588?

A POSIX PTY exposes a single `struct winsize` and one unframed `stdout` byte stream because traditional programs lay out text on the producer side before emitting ANSI bytes.

When a desktop window (`140×40`, dark theme) and a phone (`45×25`, light theme) attach to the same session at once, every existing workaround breaks down:

- **Pick one size**: either the phone clips/scales unreadably, or the desktop collapses to 45 columns.
- **Shadow client reflow**: breaks full-screen TUIs, fixed-width tables, box drawing, and SGR mouse coordinates.
- **Out-of-band sockets**: break across plain `ssh`, `docker exec`, and jump hosts without extra port forwarding.

**OSC 7588 (MVS)** is a **multiplexer and multi-client session-server protocol** (for GoRex, Zellij, WezTerm mux, tmux, and web/mobile SSH gateways) that solves this in-band over the single PTY file descriptor. One application keeps one shared UI state and emits independent, raw VT frames per attached client, while the host routes input back tagged with its source viewport ID.

> **Note for terminal emulators:** Single-viewport terminal emulators (Ghostty, Kitty, Alacritty, iTerm2, Foot) do **not** need to implement MVS — they only need to ignore unrecognized `OSC 7588` sequences per standard VT500 OSC handling, and applications fall back to single-PTY mode in one round trip.

```text
Application (shared UI state + per-viewport layout/renderer)
  |-- stdout: OSC 7588 begin..end + raw VT bytes -------->|
  |<-- stdin: OSC 7588 vp / rm / sync / in + input -------| PTY (1 fd, SSH-safe)
                                                          v
                             Host (VT-aware scanner + per-viewport surfaces)
                              ├── vp "k7m2x9" (140x40, focus=1) ──► Desktop window
                              ├── vp "p4q8n1" (45x25, light)    ──► Mobile / Web client
                              └── surface 0   (fallback/stderr) ──► Legacy screen
```

## 30-Second Wire Preview (`v=0:rev=2`)

Ten flat, disjoint commands (`?`, `enter`, `leave`, `begin`, `end` vs `cap`, `vp`, `rm`, `sync`, `in`) with `OSC 75xx`-style `:` key-value separation and 7-bit `ST` termination (receivers accept both `ST` and `BEL`):

```text
# 1-RTT DA1-fenced capability probe (zero env tokens, SSH-safe)
App  -> Host: ESC]7588;?;v=0:rev=2 ST CSI c
Host -> App:  ESC]7588;cap;v=0:rev=2:tok=9fA2kL7mQp3x:max_frame=4194304 ST
Host -> App:  CSI ? 62 ; 22 c

# Enter MVS lease with challenge token and receive live viewports
App  -> Host: ESC]7588;enter;tok=9fA2kL7mQp3x:v=0:rev=2:gen=1 ST
Host -> App:  ESC]7588;vp;id=k7m2x9:c=140:r=40:vis=1:focus=1:theme=dark:img=1 ST
Host -> App:  ESC]7588;vp;id=p4q8n1:c=45:r=25:vis=1:focus=0:theme=light:img=0 ST
Host -> App:  ESC]7588;sync;gen=1 ST

# Emit raw VT frames per viewport (buffered, optional c/r stale-frame guard, atomic on end)
App  -> Host: ESC]7588;begin;id=k7m2x9:c=140:r=40 ST <140x40 VT> ESC]7588;end ST
App  -> Host: ESC]7588;begin;id=p4q8n1:c=45:r=25 ST <45x25 VT>  ESC]7588;end ST

# Sticky source-tagged input (emitted only when the active device changes)
Host -> App:  ESC]7588;in;id=p4q8n1 ST CSI < 64 ; 20 ; 12 M

# Cleanly release MVS before exit (or before suspend / $EDITOR)
App  -> Host: ESC]7588;leave;tok=9fA2kL7mQp3x ST
```

## Design Highlights

- **1-RTT zero-timeout fallback**: `?` fenced by `CSI c` (`DA1`) degrades cleanly on legacy terminals and single-grid multiplexers.
- **Challenge-response lease token (`tok`)**: Requires no environment-variable secret (plain `ssh` and `docker exec` work unchanged), while host-issued per-lease `tok` nonces defeat blind stdout injection (`cat`/`curl`), line-editor TOCTOU (ZLE/Readline/PSReadLine), and frame-breakout `leave` spoofing.
- **Raw VT payloads**: No Base64 inflation; frames stay `OPOST`/`ONLCR`-safe, buffer atomically up to `max_frame` (`4 MiB`), support `c`/`r` stale-frame dropping on `begin`, and enforce `500 ms` idle / `5 s` total timeouts.
- **Per-device isolation**: Independent dimensions (`1..4096`), scroll position, selection, SGR mouse hit-testing, dark/light theme, `vis=0` render pausing, and Kitty graphics capability (`img=0|1`).
- **Crash-safe & hardened**: 2-state lease (`LEGACY` ↔ `ACTIVE`), synchronous `tcgetpgrp` + raw-mode guards locally, remote `CSI ? 47/1047/1049 l` / `OSC 133` / `RIS` teardown over SSH, stateful per-client input filtering across read boundaries, and surface-`0` sticky-mode reset on abnormal teardown.

## How OSC 7588 Compares

| Approach | Per-client layout (`140×40` + `45×25`) | Full-screen TUI & SGR mouse | Per-client `theme` / `img` / `vis` | Plain `ssh` / `docker exec` | Openness |
| --- | --- | --- | --- | --- | --- |
| **Single-grid multiplexers** (`tmux`, `screen`, `Zellij`, `WezTerm` mux) | No — one shared PTY `winsize` (`smallest`, `largest`, or `latest`) | Accurate only at the chosen size; other clients clip or pad | No (single shared PTY stream) | Yes | Open source |
| **Client-side reflow / independent scrollback** (emulator reflow, Rex multiplayer scrollback) | Partial — reflows text or scrollback, not app-level layout | Breaks box-drawing, fixed tables, and SGR mouse coordinates on width mismatch | Partial — client styling only; app cannot adapt output | Varies | Mixed (open emulators to closed-source stacks) |
| **Out-of-band RPC / companion sockets** (custom IPC, web bridges) | Yes (app-specific) | Yes (non-VT custom UI) | Yes | No (needs extra sockets or port forwarding) | App-specific |
| **OSC 7588 (MVS)** | **Yes** — app emits native VT frames per viewport | **Yes** — per-viewport geometry & source-tagged `in` input | **Yes** (`theme`, `img`, `vis`, `focus`, `px`) | **Yes** — 1 PTY fd, zero env tokens, 1-RTT `DA1` fallback | **Public domain (CC0 1.0)** |

> **Complementary, not competing:** Single-layer terminal/multiplexer architectures (WezTerm, Zellij 0.46's built-in terminal, GoRex, or `libghostty`-based clients) solve double-parsing between PTY and renderer; session-level protocols like [OSC 7501](https://mitchellh.com/writing/program-status-osc7501) add semantic status signaling (and OSC 7588 shares the `OSC 75xx` colon-separated `k=v:k=v` and `75xx;?` wire conventions). OSC 7588 addresses the orthogonal single-`winsize` PTY bottleneck so any supporting multiplexer/session-server and TUI can render native multi-device viewports simultaneously.

## Community Context & Related Discussions

### Active OSC 7588 RFC Threads
- [Ghostty Discussions #15566 — RFC: OSC 7588 (Multi-Viewport Surface Protocol)](https://github.com/ghostty-org/ghostty/discussions/15566) — terminal emulator & `libghostty-vt` protocol design discussion.
- [oh-my-pi #22396 — RFC(tui): multi-viewport rendering over a single PTY via OSC 7588 (MVS)](https://github.com/can1357/oh-my-pi/issues/22396) — coding-agent TUI (`packages/tui`) multi-viewport integration proposal.

OSC 7588 grew out of long-standing multi-device multiplexer pain points and recent community discussions on terminal architecture and open protocols:

### Multi-Client & Multi-Device Sizing
- [Zellij #4253 — Independent Per-Client Layout Rendering in Shared Sessions (Multi-Device Support)](https://github.com/zellij-org/zellij/issues/4253) — desktop + mobile/tablet shared-session layout constraints.
- [Zellij #3111 — Mob programming with different resolutions](https://github.com/zellij-org/zellij/issues/3111) — multi-client resolution mismatches in shared terminal sessions.
- [tmux Wiki FAQ](https://github.com/tmux/tmux/wiki/FAQ) — single-grid client sizing trade-offs (`window-size`: `smallest`, `largest`, `latest`).
- [WezTerm Multiplexing](https://wezterm.org/multiplexing.html) — integrated terminal + multiplexer domains that avoid double-parsing while sharing a single PTY grid per pane.

### Terminal Multiplexer Architecture & Open Protocols
- [Superlogical — Rex is now available to everyone](https://www.superlogical.com/updates/rex-available-to-everyone) ([Hacker News discussion](https://news.ycombinator.com/item?id=50749139)) — Rex launch and broader debate on native clients, remote persistence, and multiplexer design.
- [Zellij — Our position on Rex and Superlogical](https://zellij.dev/news/rex-closed-source/) & [Zellij 0.46: built-in terminal, attention inbox, session previews](https://zellij.dev/news/terminal-inbox-session-previews/) ([HN](https://news.ycombinator.com/item?id=50452313)) — open-ecosystem response highlighting single-layer built-in terminals and rapid adoption of open OSC protocols.
- [Changelog — If Mitchell Hashimoto succeeds, Tmux & Zellij will disappear](https://www.youtube.com/watch?v=o-qtso47ECk) — discussion of structural limits in traditional nested multiplexers.
- [Mitchell Hashimoto — A Terminal Protocol for Program Status (OSC 7501)](https://mitchellh.com/writing/program-status-osc7501) ([Hacker News discussion](https://news.ycombinator.com/item?id=49984159)) — `OSC 75xx` program-status protocol sharing the colon-separated `k=v:k=v` and `75xx;?` wire conventions.

## Try It

Run the zero-dependency Python 3 reference client ([`examples/demo.py`](examples/demo.py)) to test any OSC 7588 `v=0:rev=2` host implementation or verify 1-RTT fallback in a legacy terminal:

```bash
python3 examples/demo.py
```

- In an OSC 7588 host: wide viewports (`cols >= 80`) render a 2-column scrollable log + live viewport metadata panel, narrow viewports (`cols < 80`) switch to a compact 1-column layout, each viewport honors `theme=dark|light`, mouse wheel / `Up`/`Down` scrolls only the originating `in` viewport, typing updates the shared bottom bar everywhere, and `q` / `Ctrl-C` cleanly emits `leave;tok=...`.
- In any non-MVS terminal: the `DA1`-fenced `?` probe falls back in one round trip and exits cleanly with zero escape garbage.

## Minimal SDKs

Drop-in, zero-dependency Draft `0.2` (`v=0:rev=2`) SDKs backed by a shared conformance suite ([`sdk/conformance/vectors.json`](sdk/conformance/vectors.json)):

- **TypeScript**: [`sdk/ts/osc7588.ts`](sdk/ts/osc7588.ts) — `node --experimental-strip-types --test sdk/ts/osc7588.test.ts` (or `bun test sdk/ts/osc7588.test.ts`)
- **Rust**: [`sdk/rust/src/lib.rs`](sdk/rust/src/lib.rs) — `cargo test --manifest-path sdk/rust/Cargo.toml --offline`
- **Go**: [`sdk/go/osc7588.go`](sdk/go/osc7588.go) — `cd sdk/go && go test -v ./...`

Zero-side-effect fallback example (TypeScript):

```ts
import { Session } from "./sdk/ts/osc7588.ts";

const mvs = new Session();
process.stdout.write(mvs.probe()); // ESC]7588;?;v=0:rev=2 ST + CSI c (DA1)

// Feed stdin chunks until DA1 settles:
mvs.feed(stdinChunk);
if (mvs.supported) {
  process.stdout.write(mvs.enter({ gen: 1n }));
  for (const vp of mvs.viewports.values()) {
    process.stdout.write(mvs.frame(vp.id, render(vp), { cols: vp.cols, rows: vp.rows }));
  }
  process.stdout.write(mvs.leave());
} else if (mvs.supported === false) {
  // Unsupported terminal: enter()/leave() emit "", frame() returns raw payload untouched
  process.stdout.write(mvs.frame("k7m2x9", renderSinglePty()));
}
```

## Reference Implementations & Status

- **Specification**: Draft Revision `0.2` (`v=0, rev=2`) ([`SPEC.md`](SPEC.md)). Issues and PRs from multiplexer, session-server, and TUI maintainers are welcome before freezing `v=1`.
- **Reference Host**: [GoRex](https://gorex.uk/) (Session Server + Desktop, Remote Host, iOS, and Web clients).
- **Reference Client**: `omp` (`pi-tui`) multi-viewport TUI prototype verified end-to-end against GoRex over real PTYs.

## License

Dedicated to the public domain under [CC0 1.0 Universal](LICENSE) so any multiplexer, session server, or TUI library can adopt OSC 7588 freely.
