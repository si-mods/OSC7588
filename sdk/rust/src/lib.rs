//! Zero-dependency OSC 7588 (MVS Draft 0.2, v=0:rev=2) Rust SDK.

use std::collections::{BTreeMap, BTreeSet};

pub const PROBE_SEQ: &str = "\x1b]7588;?;v=0:rev=2\x1b\\\x1b[c";
pub const MAX_BODY_BYTES: usize = 4096;
pub const DEFAULT_MAX_FRAME_BYTES: u32 = 4_194_304;
const HDR: &[u8] = b"\x1b]7588;";

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Lease { Legacy, Active }

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Message { pub cmd: String, pub params: BTreeMap<String, String> }

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Capabilities {
    pub version: u32,
    pub revision: u32,
    pub token: String,
    pub max_frame_bytes: u32,
    pub features: Vec<String>,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Viewport {
    pub id: String,
    pub cols: u16,
    pub rows: u16,
    pub px: Option<String>,
    pub vis: bool,
    pub focus: bool,
    pub theme: Option<String>,
    pub img: bool,
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Frame {
    pub id: String,
    pub cols: Option<u16>,
    pub rows: Option<u16>,
    pub payload: Vec<u8>,
}

#[derive(Debug, Default)]
pub struct FeedResult { pub passthrough: Vec<u8>, pub messages: Vec<Message>, pub da1: bool }

fn is_key(s: &str) -> bool { !s.is_empty() && s.bytes().all(|b| matches!(b, b'a'..=b'z' | b'0'..=b'9' | b'_' | b'-')) }
fn is_cmd(s: &str) -> bool { s == "?" || is_key(s) }
fn is_val(s: &str) -> bool { !s.is_empty() && s.bytes().all(|b| matches!(b, 0x21..=0x39 | 0x3c..=0x7e)) }
fn is_vp(s: &str) -> bool { (6..=32).contains(&s.len()) && s.bytes().all(|b| b.is_ascii_alphanumeric() || matches!(b, b'.' | b'_' | b'-')) }
fn is_tok(s: &str) -> bool { (8..=32).contains(&s.len()) && s.bytes().all(|b| b.is_ascii_alphanumeric() || matches!(b, b'_' | b'-')) }

fn parse_uint(s: &str, lo: u64, hi: u64) -> Option<u64> {
    let b = s.as_bytes();
    if b.is_empty() || (b.len() > 1 && b[0] == b'0') || !b.iter().all(|c| c.is_ascii_digit()) { return None; }
    s.parse::<u64>().ok().filter(|&n| n >= lo && n <= hi)
}

fn valid_param(cmd: &str, k: &str, v: &str) -> bool {
    match k {
        "v" => {
            if cmd == "?" {
                let parts: Vec<&str> = v.split(',').collect();
                (1..=8).contains(&parts.len()) && parts.iter().all(|p| parse_uint(p, 0, u32::MAX as u64).is_some())
            } else {
                parse_uint(v, 0, u32::MAX as u64).is_some()
            }
        }
        "rev" => parse_uint(v, 0, u32::MAX as u64).is_some(),
        "tok" => is_tok(v),
        "max_frame" => parse_uint(v, 1, u32::MAX as u64).is_some(),
        "feat" => v.split(',').all(is_key),
        "gen" => parse_uint(v, 0, u64::MAX).is_some(),
        "id" => ((cmd == "in" || cmd == "begin") && v == "0") || is_vp(v),
        "c" | "r" => parse_uint(v, 1, 4096).is_some(),
        "px" => v.split_once('x').is_some_and(|(w, h)| {
            parse_uint(w, 1, u32::MAX as u64).is_some() && parse_uint(h, 1, u32::MAX as u64).is_some()
        }),
        "vis" | "focus" | "img" | "redraw" => v == "0" || v == "1",
        "theme" => v == "dark" || v == "light",
        _ => true,
    }
}

fn valid_cmd_params(cmd: &str, p: &BTreeMap<String, String>) -> bool {
    match cmd {
        "cap" => p.contains_key("v") && p.contains_key("tok") && (p.get("v").map(String::as_str) != Some("0") || p.contains_key("rev")),
        "enter" | "leave" => p.contains_key("tok"),
        "vp" | "begin" => p.contains_key("id") && (p.contains_key("c") == p.contains_key("r")),
        "in" => p.contains_key("id"),
        _ => true,
    }
}

pub fn encode(cmd: &str, pairs: &[(&str, &str)]) -> Result<String, &'static str> {
    if !is_cmd(cmd) { return Err("invalid command"); }
    let mut checked = BTreeMap::new();
    let mut body = String::from(cmd);
    let mut first = true;
    for &(k, v) in pairs {
        if v.is_empty() { continue; }
        if !is_key(k) || !is_val(v) || checked.contains_key(k) || !valid_param(cmd, k, v) {
            return Err("invalid parameter");
        }
        checked.insert(k.to_string(), v.to_string());
        body.push(if first { ';' } else { ':' });
        first = false;
        body.push_str(k);
        body.push('=');
        body.push_str(v);
    }
    if !valid_cmd_params(cmd, &checked) { return Err("invalid command parameters"); }
    if body.len() > MAX_BODY_BYTES { return Err("control body exceeds 4096 bytes"); }
    Ok(format!("\x1b]7588;{body}\x1b\\"))
}

pub fn wrap_frame(id: &str, payload: &[u8], dims: Option<(u16, u16)>) -> Result<Vec<u8>, &'static str> {
    if !is_vp(id) { return Err("invalid viewport id"); }
    if payload.windows(HDR.len()).any(|w| w == HDR) { return Err("payload contains OSC 7588 introducer"); }
    let (cs, rs) = dims.map(|(c, r)| (c.to_string(), r.to_string())).unwrap_or_default();
    let begin = if dims.is_some() {
        encode("begin", &[("id", id), ("c", &cs), ("r", &rs)])?
    } else {
        encode("begin", &[("id", id)])?
    };
    let end = encode("end", &[])?;
    let mut out = Vec::with_capacity(begin.len() + payload.len() + end.len());
    out.extend_from_slice(begin.as_bytes());
    out.extend_from_slice(payload);
    out.extend_from_slice(end.as_bytes());
    Ok(out)
}

