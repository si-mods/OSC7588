#!/usr/bin/env python3
"""Zero-dependency OSC 7588 (MVS Draft 0.2, v=0:rev=2) reference client demo.

Run inside any OSC 7588 host (or a plain terminal to verify 1-RTT DA1-fenced
single-PTY fallback). Uses only the Python 3 standard library.
"""

from __future__ import annotations

import os
import re
import select
import signal
import sys
import termios
import time

ESC, ST = "\x1b", "\x1b\\"
DA1_RE = re.compile(rb"^\x1b\[\?[0-9;]*c")
SGR_MOUSE_RE = re.compile(rb"^\x1b\[<(\d+);(\d+);(\d+)([Mm])")
CSI_RE = re.compile(rb"^\x1b\[[0-?]*[ -/]*[@-~]")
CMD_RE = re.compile(r"^(\?|[a-z0-9_-]+)$")
KEY_RE = re.compile(r"^[a-z0-9_-]+$")
VAL_RE = re.compile(r"^[\x21-\x39\x3c-\x7e]+$")
VPID_RE = re.compile(r"^[A-Za-z0-9._-]{6,32}$")
TOK_RE = re.compile(r"^[A-Za-z0-9_-]{8,32}$")
UINT_RE = re.compile(r"^(0|[1-9][0-9]*)$")

SAMPLE_LOG = [
    (
        f"[{i:02d}] OSC 7588 renders one app across independent client grids simultaneously."
        if i % 3 == 1
        else f"[{i:02d}] Viewport scrolling, selection, and theme stay isolated per device."
        if i % 3 == 2
        else f"[{i:02d}] Scroll with mouse wheel or Up/Down while typing in the shared bar."
    )
    for i in range(1, 41)
]


def osc(cmd: str, **params: object) -> str:
    kvs = [f"{k}={v}" for k, v in params.items() if v is not None and v != ""]
    body = f"{cmd};{':'.join(kvs)}" if kvs else cmd
    return f"{ESC}]7588;{body}{ST}"


def parse_uint(val: str | None, lo: int = 0, hi: int = (1 << 64) - 1) -> int | None:
    if val is None or not UINT_RE.match(val):
        return None
    n = int(val)
    return n if lo <= n <= hi else None


def valid_param(cmd: str, k: str, v: str) -> bool:
    u32_max, u64_max = (1 << 32) - 1, (1 << 64) - 1
    if k == "v":
        if cmd == "?":
            parts = v.split(",")
            return 1 <= len(parts) <= 8 and all(parse_uint(p, 0, u32_max) is not None for p in parts)
        return parse_uint(v, 0, u32_max) is not None
    if k == "rev":
        return parse_uint(v, 0, u32_max) is not None
    if k == "tok":
        return bool(TOK_RE.match(v))
    if k == "max_frame":
        return parse_uint(v, 1, u32_max) is not None
    if k == "feat":
        return all(KEY_RE.match(t) for t in v.split(","))
    if k == "gen":
        return parse_uint(v, 0, u64_max) is not None
    if k == "id":
        return ((cmd in ("in", "begin")) and v == "0") or bool(VPID_RE.match(v))
    if k in ("c", "r"):
        return parse_uint(v, 1, 4096) is not None
    if k == "px":
        parts = v.split("x")
        return len(parts) == 2 and all(parse_uint(p, 1, u32_max) is not None for p in parts)
    if k in ("vis", "focus", "img", "redraw"):
        return v in ("0", "1")
    if k == "theme":
        return v in ("dark", "light")
    return True


