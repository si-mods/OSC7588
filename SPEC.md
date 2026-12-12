# OSC 7588 — Multi-Viewport Surface Protocol (MVS)

**Status:** Draft
**Wire Version:** `v=0, rev=2`
**Spec Revision:** `0.2`
**License:** CC0-1.0 Universal

## 1. Conventions, Scope, and Versioning

The key words **MUST**, **MUST NOT**, **REQUIRED**, **SHALL**, **SHALL NOT**, **SHOULD**, **SHOULD NOT**, **RECOMMENDED**, **MAY**, and **OPTIONAL** in this document are to be interpreted as described in RFC 2119.

### Target Scope

OSC 7588 is a **multiplexer and multi-client session-server protocol** for hosts that attach multiple independent clients (desktop windows, mobile/tablet apps, web views, secondary monitors) to one shared PTY session — such as GoRex, Zellij, WezTerm mux, tmux, and web/mobile SSH gateways.

**Single-viewport terminal emulators** (Ghostty, Kitty, Alacritty, iTerm2, Foot, etc.) do **NOT** need to implement MVS. A non-MVS terminal only needs to ignore unrecognized `OSC 7588` sequences safely under standard VT500 OSC handling; applications automatically fall back to single-PTY output in one round trip.

OSC 7588 adopts the `OSC 75xx` wire conventions (colon-separated `k=v:k=v` parameters and `75xx;?` capability probing used by `OSC 7501` / `7502`) to keep parser behavior familiar across tools, while addressing the orthogonal multi-client PTY framing layer.

### Versioning Model (`v`, `rev`, `feat`)

- **`v` (major wire version)**: Breaking wire major negotiated in 1 RTT via `?` → `cap`. Applications advertise supported majors in `?` (e.g., `v=0` or `v=1,2`); the host selects one `v` in `cap`.
- **`rev` (revision within a major)**:
  - For pre-freeze drafts (`v=0`), `rev` is **REQUIRED** and both peers **MUST** match `rev` exactly (`v=0:rev=2` for this document). A peer advertising a different `rev` under `v=0` **MUST** be treated as unsupported.
  - For frozen majors (`v >= 1`), `rev` defaults to `0` when omitted and is **strictly additive and backward-compatible**; peers **MUST NOT** reject a higher or lower `rev` within the same `v >= 1`.
- **`feat` (optional extensions)**: Comma-separated lowercase tokens (`[a-z0-9_-]+`) reserved for future optional capabilities. Omitted/empty in `v=0:rev=2` and baseline `v=1:rev=0`.

### Revision History

- **`0.2` (`v=0, rev=2`)**: Flattened command set to 10 disjoint commands (`?`, `enter`, `leave`, `begin`, `end`, `cap`, `vp`, `rm`, `sync`, `in`) with `:` key-value separation aligned to `OSC 75xx`; added `tok` challenge-response lease token to eliminate blind/TOCTOU injection across local POSIX, Windows, and SSH; simplified lease machine to 2 states (`LEGACY` ↔ `ACTIVE`); accepted VT500 `BEL` alongside 7-bit `ST` on receive; raised grid bounds to `1..4096`; added optional paired `c`/`r` stale-frame guard on `begin`; added full OSC side-effect scoping matrix, stateful client-input filtering, paste caps, and privacy guidance.
- **`0.1` (`v=0, rev=1`)**: Initial two-token (`<group>;<verb>`) draft prototype.

## 2. Motivation

A POSIX PTY exposes one `struct winsize` and one unframed `stdout` byte stream. When a wide desktop window (`140×40`, dark theme) and a narrow phone (`45×25`, light theme) attach to the same terminal session, the host must choose a single grid:

- Clipping or scaling the wide grid makes mobile unreadable.
- Shrinking the PTY to the narrow grid wastes desktop space.
- Client-side shadow reflow breaks full-screen TUIs, fixed-width tables, box drawing, and SGR mouse coordinates.

Modern TUI frameworks already separate application state from viewport layout and painting. **OSC 7588 (MVS)** lets a single program render independent, width-matched frames for every attached client over the existing PTY file descriptor, with no auxiliary sockets, environment-variable secrets, or SSH port forwarding.

## 3. Architecture and Terminology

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

