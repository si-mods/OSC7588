#!/usr/bin/env python3
"""Zero-dependency OSC 7588 (MVS) Draft v=0 reference client demo.

Run inside any OSC 7588 host (or a plain terminal to verify 1-RTT DA1-fenced
single-PTY fallback). Uses only the Python 3 standard library.
"""

from __future__ import annotations

import os
import re
import select
import shutil
import signal
import sys
import termios
import time

ESC, ST = "\x1b", "\x1b\\"
DA1_RE = re.compile(rb"^\x1b\[\??[0-9;]*c")
SGR_MOUSE_RE = re.compile(rb"^\x1b\[<(\d+);(\d+);(\d+)([Mm])")
CSI_RE = re.compile(rb"^\x1b\[[0-?]*[ -/]*[@-~]")
KEY_RE = re.compile(r"^[a-z0-9_-]+$")
VAL_RE = re.compile(r"^[\x21-\x3a\x3c-\x7e]+$")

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


def osc(group: str, verb: str, **params: object) -> str:
    parts = [group, verb, *(f"{k}={v}" for k, v in params.items() if v is not None and v != "")]
    return f"{ESC}]7588;{';'.join(parts)}{ST}"


def parse_osc7588(payload: bytes) -> tuple[str, str, dict[str, str]] | None:
    if len(payload) > 4096:
        return None
    try:
        parts = payload.decode("ascii").split(";")
    except UnicodeDecodeError:
        return None
    if len(parts) < 2 or not (KEY_RE.match(parts[0]) and KEY_RE.match(parts[1])):
        return None
    kv: dict[str, str] = {}
    for item in parts[2:]:
        if "=" not in item:
            return None
        k, v = item.split("=", 1)
        if not KEY_RE.match(k) or not VAL_RE.match(v) or k in kv:
            return None
        kv[k] = v
    return parts[0], parts[1], kv


def uint(val: str | None, default: int, lo: int = 0, hi: int = 1 << 63) -> int:
    return int(val) if val is not None and val.isdigit() and lo <= int(val) <= hi else default


def write_all(fd: int, text: str) -> None:
    view = memoryview(text.encode("utf-8"))
    while view:
        view = view[os.write(fd, view) :]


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

    vp["seq"] += 1
    title = f" OSC 7588 MVS | id={vp['id']} | {c}x{r} | {vp['theme']} | focus={vp['focus']} "
    out = [
        osc("f", "begin", id=vp["id"], seq=vp["seq"], full=1),
        f"{ESC}[?1000h{ESC}[?1006h{ESC}[?25l{bg}{ESC}[2J{ESC}[H",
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
            f" focus    : {vp['focus']}", f" touch    : {vp['touch']}",
            f" img (U=1): {vp['img']}", f" scroll   : {vp['scroll']}/{max_scr}",
            f" clients  : {vp_count}", f" in;src   : {last_src}", "",
            " Controls:", "  wheel / Up,Down : scroll",
            "  type + Enter    : append", "  q / Ctrl-C      : quit",
        ]
        for row in range(body_rows):
            ltxt = pad(vis[row] if row < len(vis) else "", left_w)
            rtxt = pad(meta[row] if row < len(meta) else "", side_w)
            out.append(f"{ESC}[{row + 2};1H{bg}{ltxt}{dim}│{acc if row == 0 else bg}{rtxt}")
    else:
        log_rows = max(1, body_rows - 1)
        wrapped = wrap(log, c)
        max_scr = max(0, len(wrapped) - log_rows)
        vp["scroll"] = max(0, min(vp["scroll"], max_scr))
        status = f" {c}x{r} {vp['theme']} f={vp['focus']} t={vp['touch']} scr={vp['scroll']}/{max_scr} "
        out.append(f"{ESC}[2;1H{acc}{pad(status, c)}{bg}")
        vis = wrapped[vp["scroll"] : vp["scroll"] + log_rows]
        for row in range(log_rows):
            out.append(f"{ESC}[{row + 3};1H{bg}{pad(vis[row] if row < len(vis) else '', c)}")

    hint = " [wheel/Up/Dn | q quit]" if c >= 60 else " [q]"
    prompt = pad(f"> {draft}_", max(1, c - len(hint))) + hint
    out.append(f"{ESC}[{r};1H{bar}{pad(prompt, c)}{ESC}[0m{osc('f', 'end', id=vp['id'], seq=vp['seq'])}")
    return "".join(out)