def parse_osc7588(payload: bytes) -> tuple[str, dict[str, str]] | None:
    if not payload or len(payload) > 4096:
        return None
    try:
        text = payload.decode("ascii")
    except UnicodeDecodeError:
        return None
    if ";" in text:
        cmd, rest = text.split(";", 1)
        if not rest:
            return None
    else:
        cmd, rest = text, ""
    if not CMD_RE.match(cmd):
        return None
    kv: dict[str, str] = {}
    if rest:
        for item in rest.split(":"):
            if "=" not in item:
                return None
            k, v = item.split("=", 1)
            if not KEY_RE.match(k) or not VAL_RE.match(v) or k in kv or not valid_param(cmd, k, v):
                return None
            kv[k] = v
    if cmd == "cap" and ("v" not in kv or "tok" not in kv or (kv["v"] == "0" and "rev" not in kv)):
        return None
    if cmd in ("enter", "leave") and "tok" not in kv:
        return None
    if cmd in ("vp", "begin") and ("id" not in kv or ("c" in kv) != ("r" in kv)):
        return None
    if cmd == "in" and "id" not in kv:
        return None
    return cmd, kv


def write_all(fd: int, text: str) -> None:
    view = memoryview(text.encode("utf-8"))
    while view:
        view = view[os.write(fd, view) :]


def sanitize_payload(text: str) -> str:
    return text.replace("\x1b]7588;", "")


def wrap(lines: list[str], width: int) -> list[str]:
    w = max(1, width)
    return [line[i : i + w] for line in lines for i in range(0, max(1, len(line)), w)]


def pad(text: str, width: int) -> str:
    return text[:width].ljust(width)


def render_vp(vp: dict, log: list[str], draft: str, vp_count: int, last_src: str) -> str:
    c, r = vp["c"], vp["r"]
    light = vp["theme"] == "light"
    bg = f"{ESC}[48;2;248;250;252m{ESC}[38;2;15;23;42m" if light else f"{ESC}[48;2;20;23;29m{ESC}[38;2;226;232;240m"
    hdr = f"{ESC}[48;2;226;232;240m{ESC}[38;2;15;23;42m{ESC}[1m" if light else f"{ESC}[48;2;30;41;59m{ESC}[38;2;248;250;252m{ESC}[1m"
    acc = f"{ESC}[38;2;2;132;199m" if light else f"{ESC}[38;2;56;189;248m"
    dim = f"{ESC}[38;2;100;116;139m"
    bar = f"{ESC}[48;2;226;232;240m{ESC}[38;2;15;23;42m" if light else f"{ESC}[48;2;30;41;59m{ESC}[38;2;248;250;252m"

    title = f" OSC 7588 MVS (v=0:rev=2) | id={vp['id']} | {c}x{r} | {vp['theme']} | focus={vp['focus']} "
    body = [
        f"{ESC}[0m{ESC}[r{ESC}[?6l{ESC}[H{ESC}[?1000h{ESC}[?1006h{ESC}[?25l{bg}{ESC}[2J{ESC}[H",
        f"{ESC}[1;1H{hdr}{pad(title, c)}{ESC}[0m{bg}",
    ]
    body_rows = max(1, r - 2)
    if c >= 80:
        side_w, left_w = 29, c - 30
        wrapped = wrap(log, left_w)
        max_scr = max(0, len(wrapped) - body_rows)
        vp["scroll"] = max(0, min(vp["scroll"], max_scr))
        vis = wrapped[vp["scroll"] : vp["scroll"] + body_rows]
        meta = [
            " Viewport Metadata", " " + "-" * (side_w - 2),
            f" id       : {vp['id']}", f" size     : {c}x{r}",
            f" pixels   : {vp['px'] or 'n/a'}", f" theme    : {vp['theme']}",
            f" focus    : {vp['focus']}", f" img (U=1): {vp['img']}",
            f" scroll   : {vp['scroll']}/{max_scr}", f" clients  : {vp_count}",
            f" in       : {last_src}", "",
            " Controls:", "  wheel / Up,Down : scroll",
            "  type + Enter    : append", "  q / Ctrl-C      : quit",
        ]
        for row in range(body_rows):
            ltxt = pad(vis[row] if row < len(vis) else "", left_w)
            rtxt = pad(meta[row] if row < len(meta) else "", side_w)
            body.append(f"{ESC}[{row + 2};1H{bg}{ltxt}{dim}│{acc if row == 0 else bg}{rtxt}")
    else:
        log_rows = max(1, body_rows - 1)
        wrapped = wrap(log, c)
        max_scr = max(0, len(wrapped) - log_rows)
        vp["scroll"] = max(0, min(vp["scroll"], max_scr))
        status = f" {c}x{r} {vp['theme']} f={vp['focus']} scr={vp['scroll']}/{max_scr} "
        body.append(f"{ESC}[2;1H{acc}{pad(status, c)}{bg}")
        vis = wrapped[vp["scroll"] : vp["scroll"] + log_rows]
        for row in range(log_rows):
            body.append(f"{ESC}[{row + 3};1H{bg}{pad(vis[row] if row < len(vis) else '', c)}")

    hint = " [wheel/Up/Dn | q quit]" if c >= 60 else " [q]"
    prompt = pad(f"> {draft}_", max(1, c - len(hint))) + hint
    body.append(f"{ESC}[{r};1H{bar}{pad(prompt, c)}{ESC}[0m")
    payload = sanitize_payload("".join(body))
    return osc("begin", id=vp["id"], c=c, r=r) + payload + osc("end")


