# OSC 7588 — Multi-Viewport Surface Protocol (MVS)

**Status:** Draft (`v=0`)
**License:** CC0-1.0 Universal

## 1. Conventions and Versioning

The key words **MUST**, **MUST NOT**, **REQUIRED**, **SHALL**, **SHALL NOT**, **SHOULD**, **SHOULD NOT**, **RECOMMENDED**, **MAY**, and **OPTIONAL** in this document are to be interpreted as described in RFC 2119.

- `v=0` denotes the pre-freeze prototype draft. Breaking wire changes are permitted only while `v=0` is in use.
- `v=1` will be frozen after community review. Once frozen, `v=1` MUST remain backward compatible; future extensions MUST be additive via optional `feat` tokens and optional `k=v` parameters.
- If an application does not recognize the `v` advertised in `cap;r`, it MUST NOT send `mode;enter` and MUST fall back to standard single-PTY mode.

## 2. Motivation

A POSIX PTY exposes one `struct winsize` and one unframed `stdout` byte stream. When a wide desktop window (`140×40`, dark theme) and a narrow phone (`45×25`, light theme) attach to the same terminal session, the host must choose a single grid:

- Clipping or scaling the wide grid makes mobile unreadable.
- Shrinking the PTY to the narrow grid wastes desktop space.
- Client-side shadow reflow breaks full-screen TUIs, fixed-width tables, box drawing, and SGR mouse coordinates.

Modern TUI frameworks already separate application state from viewport layout and painting. **OSC 7588 (MVS)** lets a single program render independent, width-matched frames for every attached client over the existing PTY file descriptor, with no auxiliary sockets, environment-variable secrets, or SSH port forwarding.

## 3. Architecture and Terminology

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

- **Host**: Terminal emulator or session server owning the PTY master and one or more attached client views.
- **Application**: TUI program running on the PTY slave that emits framed output and consumes tagged input.
- **Viewport**: One attached client view identified by a host-assigned opaque `id` (`id != "0"`).
- **Surface**: The host-side virtual terminal state (`surfaces[id]`) backing one viewport.
- **Surface `0`**: The legacy PTY screen. Out-of-frame bytes (such as stray `stderr`) route to surface `0` and never corrupt active surfaces.
- **Canonical Surface**: The `focus=1` viewport, or else the most recently active `vis=1` viewport, or else surface `0`. Used for screenshots, text capture, and mirroring to legacy or overflow clients.
- **Lease**: The application's active MVS session (`LEGACY`, `ACTIVE`, or `SUSPENDED`).

## 4. Wire Format and Grammar

All control messages use 7-bit `OSC 7588` with a uniform two-token command prefix (`<group>;<verb>`) and strict 7-bit `ST` termination:

```abnf
msg        = ESC "]" "7588;" group ";" verb *( ";" param ) ST
ESC        = %x1B
ST         = ESC "\"
group      = 1*( ALPHA-LO / DIGIT / "_" / "-" )
verb       = 1*( ALPHA-LO / DIGIT / "_" / "-" )
param      = key "=" value
key        = 1*( ALPHA-LO / DIGIT / "_" / "-" )
value      = 1*( %x21-3A / %x3C-7E )        ; visible ASCII excluding ';' and whitespace
ALPHA-LO   = %x61-7A
DIGIT      = %x30-39
vp-id      = 6*32( ALPHA / DIGIT / "." / "_" / "-" ) ; never "0"
```

### Parsing Rules