- **Host**: Multiplexer or multi-client session server owning the PTY master and one or more attached client views.
- **Application**: TUI program running on the PTY slave that emits framed output and consumes source-tagged input.
- **Viewport**: One attached client view identified by a host-assigned opaque `id` (`vp-id`, never `"0"`).
- **Surface**: The host-side virtual terminal state (`surfaces[id]`) backing one viewport.
- **Surface `0`**: The legacy PTY screen. Out-of-frame bytes (such as shell output or stray `stderr`) route to surface `0` and never corrupt active surfaces.
- **Canonical Surface**: The `focus=1` & `vis=1` viewport, or else the most recently added/updated `vis=1` viewport, or else surface `0`. Used for screenshots, text capture, and mirroring to legacy or overflow clients.
- **Lease**: The application's active MVS session (`LEGACY` or `ACTIVE`), authenticated by a per-lease host nonce `tok`.

## 4. Wire Format and Grammar

All control messages use 7-bit `OSC 7588` with a flat command token and colon-separated `key=value` parameters:

```abnf
msg        = ESC "]" "7588;" cmd [ ";" kv-list ] ST
ESC        = %x1B
ST         = ESC "\"
cmd        = "?" / 1*( ALPHA-LO / DIGIT / "_" / "-" )
kv-list    = kv *( ":" kv )
kv         = key "=" value
key        = 1*( ALPHA-LO / DIGIT / "_" / "-" )
value      = 1*( %x21-39 / %x3C-7E )   ; visible ASCII excluding ':', ';', and whitespace
vp-id      = 6*32( ALPHA / DIGIT / "." / "_" / "-" )
tok        = 8*32( ALPHA / DIGIT / "_" / "-" )
uint       = "0" / ( %x31-39 *DIGIT )  ; canonical base-10, NO leading zeros, NO sign
ALPHA      = %x41-5A / %x61-7A
ALPHA-LO   = %x61-7A
DIGIT      = %x30-39
```

### Parsing Rules