def next_token(
    buf: bytearray, allow_bare_esc: bool, detect_da1: bool = False, state: dict[str, bool] | None = None
) -> tuple[str, object] | None:
    if not buf:
        return None
    if state and state.get("drop"):
        i = 0
        while i < len(buf) and buf[i] not in (0x07, 0x18, 0x1A, 0x1B):
            i += 1
        if i == len(buf):
            del buf[:]
            return None
        if buf[i] == 0x1B and i + 1 == len(buf):
            del buf[:i]
            return None
        if buf[i] == 0x1B and buf[i + 1] == ord("\\"):
            del buf[: i + 2]
        elif buf[i] == 0x1B:
            del buf[:i]
        else:
            del buf[: i + 1]
        state["drop"] = False
        return ("other", b"")
    if buf[0] != 0x1B:
        b0 = buf[0]
        need = 1 if b0 < 0x80 else 2 if (b0 & 0xE0) == 0xC0 else 3 if (b0 & 0xF0) == 0xE0 else 4 if (b0 & 0xF8) == 0xF0 else 1
        if len(buf) < need:
            return None
        raw = bytes(buf[:need])
        del buf[:need]
        return ("char", raw.decode("utf-8", errors="replace"))
    if len(buf) == 1:
        if allow_bare_esc:
            del buf[:1]
            return ("char", ESC)
        return None
    if buf[1] == ord("]"):
        hdr = b"\x1b]7588;"
        lim = min(len(buf), len(hdr))
        if buf[:lim] != hdr[:lim]:
            raw = bytes(buf[:2])
            del buf[:2]
            return ("other", raw)
        if len(buf) < len(hdr):
            return None
        i = len(hdr)
        while i < len(buf) and buf[i] not in (0x07, 0x18, 0x1A, 0x1B):
            i += 1
        if i == len(buf):
            if len(buf) - len(hdr) > 4096:
                del buf[:]
                if state is not None:
                    state["drop"] = True
            return None
        if buf[i] == 0x1B and i + 1 == len(buf):
            if i - len(hdr) > 4096:
                del buf[:i]
                if state is not None:
                    state["drop"] = True
            return None
        is_bel = buf[i] == 0x07
        is_st = buf[i] == 0x1B and buf[i + 1] == ord("\\")
        body = bytes(buf[len(hdr) : i])
        if is_st:
            del buf[: i + 2]
        elif buf[i] == 0x1B:
            del buf[:i]
        else:
            del buf[: i + 1]
        if (is_bel or is_st) and len(body) <= 4096:
            parsed = parse_osc7588(body)
            if parsed is not None:
                return ("mvs", parsed)
        return ("other", b"")
    if buf[1] == ord("["):
        if detect_da1 and (m := DA1_RE.match(buf)):
            seq = bytes(m.group(0))
            del buf[: m.end()]
            return ("da1", seq)
        if m := SGR_MOUSE_RE.match(buf):
            ev = (int(m.group(1)), int(m.group(2)), int(m.group(3)), bytes(m.group(4)))
            del buf[: m.end()]
            return ("mouse", ev)
        if m := CSI_RE.match(buf):
            seq = bytes(m.group(0))
            del buf[: m.end()]
            return ("csi", seq)
        if len(buf) < 64:
            return None
        raw = bytes(buf[:1])
        del buf[:1]
        return ("other", raw)
    del buf[:2]
    return ("other", b"")