1. **Strict termination**: Senders MUST terminate every message with 7-bit `ST` (`0x1B 0x5C`) and MUST NOT include whitespace around `;`. Receivers MUST reject `BEL` (`0x07`) and 8-bit C1 `OSC`/`ST` (`0x9D`/`0x9C`), and MUST abort incomplete sequences on `CAN` (`0x18`), `SUB` (`0x1A`), or an unexpected `ESC`.
2. **Size limit**: Control messages MUST NOT exceed `4096` bytes (inclusive of `ESC ]` and `ST`). Receivers MUST discard messages exceeding `4096` bytes.
3. **Key-value parsing**: Parameters split on the first `=`. Receivers MUST reject a control message containing duplicate keys, empty values, missing `=`, or out-of-range scalars. Receivers MUST ignore unknown `<group>;<verb>` commands, unknown keys, and unknown `feat` tokens for forward compatibility.
4. **Scalar bounds**: Numeric scalars are unsigned base-10 ASCII integers with no `+`/`-` sign:
   - `c`, `r`: `1..1000` (columns, rows).
   - `px`: `<w>x<h>` where `w` and `h` are positive `uint32` total viewport pixel dimensions (matching `DECSET 2048`, not cell pixels).
   - `seq`, `gen`: `uint64`.
   - `max`, `max_frame`: positive `uint32`.
   - `id`: host-generated unpredictable random token matching `vp-id` (`6..32` chars). The literal `"0"` is reserved for surface `0` and programmatic input, and MUST NOT be used as a viewport `id`.
5. **VT-state-aware scanning**: Hosts MUST scan PTY output with a VT-state-aware parser and recognize `OSC 7588`, `OSC 133;A`, `OSC 133;D`, `RIS` (`ESC c`), and `CSI ? 1049 l` only in `GROUND` state (never inside DCS, APC, PM, SOS, or other OSC strings). Hosts MUST strip all `OSC 7588` envelopes before feeding surface VTs or forwarding streams to clients.

## 5. Capability Negotiation

1. **Probe**: After placing the PTY in raw mode (`!ICANON && !ECHO` on POSIX; `ENABLE_VIRTUAL_TERMINAL_INPUT` with `!ENABLE_LINE_INPUT && !ENABLE_ECHO_INPUT` on Windows), the application writes:
   `ESC ] 7588;cap;q ST` followed immediately by `CSI c` (`DA1`).
2. **Reply**: A supporting host replies before the `DA1` response:
   `ESC ] 7588;cap;r;v=0;max=16;max_frame=4194304;feat=vis,focus,px,touch,theme,img ST`
3. **Ordering guarantee**: Hosts MUST enqueue `cap;r` and terminal-generated replies through one ordered, non-blocking PTY writer *before* feeding the chunk containing `CSI c` to surface `0` or attached clients, guaranteeing `DA1` cannot overtake `cap;r`.
4. **Zero-timeout fallback**: Unsupported terminals ignore `OSC 7588` and answer only `DA1`. Fallback completes in one RTT with no timeout wait. Applications operating over high-RTT links (e.g., `> 250 ms` SSH) SHOULD await `DA1` settlement before committing to single-PTY mode.
5. **No environment token**: MVS requires no environment-variable secret so unmodified `ssh`, `docker exec`, and jump hosts pass it transparently.
6. **Multiplexer prohibition**: Single-grid multiplexers (`tmux`, `screen`) MUST NOT pass `OSC 7588` through to an outer terminal (even when passthrough is enabled), unless the multiplexer itself implements MVS host multiplexing.

### `feat` Registry

`feat` is a comma-separated list of lowercase tokens (`[a-z0-9_-]+`). Absence of a token means the host omits that field (or does not support that mode).

| Token | Meaning when advertised |
| --- | --- |
| `vis` | Host reports viewport visibility (`vis=0\|1`) in `vp;add` and `vp;state`. |
| `focus` | Host reports viewport focus (`focus=0\|1`) in `vp;add` and `vp;state`. |
| `px` | Host reports total viewport pixel dimensions (`px=<w>x<h>`). |
| `touch` | Host reports touch-primary input hint (`touch=0\|1`) in `vp;add`. |
| `theme` | Host reports per-viewport appearance (`theme=dark\|light`). |
| `img` | Host reports per-viewport Kitty graphics (`U=1` Unicode placeholder) support (`img=0\|1`). |
| `scrollback` | Host supports `alt=0` (per-viewport main screen with scrollback). |

## 6. Command Reference