1. **VT500-compatible termination**:
   - Senders **MUST** emit 7-bit `ESC ] 7588;... ESC \` (`ST`) and **MUST NOT** include whitespace around `;`, `:`, or `=`.
   - Receivers **MUST** recognize 7-bit `ESC ] 7588;` and **MUST** accept both 7-bit `ST` (`0x1B 0x5C`) and `BEL` (`0x07`) as terminators (matching standard VT500 `osc_dispatch` and `OSC 7501`/`7502`).
   - Receivers **MUST** abort incomplete sequences on `CAN` (`0x18`), `SUB` (`0x1A`), or an unexpected `ESC` (restarting ESC parsing at that `ESC`).
   - Receivers **MUST NOT** treat `0x9C` or `0x9D` as C1 terminator or abort bytes — they are valid UTF-8 continuation bytes.
2. **Control body size limit**: The control body (all bytes between `ESC ] 7588;` and the terminator) **MUST NOT** exceed `4096` bytes. If a control body exceeds `4096` bytes, the receiver **MUST** discard buffered bytes and enter drop mode until `ST`, `BEL`, `CAN`, `SUB`, or an unexpected `ESC`.
3. **Key-value parsing & global validation**:
   - If `;` follows `cmd`, `kv-list` **MUST** be non-empty. Each `kv` splits on the first `=`.
   - Receivers **MUST** reject any message containing duplicate keys, missing `=`, empty keys/values, invalid key/value characters, or non-canonical integers (e.g. leading zeros `080`/`01`, signs `+1`/`-1`, or whitespace).
   - Receivers **MUST** validate **all known keys globally** on every command (including unknown commands), and **MUST** ignore unknown keys, unknown `feat` tokens, and unknown commands for forward compatibility.
4. **Scalar bounds**:
   - `v`: on `?`, a comma-separated list of `1..8` canonical `uint32` values (`0..4294967295`, e.g., `v=0` or `v=1,2`); on `cap`, `enter`, and any other command, a single canonical `uint32`.
   - `rev`: canonical `uint32` (`0..4294967295`). Defaults to `0` when omitted on `v >= 1`; **REQUIRED** and equal to `2` for draft `v=0`.
   - `tok`: `8..32` characters matching `[A-Za-z0-9_-]`, generated with at least `64` bits of CSPRNG entropy.
   - `max_frame`: positive canonical `uint32` (`1..4294967295`; default `4194304` = `4 MiB` when omitted).
   - `feat`: comma-separated non-empty lowercase tokens matching `[a-z0-9_-]+`.
   - `gen`: canonical `uint64` (`0..18446744073709551615`). Implementations in languages with IEEE-754 numbers (e.g., JavaScript/TypeScript) **MUST** store and compare `gen` as `BigInt` or canonical decimal strings, never `Number`.
   - `id`: `vp-id` (`6..32` chars matching `[A-Za-z0-9._-]`, `>= 64` bits of entropy). The literal `"0"` is reserved for surface `0` and programmatic input: `"0"` is **valid ONLY on `in` and `begin`** (so hosts parse `begin;id=0` and enter `DISCARD_FRAME` without leaking frame bytes to surface `0`), and **MUST** be rejected on `vp`, `rm`, `end`, and all other commands.
   - `c`, `r`: positive canonical `uint32` in `1..4096`. Whenever either `c` or `r` is present on `vp` or `begin`, **BOTH** `c` and `r` **MUST** be present.
   - `px`: `<w>x<h>` where `w` and `h` are positive canonical `uint32` (`1..4294967295`) total viewport pixel dimensions (matching `DECSET 2048`, not cell pixels).
   - `vis`, `focus`, `img`, `redraw`: `"0"` or `"1"`.
   - `theme`: `"dark"` or `"light"`.
5. **VT-state-aware stdout scanning**: Hosts scanning PTY stdout (and frame unwrappers) **MUST** use a VT500-compatible parser and recognize `OSC 7588`, `OSC 133;A`, `OSC 133;D`, `RIS` (`ESC c`), and `CSI ? 47/1047/1049 l` only in `GROUND` state — never inside DCS (`ESC P`), APC (`ESC _`), PM (`ESC ^`), SOS (`ESC X`), or other OSC strings. Per Paul Williams' VT500 state machine, an unexpected `ESC` inside DCS, APC, PM, or other OSC strings exits that string back to `ESCAPE` (meaning an embedded `ESC ] 7588;` WILL be parsed as a control sequence — reinforcing the §8 requirement that applications sanitize `ESC ] 7588;` from untrusted content); only ECMA-48 `SOS` (`ESC X`) ignores control bytes (`CAN`, `SUB`, `BEL`) and non-`ST` `ESC` bytes until `ST` (`ESC \`). Hosts **MUST** strip all `OSC 7588` envelopes before feeding surface VTs or forwarding streams to clients.

## 5. Capability Negotiation

1. **Probe**: After placing the PTY in raw mode (`!ICANON && !ECHO && (!ISIG || NOFLSH)` on POSIX; `ENABLE_VIRTUAL_TERMINAL_INPUT` with `!ENABLE_LINE_INPUT && !ENABLE_ECHO_INPUT` on Windows), the application writes:
   `ESC ] 7588;?;v=0:rev=2 ST` followed immediately by `CSI c` (`DA1`).
2. **Reply**: A supporting host replies *before* the `DA1` response:
   `ESC ] 7588;cap;v=0:rev=2:tok=<nonce>:max_frame=4194304 ST`
   followed by `CSI ? <params> c`.
3. **Ordering guarantee**: Hosts **MUST** enqueue `cap` and terminal-generated replies through one ordered, non-blocking PTY writer *before* feeding the chunk containing `CSI c` to surface `0` or attached clients, guaranteeing `DA1` cannot overtake `cap`.
4. **1-RTT fallback & DA1 parsing**: Unsupported terminals ignore `OSC 7588` and answer only `DA1`. Fallback completes in one RTT with no timeout wait. Applications **MUST** match DA1 responses with the required `?` private prefix (`ESC [ ? [0-9;]* c`) and **MUST** consume DA1 responses only while a probe is in flight; once the probe settles, subsequent DA1 sequences pass through normally. Applications operating over high-RTT links (e.g., `> 250 ms` SSH) **SHOULD** await DA1 settlement before committing to single-PTY mode. If a broken or filtering terminal never answers `DA1`, applications **SHOULD** enforce a bounded settlement deadline (e.g., `250 ms` locally or `1500 ms` on high-RTT links), abandon the probe on expiry, and remain in standard single-PTY `LEGACY` mode without blocking interactive startup.
5. **No environment token**: MVS requires no environment-variable secret so unmodified `ssh`, `docker exec`, and jump hosts pass it transparently; lease authentication uses the in-band `tok` returned by `cap`.
6. **Single-grid multiplexer prohibition**: Single-grid multiplexers (`tmux`, `screen`, `mosh`, `zellij`, `dtach`) **MUST NOT** pass `OSC 7588` through to an outer terminal (even when passthrough is enabled), unless the multiplexer itself implements MVS host multiplexing.

## 6. Command Reference

The 10 commands form two strictly disjoint sets (5 App → Host, 5 Host → App), preventing echoed control bytes from being misinterpreted in either direction.

### App → Host Commands

| Command | Required Params | Optional Params | Semantics |
| --- | --- | --- | --- |
| `?` | none | `v=<uint32 csv>` (def `1`), `rev=<uint32>` | Query host MVS capabilities (fenced immediately by `CSI c`). Draft `0.2` emits `v=0:rev=2`. |
| `enter` | `tok=<tok>` | `v=<uint32>`, `rev=<uint32>`, `gen=<uint64>` | Acquire or reacquire `ACTIVE` lease (also used on resume after suspend); host pushes live `vp` records then `sync`. |
| `leave` | `tok=<tok>` | none | Release lease to `LEGACY`, discard open frame, drop non-zero surfaces, resync clients to surface `0` (also used before suspend/`$EDITOR`). |
| `begin` | `id=<vp-id\|0>` | paired `c=<1..4096>`, `r=<1..4096>` | Begin buffered raw VT frame targeting `surfaces[id]`. If `c`/`r` are given and do not match `surfaces[id]`, host enters `DISCARD_FRAME`. |
| `end` | none | `id=<vp-id>` | Commit buffered frame atomically to `surfaces[id]` and attached client(s). Senders emit 0-arg `ESC ] 7588;end ST`; optional `id` is verified if present. |

### Host → App Commands

| Command | Required Params | Optional Params | Semantics |
| --- | --- | --- | --- |
| `cap` | `v=<uint32>`, `tok=<tok>` (`rev` req if `v=0`) | `rev=<uint32>`, `max_frame=<uint32>` (def `4194304`), `feat=<csv>` | Advertise negotiated version, lease token, frame byte limit, and optional features. |
| `vp` | `id=<vp-id>` | paired `c` & `r`, `px`, `vis` (def `1`), `focus` (def `0`), `theme`, `img` (def `0`), `redraw=1` | Idempotent viewport upsert and partial patch. New `id` requires `c`+`r` (ignored if missing) and initializes defaults; existing `id` updates only present keys. `focus=1` clears `focus` on all other viewports. `redraw=1` requests a full repaint. |
| `rm` | none | `id=<vp-id>` | With `id`: delete that viewport (and reset sticky `in` if it matched). Without `id`: delete **all** viewports and reset sticky `in` to `"0"` (also used for upgrade/teardown resets). |
| `sync` | none | `gen=<uint64>` | End viewport snapshot; echoes `gen` from `enter`. Reconciles live viewports (see §7). |
| `in` | `id=<vp-id\|0>` | none | Sticky input-source tag for subsequent stdin bytes (`id=0` for programmatic/CLI input). |

### Command Rules

- **Unique focus**: At most one viewport has `focus=1` at any time. Receiving `vp` with `focus=1` clears `focus` on all other viewports.
- **Partial-patch semantics**: `vp` on an existing `id` modifies only the keys present in that message. `vp` on an unknown `id` without both `c` and `r` **MUST** be ignored.
- **Unknown `id`**: Applications **MUST** ignore `rm` naming an unknown `id`.
- **Echo rejection**: Hosts **MUST** ignore Host → App commands (`cap`, `vp`, `rm`, `sync`, `in`) arriving on PTY stdout; applications **MUST** ignore App → Host commands (`?`, `enter`, `leave`, `begin`, `end`) arriving on stdin.

## 7. Lease State Machine & Token Security

OSC 7588 uses a **2-state lease machine** (`LEGACY` ↔ `ACTIVE`):

```text
LEGACY  ── enter(tok) ────────────► ACTIVE  (pushes live vp records + sync)
ACTIVE  ── enter(tok) ────────────► ACTIVE  (replaces lease, discards open frame, resends snapshot)
ACTIVE  ── leave(tok) / teardown ─► LEGACY  (discards open frame, drops non-zero surfaces, resyncs surface 0)
```

### Challenge-Response Token (`tok`)

1. When a host answers `?` (under the platform gates in §10), it generates or serves an unpredictable per-lease nonce `tok` (`>= 64`-bit entropy, `8..32` chars of `[A-Za-z0-9_-]`) in `cap`.
2. Both `enter` and `leave` **MUST** present the host's current `tok`. Any `enter` or `leave` carrying an absent or mismatched `tok` **MUST** be silently ignored.
3. Hosts **MUST** rotate `tok` on `leave`, abnormal teardown, and whenever a fresh `?` is answered in `LEGACY` state.
4. This challenge-response bind prevents:
   - **POSIX TOCTOU & raw-mode readers**: `cat`, `curl`, `git log`, `less`, ZLE, and Readline cannot activate or terminate MVS because they do not read and echo the host's fresh `tok`.
   - **Windows PSReadLine**: Even without `GetConsoleMode`, arbitrary stdout cannot forge `tok`.
   - **Frame-breakout `leave` injection**: Untrusted output printed inside a TUI cannot inject a valid `leave` without knowing `tok`.

### Suspend, Resume, and `sync` Reconciliation

- **Suspend / `$EDITOR` yield**: Applications emit `leave;tok=<tok>`, flush stdout (`tcdrain(1)` on POSIX), and then restore cooked mode before suspending (`SIGTSTP`) or spawning a child process (`$EDITOR`, subshell).
- **Resume**: On resume, applications re-enter raw mode, clear sticky surface-`0` modes, and send `enter;tok=<tok>` (or re-probe `?` if `tok` was rotated on `leave`, which is **RECOMMENDED** so each active session uses a fresh token).
- **Generation reconciliation & pipelined-`enter` race**:
  - When an application sends `enter` with `gen=<G>`, it records `pendingGen = G` and starts an empty `announced` set while keeping existing viewport state for reconciliation.
  - Each `vp` received while reconciling records its `id` in `announced`.
  - When `sync` arrives with `gen == pendingGen`, reconciliation completes: surviving `id`s keep their scroll/selection state, omitted `id`s are disposed (resetting `in` if disposed), and the application repaints surviving visible viewports cleanly.
  - If `sync` arrives with `gen != pendingGen` (or missing `gen` when `pendingGen` is set), the application **MUST** clear its in-progress `announced` set and keep waiting for `sync;gen=<pendingGen>`. This prevents `vp` records from an older pipelined `enter` from leaking into the newer snapshot's `announced` set.
- **Zero attached viewports**: If zero clients are attached on `enter`, the host **MUST** still emit `sync` (with zero `vp` messages). Removing the last viewport (`rm`) keeps the lease `ACTIVE`. While zero viewports exist, the application uses the underlying PTY `winsize` as fallback dimensions.
- **PTY discipline**:
  - Applications **MUST** disable `ISIG` (or set `NOFLSH`) while `ACTIVE` so `Ctrl-C`/`Ctrl-Z` do not flush queued `vp`/`in` bytes.
  - Applications **MUST** emit `leave` and drain stdout (`tcdrain(1)` on POSIX) *before* restoring cooked/echo mode.
  - Applications **SHOULD** clear sticky surface-`0` modes (`DECSET 2048`, `2031`, `1004`, `2004`, and Kitty keyboard `CSI = 0 ; 1 u` / `CSI < u`) immediately before `enter` so surface `0` stays clean if the process dies via `SIGKILL`.
  - While `ACTIVE`, the host tracks only the canonical viewport on the fallback PTY `winsize` and suppresses non-canonical `SIGWINCH` churn.

## 8. Surface VT Contract, Framing, and Side-Effect Scoping

### Surface State and Normative Full-Frame Reset Contract

1. **Pure `c×r` visible surfaces**: Every host **MUST** back each active viewport with a clean `c×r` alternate-screen surface (zero scrollback in core `v=0:rev=2`, cursor `1,1`, SGR `0`, autowrap on).
2. **Normative full-frame VT reset**: On each viewport's initial frame and whenever responding to `vp;...redraw=1` or a resize, applications **SHOULD** begin the frame payload with a deterministic VT reset prelude:
   - Reset SGR attributes (`CSI 0 m`)
   - Reset scroll margins (`CSI r`)
   - Disable origin mode (`CSI ? 6 l`)
   - Move cursor home (`CSI H`, clearing pending wrap)
   - Set desired per-viewport input modes (`DECSET 1000/1002/1006`, `2004`, `DECCKM`)
   - Use **idempotent** Kitty keyboard mode (`CSI = <flags> ; 1 u`) rather than stack-pushing `CSI > <flags> u`, preventing stack overflow across repeated redraws. Hosts **MUST** support per-surface `CSI = <flags> ; 1 u` and `CSI > <flags> u`.
3. **Queries forbidden inside frames**: Applications **MUST NOT** emit terminal capability queries (`DA1`, `CPR`, `DECRQM`, `OSC 10/11/?`, or Kitty graphics `q=0`) inside `begin..end`. Kitty graphics inside frames **MUST** set `q=2` (quiet) and isolate image IDs (`i=`) per surface VT.
4. **Graphics memory cap & overflow client mirroring**:
   - Hosts supporting `img=1` **MUST** enforce an aggregate session graphics memory cap across all surfaces (RECOMMENDED: `16 MiB`), evicting oldest images per surface or globally before exceeding the budget.
   - When attached clients exceed the host's internal surface cap (RECOMMENDED default `16`, hard cap `32`), overflow clients **SHOULD** mirror the canonical surface rather than failing attach. If the canonical surface has `img=1` while an overflow client has `img=0`, the host **SHOULD** strip or substitute Kitty graphics placements (`U+10EEEE` placeholders) when mirroring to the `img=0` overflow client so it does not render broken placeholder glyphs.
5. **Reply and report filtering**: While `ACTIVE`, hosts **MUST** suppress headless-VT query replies for non-zero surfaces, strip client-generated terminal replies, suppress raw `CSI I`/`CSI O` focus reports (`vp` `focus` supersedes them), and filter `CSI 48;...t` (`DECSET 2048`) resize reports.

### OSC Side-Effect Scoping Matrix

| Sequence | Meaning | Inside `begin..end` Frame | Outside Frame (Surface `0`) |
| --- | --- | --- | --- |
| `OSC 0`, `OSC 2` | Window / icon title | Session-wide | Session-wide |
| `OSC 4`, `10`–`12`, `104`, `110`–`112` | Palette & dynamic foreground/background/cursor colors | Viewport-scoped (queries `?` forbidden) | Surface `0` / session default |
| `OSC 7` | Current working directory | Session-wide | Session-wide |
| `OSC 8` | Hyperlinks | Viewport-scoped (state isolated per surface VT) | Surface `0` |
| `OSC 9`, `OSC 777` | Desktop notifications | Session-wide (host rate-limited) | Session-wide |
| `OSC 9;4` | Progress bar state | Session-wide | Session-wide |
| `OSC 52` | Clipboard write (queries forbidden inside frame) | Viewport-scoped (target viewport policy) | Surface `0` |
| `OSC 99` | Kitty desktop notifications | Session-wide (host rate-limited; no query replies) | Session-wide |
| `OSC 133` | Shell integration (`A`/`B`/`C`/`D`) | Ignored / not expected inside frame | Surface `0` (`A`/`D` trigger remote teardown) |
| `OSC 7501` | Program status | Session-wide | Session-wide |
| `DECSCUSR` (`CSI Ps SP q`) | Cursor shape | Viewport-scoped | Surface `0` |
| `BEL` (`0x07` standalone in `GROUND`) | Audible / visual bell | Viewport-scoped (target viewport alert) | Surface `0` |

### Buffered Atomic Framing

- Frame payloads are raw, unescaped VT bytes (resilient to `OPOST`/`ONLCR` translation).
- Hosts **MUST** buffer bytes between `begin` and `end` up to `max_frame` (default `4194304` bytes / `4 MiB`) and commit the buffer atomically to `surfaces[id]` and attached client(s) on `end` (if `end` carries optional `id`, it **MUST** match the open frame's `id`).
- Hosts **SHOULD** wrap each committed frame in `CSI ? 2026 h` ... `CSI ? 2026 l` when delivering to clients; nested `CSI ? 2026 h/l` inside the payload **MUST NOT** cause premature flushes.
- **Stale pre-resize frame drop**: If `begin` includes optional paired `c` & `r` and they do not match `surfaces[id]`'s current dimensions, the host **MUST** transition directly to `DISCARD_FRAME` until `end` (avoiding torn pre-resize renders).
- **Error isolation (`DISCARD_FRAME`)**:
  - An orphan `end` (no open frame) **MUST** be ignored.
  - `begin;id=0` or `begin` targeting an unknown `id` **MUST** enter `DISCARD_FRAME` until `end` or abort so payload bytes **NEVER** leak onto surface `0`.
  - Any non-`end` `OSC 7588` control arriving mid-frame (including a nested `begin`, `enter`, or malformed `OSC 7588`), `max_frame` overflow, or mismatched `end;id=<other>` **MUST** discard the buffered payload and keep the frame in `DISCARD_FRAME` until `end` (never leaking trailing bytes to surface `0`).
  - **Timeouts**: Hosts **MUST** enforce both a `500 ms` inter-chunk idle timeout and a `5 s` total frame duration timeout. On timeout, the host discards buffered bytes and transitions the open frame to `DISCARD_FRAME` until `end` (or lease teardown).
- **Application output hygiene**: Applications **MUST** sanitize `ESC ] 7588;` from any untrusted text before placing it inside a frame, **MUST** serialize stdout writes with a lock so concurrent threads/tasks never interleave frames, and **SHOULD** redirect or silence `stderr` while `ACTIVE` so stray log bytes never interleave inside an open frame.

## 9. Input Routing, Filtering, and Paste Hardening

- **`in;id=<id>`**: Sticky input-source tag emitted only when the originating viewport changes (`id=0` for programmatic/CLI input). Hosts **MUST** reset their cached `lastInputSrc` on `enter`, `rm` (matching `id` or bare `rm`), and whenever the active source transitions `vis=1` → `vis=0`, emitting a fresh `in` before the next input byte.
- **Stateful per-client input filter (ALL states)**: Hosts **MUST** run a stateful per-client streaming filter across arbitrary read boundaries that strips client-originated `ESC ] 7588;` sequences (through `ST`/`BEL`/`CAN`/`SUB`/unexpected `ESC`) in **ALL** lease states — including `LEGACY` — so a rogue or misbehaving client cannot spoof `cap`, `vp`, `rm`, `sync`, or `in` to the application.
- **Atomic sequence boundaries**: Hosts **MUST** track client input boundaries (complete UTF-8 runes, CSI/SS3/OSC/DCS sequences, and bracketed pastes) and defer `in` switches or `vp`/`rm`/`sync` controls until a clean boundary (with a `100 ms` timeout for truncated ESC/UTF-8 sequences).
- **Bracketed paste hardening**:
  - Inside an active bracketed paste (`CSI 200 ~ ... CSI 201 ~`), hosts **MUST** strip embedded `CSI 201 ~` and `ESC ] 7588;` sequences from pasted content before forwarding.
  - Hosts **MUST** enforce a hard total paste duration cap (RECOMMENDED: `10 s`) and byte cap (RECOMMENDED: `1 MiB`). On cap expiration or client disconnect during an open paste, the host **MUST** emit `CSI 201 ~` to close the paste cleanly *before* switching `in` or emitting `vp`/`rm` controls.
  - Applications using bracketed paste **MUST** also bypass paste accumulation for `ESC ] 7588;` control sequences (defense in depth).

## 10. Crash Recovery and Platform Notes

- **Local POSIX PTYs**:
  - Before answering `?`, accepting `enter`, or performing *every* Host → App `OSC 7588` write, the host **MUST** synchronously verify the foreground process group (`tcgetpgrp` matches `ownerPGID`), raw-mode discipline (`!ICANON && !ECHO && (!ISIG || NOFLSH)`), and that the foreground PGID is not the login/interactive shell's own PGID (rejecting shell-owned `enter` from ZLE/Readline/fish line editors).
  - Backed by a `100 ms` active-only watchdog. Any mismatch immediately tears down MVS to `LEGACY` before writing, preventing `vp`/`in` bytes from leaking into a shell prompt.
  - Applications **SHOULD** call `tcdrain(1)` after writing `leave` and before calling `tcsetattr` to restore cooked mode.
- **Abnormal teardown mode cleanup**: On any teardown other than graceful `leave` (e.g., `SIGKILL`, `tcgetpgrp` change, or remote teardown marker), hosts **SHOULD** feed a sticky-mode reset sequence to surface `0` (`CSI ? 2048 l`, `2031 l`, `1004 l`, `1000 l`, `1002 l`, `1003 l`, `1006 l`, `2004 l`, `1049 l`, `CSI < 99 u`, `CSI = 0 ; 1 u`) *before* resyncing clients to surface `0`.
- **Remote SSH sessions**:
  - Out-of-frame `CSI ? 47 l`, `CSI ? 1047 l`, `CSI ? 1049 l` (including optional leading zeros such as `CSI ? 01049 l` and arbitrarily long combined CSI parameter lists such as `CSI ? 1000 ; 1006 ; 1049 l`), `OSC 133;A`, `OSC 133;D`, or `RIS` (`ESC c`) while `ACTIVE` **MUST** trigger automatic teardown to `LEGACY`.
  - **Wedged-`ACTIVE` recovery**: Hosts **MUST** continue answering out-of-frame `?` probes (and forwarding their `DA1` fence) even if the lease is currently `ACTIVE` (rotating/re-issuing `tok` when platform gates pass), so a new MVS application started after an unclean remote exit can negotiate and replace the stale lease.
  - Hosts **SHOULD** also provide a manual reset action for remote shells lacking `OSC 133`.
- **Windows ConPTY**: Standard ConPTY re-renders stdout to a single grid, clamping cursor coordinates in wider viewports. Windows hosts **MUST NOT** answer `?` unless raw VT output passthrough (`PSEUDOCONSOLE_PASSTHROUGH_MODE`) is active and verified. Because Windows hosts hold only anonymous ConPTY pipe handles and cannot call `GetConsoleMode` on the child console, Windows relies on the `tok` challenge-response, app-side `ENABLE_VIRTUAL_TERMINAL_INPUT`, ConPTY dropping host OSC input in cooked mode, random `id`s, and the rate-limited writer.
- **Host in-place upgrade**: A host surviving an in-place upgrade **SHOULD** persist active lease metadata (including `tok` and live viewport IDs), then emit bare `rm` (`ESC ] 7588;rm ST`) on resume to clear orphaned viewports and reset `in`, followed by fresh `vp` records + `sync` for reattached clients.

## 11. End-to-End Wire Trace (`v=0:rev=2`)

```text
# 1. Startup 1-RTT capability probe (after entering raw mode)
App  -> Host: ESC]7588;?;v=0:rev=2 ST CSI c
Host -> App:  ESC]7588;cap;v=0:rev=2:tok=9fA2kL7mQp3x:max_frame=4194304 ST
Host -> App:  CSI ? 62 ; 22 c

