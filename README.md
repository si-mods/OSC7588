# OSC 7588 — Multi-Viewport Surface Protocol (MVS)

**Status:** Draft (`v=0`) — open for feedback from terminal emulator, multiplexer, and TUI maintainers before freezing `v=1`.

> **Read the full specification:** [`SPEC.md`](SPEC.md)

## Live Example

![OSC 7588 live simultaneous dual-viewport render](assets/example-dual-viewport.png)

A single `omp` process running inside one GoRex session simultaneously renders a `140×40` dark desktop surface and a `45×25` light mobile surface over one PTY. Both clients share one live composer and application state while each viewport lays out text, borders, and dark/light palettes natively at its own dimensions.

## Why OSC 7588?

A POSIX PTY exposes a single `struct winsize` and one unframed `stdout` byte stream because traditional programs lay out text on the producer side before emitting ANSI bytes.

When a desktop window (`140×40`, dark theme) and a phone (`45×25`, light theme) attach to the same session at once, every existing workaround breaks down:

- **Pick one size**: either the phone clips/scales unreadably, or the desktop collapses to 45 columns.
- **Shadow client reflow**: breaks full-screen TUIs, fixed-width tables, box drawing, and SGR mouse coordinates.
- **Out-of-band sockets**: break across plain `ssh`, `docker exec`, and jump hosts without extra port forwarding.

**OSC 7588 (MVS)** solves this in-band over the single PTY file descriptor. One application keeps one shared UI state and emits independent, raw VT frames per attached client, while the host routes input back tagged with its source viewport ID.

```text
Application (shared UI state + per-viewport layout/renderer)
  |-- stdout: OSC 7588 f;begin..f;end + raw VT bytes --->|
  |<-- stdin: OSC 7588 vp/* + in;src + input bytes ------| PTY (1 fd, SSH-safe)
                                                         v
                            Host (VT-aware scanner + per-viewport surfaces)
                             ├── vp "k7m2x9" (140x40, focus=1) ──► Desktop window
                             ├── vp "p4q8n1" (45x25, touch=1)  ──► Mobile / Web client
                             └── surface 0   (fallback/stderr) ──► Legacy screen
```

## 30-Second Wire Preview

All control messages use strict 7-bit `ST`-terminated `OSC 7588`:

```text
# 1-RTT DA1-fenced capability probe (zero env tokens, SSH-safe)
App  -> Host: ESC]7588;cap;q ST CSI c
Host -> App:  ESC]7588;cap;r;v=0;max=16;max_frame=4194304;feat=vis,focus,px,touch,theme,img ST
Host -> App:  CSI ? 62 ; 22 c

# Enter MVS lease and receive live viewports
App  -> Host: ESC]7588;mode;enter;alt=1;gen=1 ST
Host -> App:  ESC]7588;vp;add;id=k7m2x9;c=140;r=40;vis=1;focus=1;theme=dark;img=1 ST
Host -> App:  ESC]7588;vp;add;id=p4q8n1;c=45;r=25;vis=1;focus=0;touch=1;theme=light;img=0 ST
Host -> App:  ESC]7588;vp;sync;alt=1;gen=1 ST

# Emit raw VT frames per viewport (buffered & atomic on f;end)
App  -> Host: ESC]7588;f;begin;id=k7m2x9;seq=1;full=1 ST <140x40 VT> ESC]7588;f;end;id=k7m2x9;seq=1 ST
App  -> Host: ESC]7588;f;begin;id=p4q8n1;seq=1;full=1 ST <45x25 VT>  ESC]7588;f;end;id=p4q8n1;seq=1 ST

# Stateful source-tagged input (emitted only when the active device changes)
Host -> App:  ESC]7588;in;src;id=p4q8n1 ST CSI < 64 ; 20 ; 12 M

# Cleanly release MVS before exit
App  -> Host: ESC]7588;mode;leave ST
```

## Design Highlights

- **1-RTT zero-timeout fallback**: `cap;q` fenced by `CSI c` (`DA1`) degrades cleanly on legacy terminals and multiplexers.
- **SSH & container friendly**: requires no environment-variable secret token; local POSIX hosts gate activation on raw mode (`!ICANON && !ECHO`) to block `cat`/`curl` dumps.
- **Raw VT payloads**: no Base64 inflation; frames stay `OPOST`/`ONLCR`-safe and buffer atomically up to `4 MiB` (`500 ms` timeout).
- **Per-device isolation**: independent width/height, scroll position, selection, SGR mouse hit-testing, dark/light theme, `vis=0` render pausing, and Kitty graphics capability (`img=0|1`).
- **Crash-safe**: synchronous `tcgetpgrp` + `termios` guards locally, shell-integration markers (`OSC 133`) over SSH, and abnormal-teardown surface-`0` mode reset so `SIGKILL` never wedges the shell.

## Reference Implementations & Status

- **Specification**: Draft `v=0` ([`SPEC.md`](SPEC.md)). Issues and PRs from terminal, multiplexer, and TUI maintainers are welcome before freezing `v=1`.
- **Reference Host**: [GoRex](https://github.com/si-mods/gorex) (Session Server + Desktop, Remote Host, iOS, and Web clients).
- **Reference Client**: `omp` (`pi-tui`) multi-viewport TUI prototype verified end-to-end against GoRex over real PTYs.

## License

Dedicated to the public domain under [CC0 1.0 Universal](LICENSE) so any terminal emulator, multiplexer, or TUI library can adopt OSC 7588 freely.