| Command | Direction | Parameters | Semantics |
| --- | --- | --- | --- |
| `cap;q` | App → Host | none | Query host MVS capabilities (fenced by `CSI c`). |
| `cap;r` | Host → App | `v`, `max`, `max_frame`, opt `feat` | Advertise version, viewport limit, frame byte limit, and features. |
| `mode;enter` | App → Host | opt `alt=0\|1` (default `1`), opt `gen=<uint>` | Acquire lease (`ACTIVE`); host pushes live `vp;add` records then `vp;sync`. |
| `mode;suspend` | App → Host | none | Yield to surface `0` (`SUSPENDED`), discard open frame, suppress `vp/*`. |
| `mode;resume` | App → Host | opt `alt=0\|1`, opt `gen=<uint>` | Reacquire lease (`SUSPENDED`/`LEGACY` → `ACTIVE`); host resends `vp;add` + `vp;sync`. |
| `mode;leave` | App → Host | none | Release lease (`LEGACY`), discard open frame, drop non-zero surfaces, resync clients to surface `0`. |
| `vp;add` | Host → App | `id`, `c`, `r`, opt `px`, `vis`, `focus`, `touch`, `theme`, `img` | Register or update a viewport. Defaults when omitted: `vis=1`, `focus=0`, `touch=0`, `img=0`; omitted `px`/`theme` = unknown. |
| `vp;sync` | Host → App | `alt=0\|1`, opt `gen=<uint>` | End initial or post-resume viewport snapshot; echoes `gen` and confirms effective `alt`. |
| `vp;resize` | Host → App | `id`, `c`, `r`, opt `px=<w>x<h>` | Resize `surfaces[id]` and notify app (hosts SHOULD debounce drags ~`50 ms` and coalesce while `vis=0`). |
| `vp;state` | Host → App | `id`, opt `vis=0\|1`, `focus=0\|1`, `theme=dark\|light` | Partial patch (omitted keys stay unchanged). `vis=0` pauses rendering for `id`. |
| `vp;redraw` | Host → App | `id` | Request a full repaint (`full=1`) of `surfaces[id]`. |
| `vp;rm` | Host → App | `id` | Remove a disconnected or orphaned viewport so the app frees its state. |
| `vp;reset` | Host → App | none | Drop all live viewports and reset `in;src` cache (followed by fresh `vp;add` + `vp;sync`). |
| `f;begin` | App → Host | `id`, opt `seq=<uint>`, opt `full=0\|1` (default `0`) | Begin buffered raw VT frame targeting `surfaces[id]`. |
| `f;end` | App → Host | `id`, opt `seq=<uint>` | Commit buffered frame atomically to `surfaces[id]` and attached client(s). |
| `in;src` | Host → App | `id` | Stateful input-source tag emitted only when the source changes (`id=0` for programmatic writes). |

### Command Rules

- **Unique focus**: At most one viewport SHOULD have `focus=1` at any time.
- **Duplicate `vp;add`**: A `vp;add` for an already-live `id` updates that viewport's metadata in place.
- **Unknown `id`**: Applications MUST ignore `vp;resize`, `vp;state`, `vp;redraw`, and `vp;rm` naming an unknown `id`.
- **Echo rejection**: Hosts MUST ignore echoed Host → App commands (`cap;r`, `vp;*`, `in;*`) arriving on PTY stdout.

## 7. Lease State Machine

```text
LEGACY  ── mode;enter / mode;resume ──► ACTIVE
ACTIVE  ── mode;enter               ──► ACTIVE    (replaces lease, discards open frame, resends snapshot)
ACTIVE  ── mode;suspend             ──► SUSPENDED (discards open frame, restores surface 0, suppresses vp/*)
SUSPENDED ─ mode;resume / enter     ──► ACTIVE    (resends live vp;add + vp;sync)
ACTIVE | SUSPENDED ── mode;leave / teardown ──► LEGACY (drops non-zero surfaces, resyncs clients to surface 0)
```