pub fn parse_body(raw: &[u8]) -> Option<Message> {
    if raw.is_empty() || raw.len() > MAX_BODY_BYTES || !raw.iter().all(|&b| (0x21..=0x7e).contains(&b)) {
        return None;
    }
    let s = std::str::from_utf8(raw).ok()?;
    let (cmd, rest) = match s.split_once(';') {
        Some((c, r)) if !r.is_empty() => (c, Some(r)),
        Some(_) => return None,
        None => (s, None),
    };
    if !is_cmd(cmd) { return None; }
    let mut params = BTreeMap::new();
    if let Some(kv_list) = rest {
        for item in kv_list.split(':') {
            let (k, v) = item.split_once('=')?;
            if !is_key(k) || !is_val(v) || params.contains_key(k) || !valid_param(cmd, k, v) { return None; }
            params.insert(k.to_string(), v.to_string());
        }
    }
    valid_cmd_params(cmd, &params).then(|| Message { cmd: cmd.to_string(), params })
}

#[derive(Clone, Copy, PartialEq, Eq)]
enum VtState { Ground, OtherOsc, StString }

struct Scanner {
    buf: Vec<u8>,
    drop_osc: bool,
    vt_state: VtState,
    detect_da1: bool,
    vt_strings: bool,
}

enum Tok<'a> { Pt(&'a [u8]), Msg(Message), Da1 }

impl Scanner {
    fn new(detect_da1: bool, vt_strings: bool) -> Self {
        Self { buf: Vec::new(), drop_osc: false, vt_state: VtState::Ground, detect_da1, vt_strings }
    }