# 2. Clear sticky surface-0 modes, enter MVS with tok, receive snapshot
App  -> Host: CSI ? 2048 l CSI ? 2031 l CSI ? 1004 l CSI ? 2004 l CSI = 0 ; 1 u
App  -> Host: ESC]7588;enter;tok=9fA2kL7mQp3x:v=0:rev=2:gen=1 ST
Host -> App:  ESC]7588;vp;id=k7m2x9:c=140:r=40:px=1120x640:vis=1:focus=1:theme=dark:img=1 ST
Host -> App:  ESC]7588;vp;id=p4q8n1:c=45:r=25:px=390x520:vis=1:focus=0:theme=light:img=0 ST
Host -> App:  ESC]7588;sync;gen=1 ST

# 3. Render native initial frames (with normative reset + per-viewport input modes)
App  -> Host: ESC]7588;begin;id=k7m2x9:c=140:r=40 ST
              CSI 0 m CSI r CSI ? 6 l CSI H CSI ? 2004 h CSI = 5 ; 1 u CSI ? 1002 ; 1006 h <140x40 dark VT>
              ESC]7588;end ST
App  -> Host: ESC]7588;begin;id=p4q8n1:c=45:r=25 ST
              CSI 0 m CSI r CSI ? 6 l CSI H CSI ? 2004 h CSI = 5 ; 1 u CSI ? 1002 ; 1006 h <45x25 light VT>
              ESC]7588;end ST