1. **Idempotency & nesting**: `mode;leave` in `LEGACY` and `mode;suspend` outside `ACTIVE` are no-ops. Accepting `mode;resume` from `LEGACY` (acting as `mode;enter`) allows nested sessions (`app1 -> suspend -> app2 enter/leave -> app1 resume`) to recover cleanly. On `mode;resume`, applications SHOULD reconcile the new `vp;add..vp;sync` snapshot by keeping scroll/selection state for surviving `id`s, disposing omitted `id`s, and repainting surviving viewports with `full=1`.
2. **Generation & `alt` confirmation**: If `gen` is given on `mode;enter` or `mode;resume`, the host MUST echo it in `vp;sync;alt=<eff>;gen=<gen>` so applications can discard stale pre-enter events. If `alt=0` is requested on a host without `feat=scrollback`, the host downgrades to `alt=1` and signals `vp;sync;alt=1`.
3. **Zero attached viewports**: If zero clients are attached on `mode;enter`, the host MUST still send `vp;sync` (with zero `vp;add`). Removing the last viewport (`vp;rm`) keeps the lease `ACTIVE`. While zero viewports exist, the application uses the underlying PTY `winsize` as fallback dimensions.
4. **PTY discipline & mode hygiene**:
   - Applications MUST disable `ISIG` (or set `NOFLSH`) while `ACTIVE` so `Ctrl-C`/`Ctrl-Z` do not flush queued `vp/*` bytes.
   - Applications MUST emit `mode;leave` or `mode;suspend` *before* restoring cooked/echo mode.
   - Applications SHOULD clear sticky surface-`0` reporting and input modes (`DECSET 2048`, `2031`, `1004`, `2004`, and Kitty keyboard `CSI = 0 ; 1 u` / `CSI < u`) immediately before `mode;enter` (and `mode;resume`) so surface `0` remains clean if the application is killed with `SIGKILL`.
   - While `ACTIVE`, the host tracks only the `focus=1` viewport on the fallback PTY `winsize` and suppresses non-focus `SIGWINCH` churn.

## 8. Surface VT Contract and Buffered Framing

### Surface State and Input Modes

1. **Mandatory `alt=1` core**: Every `v=0` host MUST support `alt=1` (pure `c×r` visible screen with zero scrollback). Optional `alt=0` (`feat=scrollback`) MUST enforce an aggregate session memory cap (RECOMMENDED: `16 MiB` across all surfaces).
2. **Clean initial state**: Each newly registered `alt=1` surface starts in a clean reset VT state (zero scrollback, cursor `1,1`, SGR 0, autowrap on).
3. **Per-viewport input modes**: Applications enable desired input modes (`DECSET 1000/1002/1006`, `2004`, `DECCKM`, Kitty keyboard) inside each viewport's initial `full=1` frame prelude, and mirror runtime mouse-mode changes across all live viewports. For Kitty keyboard mode inside `full=1` preludes, applications SHOULD emit idempotent `CSI = <flags> ; 1 u` (or `CSI > <flags> u`), and hosts MUST handle both forms per surface so repeated `vp;redraw` frames do not overflow the keyboard stack.
4. **Queries forbidden inside frames**: Applications MUST NOT emit terminal capability queries (`DA1`, `CPR`, `DECRQM`, `OSC 10/11/?`, or Kitty graphics `q=0`) inside `f;begin..f;end`. Kitty graphics inside frames MUST set `q=2` (quiet) and keep image IDs (`i=`) isolated per surface VT. When `img=0` on a viewport, applications SHOULD fall back to text or half-block rendering so non-Kitty clients do not display `U+10EEEE` placeholders.
5. **Reply and report filtering**: While `ACTIVE`, hosts MUST suppress headless-VT query replies for non-zero surfaces, strip client-generated terminal replies, suppress raw `CSI I`/`CSI O` focus reports (`vp;state;focus` supersedes them), and filter `CSI 48;...t` (`DECSET 2048`) resize reports.
6. **Side-effect scoping**: `OSC 52` (clipboard) and `DECSCUSR` (cursor shape) emitted inside a frame scope to that viewport. Session-level sequences (`OSC 0/2` title, `OSC 9/777` notifications, `OSC 7501` status, `OSC 7577` resume) apply session-wide inside or outside frames.

### Buffered Atomic Framing