def main() -> int:
    in_fd, out_fd = sys.stdin.fileno(), sys.stdout.fileno()
    if not (os.isatty(in_fd) and os.isatty(out_fd)):
        print("OSC 7588 demo requires an interactive TTY.", file=sys.stderr)
        return 1
    orig = termios.tcgetattr(in_fd)
    raw = termios.tcgetattr(in_fd)
    raw[0] &= ~(termios.IXON | termios.ICRNL)
    raw[3] &= ~(termios.ICANON | termios.ECHO | termios.ISIG | termios.IEXTEN)
    raw[6][termios.VMIN], raw[6][termios.VTIME] = 1, 0
    active, stop, lease_tok = False, False, ""

    def on_sig(_s: int, _f: object) -> None:
        nonlocal stop
        stop = True

    signal.signal(signal.SIGTERM, on_sig)
    signal.signal(signal.SIGHUP, on_sig)

    try:
        termios.tcsetattr(in_fd, termios.TCSANOW, raw)
        write_all(out_fd, osc("?", v=0, rev=2) + f"{ESC}[c")
        buf, scan_state, cap, got_da1, deadline = bytearray(), {"drop": False}, None, False, time.monotonic() + 1.5
        while not got_da1 and time.monotonic() < deadline:
            if not select.select([in_fd], [], [], max(0.01, deadline - time.monotonic()))[0]:
                break
            chunk = os.read(in_fd, 4096)
            if not chunk:
                break
            buf.extend(chunk)
            while (tok := next_token(buf, False, detect_da1=True, state=scan_state)) is not None:
                if tok[0] == "mvs" and tok[1][0] == "cap":
                    cap = tok[1][1]
                elif tok[0] == "da1":
                    got_da1 = True
                    break

        tok_val = cap.get("tok", "") if cap else ""
        if cap is None or cap.get("v") != "0" or cap.get("rev") != "2" or not TOK_RE.match(tok_val):
            termios.tcsetattr(in_fd, termios.TCSADRAIN, orig)
            msg = (
                "OSC 7588 (MVS) not advertised by host; falling back cleanly to single-PTY mode."
                if cap is None
                else f"Unsupported OSC 7588 v={cap.get('v')!r} rev={cap.get('rev')!r} (expected v=0:rev=2); single-PTY fallback."
            )
            print(msg)
            return 0

        lease_tok = tok_val
        # Clear sticky surface-0 modes before entering MVS (SPEC.md section 7).
        write_all(out_fd, f"{ESC}[?2048l{ESC}[?2031l{ESC}[?1004l{ESC}[?2004l{ESC}[=0;1u{osc('enter', tok=lease_tok, v=0, rev=2, gen=1)}")
        active = True
        vps: dict[str, dict] = {}
        log, draft, active_src, synced, touch_seq = list(SAMPLE_LOG), "", "0", False, 0

        def draw(vid: str) -> None:
            if (vp := vps.get(vid)) and vp["vis"]:
                write_all(out_fd, render_vp(vp, log, draft, len(vps), active_src))

        def draw_all() -> None:
            for vid in list(vps):
                draw(vid)

        def canonical_id() -> str:
            best_id, best_seq = "", -1
            for k, v in vps.items():
                if not v["vis"]:
                    continue
                if v["focus"]:
                    return k
                if v["touch_seq"] > best_seq:
                    best_id, best_seq = k, v["touch_seq"]
            return best_id

        def scroll(delta: int) -> None:
            vid = active_src if active_src in vps and vps[active_src]["vis"] else canonical_id()
            if vid in vps:
                vps[vid]["scroll"] = max(0, vps[vid]["scroll"] + delta)
                draw(vid)

        while not stop:
            rdy = select.select([in_fd], [], [], 0.05)[0]
            if rdy:
                chunk = os.read(in_fd, 4096)
                if not chunk:
                    break
                buf.extend(chunk)
            while (tok := next_token(buf, not rdy, detect_da1=False, state=scan_state)) is not None:
                kind, val = tok
                if kind == "mvs":
                    cmd, kv = val
                    vid = kv.get("id", "")
                    if cmd == "vp" and VPID_RE.match(vid):
                        c_val = parse_uint(kv.get("c"), 1, 4096) if "c" in kv else None
                        r_val = parse_uint(kv.get("r"), 1, 4096) if "r" in kv else None
                        if ("c" in kv) != ("r" in kv) or (("c" in kv) and (c_val is None or r_val is None)):
                            continue
                        existed = vid in vps
                        if not existed and (c_val is None or r_val is None):
                            continue
                        prev_vis = vps[vid]["vis"] if existed else 1
                        if not existed:
                            vps[vid] = {
                                "id": vid, "c": c_val, "r": r_val, "px": "", "vis": 1,
                                "focus": 0, "theme": "dark", "img": 0, "scroll": 0, "touch_seq": 0,
                            }
                        vp = vps[vid]
                        if c_val is not None and r_val is not None:
                            vp["c"], vp["r"] = c_val, r_val
                        if "px" in kv:
                            vp["px"] = kv["px"]
                        if "vis" in kv and kv["vis"] in ("0", "1"):
                            vp["vis"] = int(kv["vis"])
                        if "focus" in kv and kv["focus"] in ("0", "1"):
                            if kv["focus"] == "1":
                                for o in vps.values():
                                    o["focus"] = 0
                            vp["focus"] = int(kv["focus"])
                        if "theme" in kv and kv["theme"] in ("dark", "light"):
                            vp["theme"] = kv["theme"]
                        if "img" in kv and kv["img"] in ("0", "1"):
                            vp["img"] = int(kv["img"])
                        touch_seq += 1
                        vp["touch_seq"] = touch_seq
                        if prev_vis == 1 and vp["vis"] == 0 and active_src == vid:
                            active_src = "0"
                        if synced or kv.get("redraw") == "1":
                            draw(vid)
                    elif cmd == "sync":
                        synced = True
                        draw_all()
                    elif cmd == "rm":
                        if not vid:
                            vps.clear()
                            active_src = "0"
                        elif VPID_RE.match(vid):
                            vps.pop(vid, None)
                            if active_src == vid:
                                active_src = "0"
                            draw_all()
                    elif cmd == "in" and (vid == "0" or VPID_RE.match(vid)):
                        active_src = vid
                elif kind == "mouse" and val[3] == b"M" and val[0] in (64, 65):
                    scroll(-3 if val[0] == 64 else 3)
                elif kind == "csi" and val in (b"\x1b[A", b"\x1b[B"):
                    scroll(-1 if val == b"\x1b[A" else 1)
                elif kind == "char":
                    ch = str(val)
                    if ch in ("\x03", "q"):
                        stop = True
                        break
                    if ch in ("\x7f", "\x08"):
                        draft = draft[:-1]
                        draw_all()
                    elif ch in ("\r", "\n") and draft:
                        log.append(f"[{len(log) + 1:02d}] ({active_src}) {draft}")
                        draft = ""
                        draw_all()
                    elif ch >= " " and ch != "\x7f":
                        draft += ch
                        draw_all()
    finally:
        if active and lease_tok:
            try:
                write_all(out_fd, osc("leave", tok=lease_tok))
                termios.tcdrain(out_fd)
            except OSError:
                pass
        try:
            termios.tcsetattr(in_fd, termios.TCSADRAIN, orig)
        except OSError:
            pass
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