    fn scan(&mut self, chunk: &[u8], on_tok: &mut dyn FnMut(Tok<'_>)) {
        self.buf.extend_from_slice(chunk);
        let len = self.buf.len();
        let mut pos = 0;
        while pos < len {
            if self.vt_state != VtState::Ground {
                let mut i = pos;
                while i < len {
                    let c = self.buf[i];
                    if matches!(c, 0x18 | 0x1a | 0x1b) || (self.vt_state == VtState::OtherOsc && c == 0x07) { break; }
                    i += 1;
                }
                if i == len { on_tok(Tok::Pt(&self.buf[pos..len])); pos = len; break; }
                if self.buf[i] == 0x1b {
                    if i + 1 == len { if i > pos { on_tok(Tok::Pt(&self.buf[pos..i])); } pos = i; break; }
                    if self.buf[i + 1] == b'\\' {
                        on_tok(Tok::Pt(&self.buf[pos..i + 2])); pos = i + 2; self.vt_state = VtState::Ground; continue;
                    }
                    let end = if self.buf[i + 1] == 0x1b { i + 1 } else { i + 2 };
                    on_tok(Tok::Pt(&self.buf[pos..end])); pos = end; continue;
                }
                on_tok(Tok::Pt(&self.buf[pos..i + 1])); pos = i + 1; self.vt_state = VtState::Ground; continue;
            }
            if self.drop_osc {
                let mut i = pos;
                while i < len && !matches!(self.buf[i], 0x07 | 0x18 | 0x1a | 0x1b) { i += 1; }
                if i == len { pos = len; break; }
                if self.buf[i] == 0x1b {
                    if i + 1 == len { pos = i; break; }
                    pos = if self.buf[i + 1] == b'\\' { i + 2 } else { i };
                    self.drop_osc = false; continue;
                }
                pos = i + 1; self.drop_osc = false; continue;
            }
            if self.buf[pos] != 0x1b {
                let end = self.buf[pos..].iter().position(|&b| b == 0x1b).map_or(len, |r| pos + r);
                on_tok(Tok::Pt(&self.buf[pos..end])); pos = end; continue;
            }
            if len - pos < 2 { break; }
            let b1 = self.buf[pos + 1];
            if b1 == b']' {
                let avail = len - pos;
                let lim = avail.min(HDR.len());
                if self.buf[pos..pos + lim] != HDR[..lim] {
                    on_tok(Tok::Pt(&self.buf[pos..pos + 2])); pos += 2;
                    if self.vt_strings { self.vt_state = VtState::OtherOsc; }
                    continue;
                }
                if avail < HDR.len() { break; }
                let body_start = pos + HDR.len();
                let mut i = body_start;
                while i < len && !matches!(self.buf[i], 0x07 | 0x18 | 0x1a | 0x1b) { i += 1; }
                if i == len {
                    if len - body_start > MAX_BODY_BYTES { self.drop_osc = true; pos = len; }
                    break;
                }
                let body_len = i - body_start;
                if self.buf[i] == 0x1b && i + 1 == len {
                    if body_len > MAX_BODY_BYTES { self.drop_osc = true; pos = i; }
                    break;
                }
                let is_bel = self.buf[i] == 0x07;
                let is_st = self.buf[i] == 0x1b && self.buf[i + 1] == b'\\';
                if (is_bel || is_st) && body_len <= MAX_BODY_BYTES {
                    if let Some(m) = parse_body(&self.buf[body_start..i]) { on_tok(Tok::Msg(m)); }
                }
                pos = if is_st { i + 2 } else if self.buf[i] == 0x1b { i } else { i + 1 };
                continue;
            }
            if self.vt_strings && matches!(b1, b'P' | b'_' | b'^' | b'X') {
                on_tok(Tok::Pt(&self.buf[pos..pos + 2])); pos += 2; self.vt_state = VtState::StString; continue;
            }
            if self.detect_da1 && b1 == b'[' {
                if len - pos < 3 { break; }
                if self.buf[pos + 2] == b'?' {
                    let mut i = pos + 3;
                    while i < len && i - pos < 64 && (self.buf[i].is_ascii_digit() || self.buf[i] == b';') { i += 1; }
                    if i < len {
                        if self.buf[i] == b'c' { self.detect_da1 = false; pos = i + 1; on_tok(Tok::Da1); continue; }
                        let end = if self.buf[i] == 0x1b { i } else { i + 1 };
                        on_tok(Tok::Pt(&self.buf[pos..end])); pos = end; continue;
                    }
                    if len - pos < 64 { break; }
                }
                on_tok(Tok::Pt(&self.buf[pos..pos + 2])); pos += 2; continue;
            }
            let end = if b1 == 0x1b { pos + 1 } else { pos + 2 };
            on_tok(Tok::Pt(&self.buf[pos..end])); pos = end;
        }
        if pos > 0 { self.buf.drain(..pos); }
    }

    fn flush(&mut self) -> Vec<u8> {
        let out = if self.drop_osc || self.buf.starts_with(HDR) { Vec::new() } else { std::mem::take(&mut self.buf) };
        self.buf.clear(); self.drop_osc = false; self.vt_state = VtState::Ground;
        out
    }
}

pub fn unwrap_frame(input: &[u8]) -> Option<Frame> {
    let mut sc = Scanner::new(false, true);
    let (mut open, mut done, mut bad) = (None::<Frame>, false, false);
    sc.scan(input, &mut |tok| {
        if bad { return; }
        match tok {
            Tok::Pt(b) => if !done { if let Some(f) = &mut open { f.payload.extend_from_slice(b); } else { bad = true; } } else { bad = true; },
            Tok::Msg(m) => match m.cmd.as_str() {
                "begin" if open.is_none() && !done && m.params["id"] != "0" => {
                    open = Some(Frame {
                        id: m.params["id"].clone(),
                        cols: m.params.get("c").and_then(|v| v.parse().ok()),
                        rows: m.params.get("r").and_then(|v| v.parse().ok()),
                        payload: Vec::new(),
                    });
                }
                "end" if open.is_some() && !done && m.params.get("id").is_none_or(|id| id == &open.as_ref().unwrap().id) => done = true,
                _ => bad = true,
            },
            Tok::Da1 => bad = true,
        }
    });
    if bad || !done || !sc.flush().is_empty() { return None; }
    open
}

pub struct Session {
    scanner: Scanner,
    touch_seq: BTreeMap<String, u64>,
    next_touch: u64,
    reconciling: bool,
    announced: BTreeSet<String>,
    pub supported: Option<bool>,
    pub capabilities: Option<Capabilities>,
    pub token: Option<String>,
    pub lease: Lease,
    pub synced: bool,
    pub pending_gen: Option<u64>,
    pub viewports: BTreeMap<String, Viewport>,
    pub input_source: String,
}

impl Default for Session { fn default() -> Self { Self::new() } }

impl Session {
    pub fn new() -> Self {
        Self {
            scanner: Scanner::new(true, false), touch_seq: BTreeMap::new(), next_touch: 0,
            reconciling: false, announced: BTreeSet::new(), supported: None, capabilities: None,
            token: None, lease: Lease::Legacy, synced: false, pending_gen: None,
            viewports: BTreeMap::new(), input_source: "0".into(),
        }
    }