- Frame payloads are raw, unescaped VT bytes (resilient to `OPOST`/`ONLCR` translation).
- Hosts MUST buffer bytes between `f;begin` and `f;end` up to `max_frame` (default `4194304` bytes / `4 MiB`) and commit the buffer atomically to `surfaces[id]` and attached client(s) on matching `f;end` (`id` MUST match; if `seq` was set on `f;begin`, `f;end` MUST carry the same `seq`).
- Hosts SHOULD wrap each committed frame in `CSI ? 2026 h` ... `CSI ? 2026 l` when delivering to clients; nested `CSI ? 2026 h/l` inside the frame payload MUST NOT cause premature flushes.
- **Error isolation**: An orphan `f;end` (no open frame) MUST be ignored. A `500 ms` unclosed-frame timeout, `max_frame` overflow, new `f;begin`, mismatched `f;end`, or non-`f;end` `OSC 7588` mid-frame MUST discard the buffered frame cleanly without mutating `surfaces[id]`.
- **Unknown `id`**: `f;begin` targeting an unknown `id` or `id=0` MUST enter `DISCARD_FRAME` until its `f;end` or abort so payload bytes never leak onto surface `0`.
- **Client overflow**: When attached clients exceed `max` (default `16`, hard cap `32`), excess clients SHOULD mirror the canonical surface rather than allocating extra surfaces or failing attach.

## 9. Sequence-Boundary Atomic Input Routing

- `in;src;id=<id>` sets the source viewport for all subsequent host → application stdin bytes until the next `in;src`. `in;src;id=0` tags programmatic or CLI input not originating from a visual viewport.
- **Atomic boundaries**: Hosts MUST parse client input boundaries (complete UTF-8 runes, CSI/SS3/OSC/DCS sequences, and complete `CSI 200 ~ ... CSI 201 ~` bracketed pastes) and MUST defer emitting `in;src` switches or `vp/*` control messages until a clean boundary (with a `100 ms` timeout for truncated ESC/UTF-8 sequences).
- **Cache reset**: Hosts MUST reset their cached `lastInputSrc` on `mode;enter`, `mode;resume`, `vp;reset`, and `vp;rm` of the active source, and MUST emit `in;src` before the first input byte after any reset.
- **Application paste bypass**: Applications using bracketed paste MUST bypass paste accumulation for `ESC ] 7588;` control sequences (defense in depth alongside host-side boundary deferral).

## 10. Crash Recovery and Platform Notes

- **Local POSIX PTYs**: Before *every* Host → App `OSC 7588` write, the host MUST synchronously verify the foreground process group (`tcgetpgrp` matches `ownerPGID`) and raw-mode state (`!ICANON && !ECHO`), backed by a `100 ms` active-only watchdog. Any mismatch immediately tears down MVS before writing, preventing `vp/*` bytes from leaking into a shell prompt.
- **Abnormal teardown mode cleanup**: On any teardown other than graceful `mode;leave` (e.g., `SIGKILL`, `tcgetpgrp` change, or remote marker), hosts SHOULD feed a sticky-mode reset sequence to surface `0` (`CSI ? 2048 l`, `2031 l`, `1004 l`, `1000 l`, `1002 l`, `1003 l`, `1006 l`, `2004 l`, `1049 l`, `CSI < 99 u`, `CSI = 0 ; 1 u`) *before* resyncing attached clients to surface `0`. This prevents clients from answering a stale `DECSET 2048` with `CSI 48;...t` into the shell or leaving the shell stuck in Kitty keyboard mode.
- **Remote SSH sessions**: Out-of-frame `OSC 133;A`, `OSC 133;D`, `RIS` (`ESC c`), or `CSI ? 1049 l` while `ACTIVE` triggers automatic teardown (`OSC 133;A` MUST NOT tear down `SUSPENDED` so `Ctrl-Z`/`fg` works). Hosts SHOULD also provide a manual reset action for remote shells lacking `OSC 133`.
- **Windows ConPTY**: Standard ConPTY re-renders stdout to a single grid, clamping cursor coordinates in wider viewports. Windows hosts MUST NOT answer `cap;q` unless raw VT output passthrough (`PSEUDOCONSOLE_PASSTHROUGH_MODE`) is active and verified. Because Windows hosts hold only anonymous ConPTY pipe handles (`inW`/`outR`) and cannot call `GetConsoleMode` on the child console, Windows relies on app-side `ENABLE_VIRTUAL_TERMINAL_INPUT`, ConPTY dropping host OSC input in cooked mode, random `id`s, and the rate-limited writer.
- **Host in-place upgrade**: A host surviving an in-place upgrade SHOULD persist active lease metadata and live viewport IDs, then emit `vp;rm` for orphaned IDs (or `vp;reset`) on resume before sending fresh `vp;add` + `vp;sync` for reattached clients.