def next_token(buf: bytearray, allow_bare_esc: bool) -> tuple[str, object] | None:
    if not buf:
        return None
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
        st = buf.find(b"\x1b\\", 2)
        for abort in (0x07, 0x18, 0x1A):
            pos = buf.find(abort, 2)
            if pos != -1 and (st == -1 or pos < st):
                del buf[: pos + 1]
                return ("other", b"")
        if st == -1:
            if len(buf) > 4096:
                del buf[:]
            return None
        body = bytes(buf[2:st])
        del buf[: st + 2]
        if body.startswith(b"7588;"):
            parsed = parse_osc7588(body[5:])
            return ("mvs", parsed) if parsed else ("other", b"")
        return ("other", body)
    if buf[1] == ord("["):
        if m := DA1_RE.match(buf):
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
    active, stop = False, False

    def on_sig(_s: int, _f: object) -> None:
        nonlocal stop
        stop = True

    signal.signal(signal.SIGTERM, on_sig)
    signal.signal(signal.SIGHUP, on_sig)

    try:
        termios.tcsetattr(in_fd, termios.TCSANOW, raw)
        write_all(out_fd, osc("cap", "q") + f"{ESC}[c")
        buf, cap, got_da1, deadline = bytearray(), None, False, time.monotonic() + 1.5
        while not got_da1 and time.monotonic() < deadline:
            if not select.select([in_fd], [], [], max(0.01, deadline - time.monotonic()))[0]:
                break
            chunk = os.read(in_fd, 4096)
            if not chunk:
                break
            buf.extend(chunk)
            while (tok := next_token(buf, False)) is not None:
                if tok[0] == "mvs" and tok[1][:2] == ("cap", "r"):
                    cap = tok[1][2]
                elif tok[0] == "da1":
                    got_da1 = True
                    break

        if cap is None or cap.get("v") != "0":
            termios.tcsetattr(in_fd, termios.TCSADRAIN, orig)
            msg = "OSC 7588 (MVS) not advertised by host; falling back cleanly to single-PTY mode." if cap is None else f"Unsupported OSC 7588 version v={cap.get('v')!r} (expected v=0); single-PTY fallback."
            print(msg)
            return 0

        # Clear sticky surface-0 modes before entering MVS (SPEC.md section 7.4).
        write_all(out_fd, f"{ESC}[?2048l{ESC}[?2031l{ESC}[?1004l{ESC}[?2004l{ESC}[=0;1u{osc('mode', 'enter', alt=1, gen=1)}")
        active = True
        fb = shutil.get_terminal_size((80, 24))
        vps: dict[str, dict] = {}
        log, draft, active_src, synced = list(SAMPLE_LOG), "", "0", False

        def draw(vid: str) -> None:
            if (vp := vps.get(vid)) and vp["vis"]:
                write_all(out_fd, render_vp(vp, log, draft, len(vps), active_src))

        def draw_all() -> None:
            for vid in list(vps):
                draw(vid)

        def scroll(delta: int) -> None:
            vid = active_src if active_src in vps else next((k for k, v in vps.items() if v["focus"]), "")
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
            while (tok := next_token(buf, not rdy)) is not None:
                kind, val = tok
                if kind == "mvs":
                    grp, verb, kv = val
                    vid = kv.get("id", "")
                    if grp == "vp" and verb == "add" and vid and vid != "0":
                        p = vps.get(vid, {})
                        vps[vid] = {
                            "id": vid, "c": uint(kv.get("c"), p.get("c", fb.columns), 1, 1000),
                            "r": uint(kv.get("r"), p.get("r", fb.lines), 1, 1000), "px": kv.get("px", p.get("px", "")),
                            "vis": uint(kv.get("vis"), p.get("vis", 1), 0, 1), "focus": uint(kv.get("focus"), p.get("focus", 0), 0, 1),
                            "touch": uint(kv.get("touch"), p.get("touch", 0), 0, 1), "theme": kv.get("theme", p.get("theme", "dark")),
                            "img": uint(kv.get("img"), p.get("img", 0), 0, 1), "scroll": p.get("scroll", 0), "seq": p.get("seq", 0),
                        }
                        if synced:
                            draw(vid)
                    elif grp == "vp" and verb == "sync":
                        synced = True
                        draw_all()
                    elif grp == "vp" and verb == "resize" and vid in vps:
                        vps[vid]["c"], vps[vid]["r"] = uint(kv.get("c"), vps[vid]["c"], 1, 1000), uint(kv.get("r"), vps[vid]["r"], 1, 1000)
                        if "px" in kv:
                            vps[vid]["px"] = kv["px"]
                        draw(vid)
                    elif grp == "vp" and verb == "state" and vid in vps:
                        for k in ("vis", "focus"):
                            if k in kv:
                                vps[vid][k] = uint(kv[k], vps[vid][k], 0, 1)
                        if "theme" in kv:
                            vps[vid]["theme"] = kv["theme"]
                        draw(vid)
                    elif grp == "vp" and verb == "redraw" and vid in vps:
                        draw(vid)
                    elif grp == "vp" and verb == "rm":
                        vps.pop(vid, None)
                        active_src = "0" if active_src == vid else active_src
                        draw_all()
                    elif grp == "vp" and verb == "reset":
                        vps.clear()
                        active_src, synced = "0", False
                    elif grp == "in" and verb == "src" and vid:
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
        if active:
            try:
                write_all(out_fd, osc("mode", "leave"))
            except OSError:
                pass
        try:
            termios.tcsetattr(in_fd, termios.TCSADRAIN, orig)
        except OSError:
            pass
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