    pub fn is_supported(&self) -> bool { self.supported == Some(true) }

    pub fn probe(&mut self) -> &'static str {
        self.supported = None; self.capabilities = None; self.token = None;
        self.synced = false; self.pending_gen = None; self.reconciling = false;
        self.announced.clear(); self.scanner.detect_da1 = true;
        PROBE_SEQ
    }

    pub fn enter(&mut self, gen: Option<u64>) -> String {
        let (Some(tok), Some(caps)) = (&self.token, &self.capabilities) else { return String::new(); };
        if !self.is_supported() { return String::new(); }
        self.lease = Lease::Active; self.input_source = "0".into(); self.synced = false;
        self.pending_gen = gen; self.reconciling = true; self.announced.clear();
        self.scanner.detect_da1 = false;
        let vs = caps.version.to_string();
        let rs = if caps.version == 0 { caps.revision.to_string() } else { String::new() };
        let gs = gen.map(|n| n.to_string()).unwrap_or_default();
        encode("enter", &[("tok", tok), ("v", &vs), ("rev", &rs), ("gen", &gs)]).unwrap_or_default()
    }

    pub fn leave(&mut self) -> String {
        let Some(tok) = self.token.clone() else { return String::new(); };
        if !self.is_supported() || self.lease == Lease::Legacy { return String::new(); }
        self.lease = Lease::Legacy; self.viewports.clear(); self.touch_seq.clear();
        self.input_source = "0".into(); self.synced = false; self.pending_gen = None;
        self.reconciling = false; self.announced.clear();
        encode("leave", &[("tok", &tok)]).unwrap_or_default()
    }