## 11. End-to-End Wire Trace

```text
# 1. Startup 1-RTT capability probe (after entering raw mode)
App  -> Host: ESC]7588;cap;q ST CSI c
Host -> App:  ESC]7588;cap;r;v=0;max=16;max_frame=4194304;feat=vis,focus,px,touch,theme,img ST
Host -> App:  CSI ? 62 ; 22 c

# 2. Clear sticky surface-0 modes, enter MVS, receive initial viewport snapshot
App  -> Host: CSI ? 2048 l CSI ? 2031 l CSI ? 1004 l CSI ? 2004 l CSI = 0 ; 1 u
App  -> Host: ESC]7588;mode;enter;alt=1;gen=1 ST
Host -> App:  ESC]7588;vp;add;id=k7m2x9;c=140;r=40;px=1120x640;vis=1;focus=1;touch=0;theme=dark;img=1 ST
Host -> App:  ESC]7588;vp;add;id=p4q8n1;c=45;r=25;px=390x520;vis=1;focus=0;touch=1;theme=light;img=0 ST
Host -> App:  ESC]7588;vp;sync;alt=1;gen=1 ST

# 3. Render native initial frames (with per-viewport input-mode prelude)
App  -> Host: ESC]7588;f;begin;id=k7m2x9;seq=1;full=1 ST
              CSI ? 2004 h CSI = 5 ; 1 u CSI ? 1002 ; 1006 h <140x40 dark VT frame>
              ESC]7588;f;end;id=k7m2x9;seq=1 ST
App  -> Host: ESC]7588;f;begin;id=p4q8n1;seq=1;full=1 ST
              CSI ? 2004 h CSI = 5 ; 1 u CSI ? 1002 ; 1006 h <45x25 light VT frame>
              ESC]7588;f;end;id=p4q8n1;seq=1 ST

# 4. Phone scrolls independently; desktop types
Host -> App:  ESC]7588;in;src;id=p4q8n1 ST CSI < 64 ; 20 ; 12 M
Host -> App:  ESC]7588;in;src;id=k7m2x9 ST hello\r

# 5. Phone backgrounds (vis=0 pauses rendering for p4q8n1)
Host -> App:  ESC]7588;vp;state;id=p4q8n1;vis=0 ST

# 6. Graceful exit (mode;leave before single surface-0 exit flush and cooked mode)
App  -> Host: ESC]7588;mode;leave ST
App  -> Host: <optional single exit transcript onto surface 0>
```

## 12. Security Considerations

- **No privilege escalation**: MVS grants no command-execution or filesystem privileges; it routes terminal drawing bytes solely to already-attached client surfaces.
- **Local untrusted output (`cat`/`curl`/`git log`)**: Local POSIX hosts MUST ignore `cap;q` and `mode;enter` whenever `ICANON` or `ECHO` is enabled, blocking untrusted stdout dumps from entering MVS or injecting `cap;r`/`vp/*` replies into the tty input buffer.
- **Anti-deadlock control queue**: Host → PTY control writes MUST run on an ordered, non-blocking, rate-limited writer (never on the PTY stdout reader) that coalesces pending `vp;resize`, `vp;state`, and `vp;redraw` per `id`, preventing master-slave PTY deadlocks from malicious stdout floods.
- **Anti-spoofing & resource caps**: Unpredictable random `id` values (`6..32` chars) prevent blind targeting of specific devices. Hosts MUST enforce `4096`-byte control caps, `max_frame` (`4 MiB`), `max` viewports (hard cap `32`), zero scrollback on `alt=1`, and bounded aggregate memory on `alt=0`.
- **Residual remote-SSH risk**: Over SSH, the local host cannot inspect remote `termios`. A long-running remote reader (`tail -f` or `less`) printing an untrusted `mode;enter` can enter MVS and receive `vp/*` bytes on remote stdin until `OSC 133;A`/`133;D`/`RIS`/`1049l` or a manual host reset restores `LEGACY` mode.