# 4. Phone scrolls independently; desktop types
Host -> App:  ESC]7588;in;id=p4q8n1 ST CSI < 64 ; 20 ; 12 M
Host -> App:  ESC]7588;in;id=k7m2x9 ST hello\r

# 5. Phone resizes and backgrounds (partial vp patches; vis=0 resets sticky in if matched)
Host -> App:  ESC]7588;vp;id=p4q8n1:c=54:r=28:px=432x580 ST
Host -> App:  ESC]7588;vp;id=p4q8n1:vis=0:theme=dark ST

# 6. Graceful exit (leave with tok + tcdrain before restoring cooked mode)
App  -> Host: ESC]7588;leave;tok=9fA2kL7mQp3x ST
App  -> Host: <optional single exit transcript onto surface 0>
```

## 12. Security and Privacy Considerations

- **No privilege escalation**: MVS grants no command-execution or filesystem privileges; it routes terminal drawing bytes solely to already-attached client surfaces.
- **Challenge-response lease token (`tok`)**: Requiring a host-generated `>= 64`-bit random `tok` on `enter` and `leave` defeats blind stdout injection (`cat`, `curl`, `git log`), shell line-editor TOCTOU (ZLE, Readline, PSReadLine), and mid-session frame-breakout `leave` spoofing across local POSIX, Windows, and remote SSH sessions.
- **Client-to-app spoofing defense**: The stateful per-client streaming filter (§9) strips client-originated `ESC ] 7588;` across arbitrary chunk boundaries in all states (including `LEGACY`) and sanitizes bracketed pastes, preventing untrusted clients from injecting fake `cap`/`vp`/`in` events.
- **Anti-deadlock control queue**: Host → PTY control writes **MUST** run on an ordered, non-blocking, rate-limited writer — never synchronously from the PTY stdout reader — coalescing pending `vp` patches per `id` so malicious stdout floods cannot deadlock the master/slave PTY buffers.
- **Bounded resources**: Hosts **MUST** enforce the `4096`-byte control body limit, `max_frame` (`4 MiB`), internal viewport cap (hard cap `32`), `500 ms` idle / `5 s` total frame timeouts, `10 s` / `1 MiB` bracketed-paste caps, zero scrollback on core surfaces, and aggregate session graphics memory cap (`16 MiB`).
- **Cross-SSH multi-device privacy**: Advertising live `vp` metadata (`c`, `r`, `px`, `theme`, `vis`, `focus`, and client count) exposes multi-device attachment telemetry to remote programs over SSH. Hosts **MUST** generate both `vp-id` and `tok` with at least `64` bits of CSPRNG entropy, **SHOULD** rotate `vp-id` across leases (so remote processes cannot correlate devices across separate runs), and **MAY** offer a policy to hide secondary viewports or suppress `px`/`theme` on untrusted remote sessions.