    pub fn frame(&self, id: &str, payload: &[u8], dims: Option<(u16, u16)>) -> Result<Vec<u8>, &'static str> {
        if self.is_supported() { wrap_frame(id, payload, dims) } else { Ok(payload.to_vec()) }
    }

    pub fn canonical_viewport(&self) -> Option<&Viewport> {
        let mut best_vis: Option<(&Viewport, u64)> = None;
        for vp in self.viewports.values() {
            if !vp.vis { continue; }
            if vp.focus { return Some(vp); }
            let seq = self.touch_seq.get(&vp.id).copied().unwrap_or(0);
            if best_vis.is_none_or(|(_, b)| seq > b) { best_vis = Some((vp, seq)); }
        }
        best_vis.map(|(vp, _)| vp)
    }

    pub fn flush(&mut self) -> Vec<u8> { self.scanner.flush() }

    pub fn feed(&mut self, chunk: &[u8]) -> FeedResult {
        let mut res = FeedResult::default();
        let mut msgs = Vec::new();
        self.scanner.scan(chunk, &mut |tok| match tok {
            Tok::Pt(b) => res.passthrough.extend_from_slice(b),
            Tok::Da1 => res.da1 = true,
            Tok::Msg(m) => msgs.push(m),
        });
        for m in msgs { self.apply(&m); res.messages.push(m); }
        if res.da1 && self.supported.is_none() { self.supported = Some(false); }
        res
    }

    fn apply(&mut self, m: &Message) {
        let p = &m.params;
        match m.cmd.as_str() {
            "cap" => {
                let v: u32 = p["v"].parse().unwrap_or(0);
                let rev: u32 = p.get("rev").and_then(|s| s.parse().ok()).unwrap_or(0);
                let mf: u32 = p.get("max_frame").and_then(|s| s.parse().ok()).unwrap_or(DEFAULT_MAX_FRAME_BYTES);
                let feat = p.get("feat").map(|f| f.split(',').map(str::to_string).collect()).unwrap_or_default();
                let tok = p["tok"].clone();
                let ok = v == 0 && rev == 2;
                self.capabilities = Some(Capabilities { version: v, revision: rev, token: tok.clone(), max_frame_bytes: mf, features: feat });
                self.supported = Some(ok);
                self.token = ok.then_some(tok);
            }
            "vp" => {
                let id = &p["id"];
                let existed = self.viewports.contains_key(id);
                if !existed && (!p.contains_key("c") || !p.contains_key("r")) { return; }
                let prev_vis = self.viewports.get(id).map_or(true, |v| v.vis);
                if !existed {
                    self.viewports.insert(id.clone(), Viewport {
                        id: id.clone(), cols: 0, rows: 0, px: None, vis: true, focus: false, theme: None, img: false,
                    });
                }
                if p.get("focus").map(String::as_str) == Some("1") {
                    for o in self.viewports.values_mut() { o.focus = false; }
                }
                let vp = self.viewports.get_mut(id).unwrap();
                if let (Some(c), Some(r)) = (p.get("c"), p.get("r")) {
                    vp.cols = c.parse().unwrap_or(vp.cols);
                    vp.rows = r.parse().unwrap_or(vp.rows);
                }
                if let Some(px) = p.get("px") { vp.px = Some(px.clone()); }
                if let Some(vis) = p.get("vis") { vp.vis = vis == "1"; }
                if let Some(focus) = p.get("focus") { vp.focus = focus == "1"; }
                if let Some(th) = p.get("theme") { vp.theme = Some(th.clone()); }
                if let Some(img) = p.get("img") { vp.img = img == "1"; }
                let now_vis = vp.vis;
                self.next_touch += 1;
                self.touch_seq.insert(id.clone(), self.next_touch);
                if self.reconciling { self.announced.insert(id.clone()); }
                if prev_vis && !now_vis && self.input_source == *id { self.input_source = "0".into(); }
            }
            "rm" => {
                if let Some(id) = p.get("id") {
                    self.viewports.remove(id); self.touch_seq.remove(id);
                    if self.input_source == *id { self.input_source = "0".into(); }
                } else {
                    self.viewports.clear(); self.touch_seq.clear(); self.input_source = "0".into();
                }
            }
            "sync" => {
                if self.reconciling {
                    let gen = p.get("gen").and_then(|s| s.parse::<u64>().ok());
                    if self.pending_gen.is_some() && gen != self.pending_gen {
                        self.announced.clear();
                        return;
                    }
                    let stale: Vec<String> = self.viewports.keys().filter(|id| !self.announced.contains(*id)).cloned().collect();
                    for id in stale {
                        self.viewports.remove(&id); self.touch_seq.remove(&id);
                        if self.input_source == id { self.input_source = "0".into(); }
                    }
                    self.reconciling = false; self.pending_gen = None; self.announced.clear();
                }
                self.synced = true;
            }
            "in" => self.input_source = p["id"].clone(),
            _ => {}
        }
    }
}
