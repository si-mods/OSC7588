//! Zero-dependency OSC 7588 (MVS Draft v=0) Rust SDK.

use std::collections::BTreeMap;

pub const PROBE_SEQ: &str = "\x1b]7588;cap;q\x1b\\\x1b[c";
pub const MAX_MSG_BYTES: usize = 4096;
const HDR: &[u8] = b"\x1b]7588;";

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum Lease { Legacy, Active, Suspended }
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Message { pub group: String, pub verb: String, pub params: BTreeMap<String, String> }
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Capabilities { pub version: u64, pub max_viewports: u32, pub max_frame_bytes: u32, pub features: Vec<String> }
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Viewport { pub id: String, pub cols: u16, pub rows: u16, pub px: Option<String>, pub vis: bool, pub focus: bool, pub touch: bool, pub theme: Option<String>, pub img: bool }
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Frame { pub id: String, pub seq: Option<u64>, pub full: bool, pub payload: Vec<u8> }
#[derive(Debug, Default)]
pub struct FeedResult { pub passthrough: Vec<u8>, pub messages: Vec<Message>, pub da1: bool }
fn is_tok(s: &str) -> bool { !s.is_empty() && s.bytes().all(|b| matches!(b, b'a'..=b'z' | b'0'..=b'9' | b'_' | b'-')) }
fn is_val(s: &str) -> bool { !s.is_empty() && s.bytes().all(|b| matches!(b, 0x21..=0x3a | 0x3c..=0x7e)) }
fn is_vp(s: &str) -> bool { (6..=32).contains(&s.len()) && s != "0" && s.bytes().all(|b| b.is_ascii_alphanumeric() || matches!(b, b'.' | b'_' | b'-')) }
fn u64_in(s: &str, lo: u64, hi: u64) -> Option<u64> { (!s.is_empty() && s.bytes().all(|b| b.is_ascii_digit())).then(|| s.parse().ok()).flatten().filter(|&n| n >= lo && n <= hi) }
fn valid_param(cmd: &str, k: &str, v: &str) -> bool {
    match k {
        "id" => (cmd == "in;src" && v == "0") || is_vp(v),
        "c" | "r" => u64_in(v, 1, 1000).is_some(),
        "max" | "max_frame" => u64_in(v, 1, u32::MAX as u64).is_some(),
        "v" | "seq" | "gen" => u64_in(v, 0, u64::MAX).is_some(),
        "vis" | "focus" | "touch" | "img" | "alt" | "full" => v == "0" || v == "1",
        "theme" => v == "dark" || v == "light",
        "px" => v.split_once('x').is_some_and(|(w, h)| u64_in(w, 1, u32::MAX as u64).is_some() && u64_in(h, 1, u32::MAX as u64).is_some()),
        "feat" => v.split(',').all(is_tok),
        _ => true,
    }
}

pub fn encode(group: &str, verb: &str, pairs: &[(&str, &str)]) -> String {
    let mut out = format!("\x1b]7588;{group};{verb}");
    for (k, v) in pairs { if !v.is_empty() { out.push(';'); out.push_str(k); out.push('='); out.push_str(v); } }
    out.push_str("\x1b\\");
    out
}

pub fn wrap_frame(id: &str, payload: &[u8], seq: Option<u64>, full: bool) -> Vec<u8> {
    let seq_s = seq.map(|n| n.to_string()).unwrap_or_default();
    let mut b = vec![("id", id), ("seq", seq_s.as_str())];
    if full { b.push(("full", "1")); }
    let mut out = encode("f", "begin", &b).into_bytes();
    out.extend_from_slice(payload);
    out.extend_from_slice(encode("f", "end", &[("id", id), ("seq", seq_s.as_str())]).as_bytes());
    out
}

pub fn parse_body(raw: &[u8]) -> Option<Message> {
    let mut it = std::str::from_utf8(raw).ok()?.split(';');
    let (group, verb) = (it.next()?, it.next()?);
    if !is_tok(group) || !is_tok(verb) { return None; }
    let cmd = format!("{group};{verb}");
    let mut params = BTreeMap::new();
    for item in it {
        let (k, v) = item.split_once('=')?;
        if !is_tok(k) || !is_val(v) || params.contains_key(k) || !valid_param(&cmd, k, v) { return None; }
        params.insert(k.to_string(), v.to_string());
    }
    let req: &[&str] = match cmd.as_str() {
        "cap;r" => &["v", "max", "max_frame"], "vp;add" | "vp;resize" => &["id", "c", "r"], "vp;sync" => &["alt"],
        "vp;state" | "vp;redraw" | "vp;rm" | "in;src" | "f;begin" | "f;end" => &["id"], _ => &[],
    };
    req.iter().all(|k| params.contains_key(*k)).then(|| Message { group: group.into(), verb: verb.into(), params })
}
#[derive(Default)]
struct Scanner { buf: Vec<u8>, drop_osc: bool }
enum Tok<'a> { Pt(&'a [u8]), Msg(Message), Da1 }
pub struct Session {
    scanner: Scanner, pub supported: Option<bool>, pub capabilities: Option<Capabilities>,
    pub lease: Lease, pub viewports: BTreeMap<String, Viewport>, pub input_source: String,
}

impl Default for Session { fn default() -> Self { Self::new() } }
impl Session {
    pub fn new() -> Self { Self { scanner: Scanner::default(), supported: None, capabilities: None, lease: Lease::Legacy, viewports: BTreeMap::new(), input_source: "0".into() } }
    pub fn is_supported(&self) -> bool { self.supported == Some(true) }
    pub fn probe(&mut self) -> &'static str { self.supported = None; PROBE_SEQ }
    pub fn enter(&mut self, alt: u8, gen: Option<u64>) -> String { self.mode("enter", Some(alt), gen) }
    pub fn suspend(&mut self) -> String { if self.lease == Lease::Active { self.mode("suspend", None, None) } else { String::new() } }
    pub fn resume(&mut self, alt: Option<u8>, gen: Option<u64>) -> String { self.mode("resume", alt, gen) }
    pub fn leave(&mut self) -> String { if self.lease == Lease::Legacy { String::new() } else { self.viewports.clear(); self.input_source = "0".into(); self.mode("leave", None, None) } }
    fn mode(&mut self, verb: &str, alt: Option<u8>, gen: Option<u64>) -> String {
        if !self.is_supported() { return String::new(); }
        self.lease = match verb { "enter" | "resume" => Lease::Active, "suspend" => Lease::Suspended, _ => Lease::Legacy };
        let (a, g) = (alt.map(|n| n.to_string()).unwrap_or_default(), gen.map(|n| n.to_string()).unwrap_or_default());
        encode("mode", verb, &[("alt", &a), ("gen", &g)])
    }
    pub fn frame(&self, id: &str, payload: &[u8], seq: Option<u64>, full: bool) -> Vec<u8> { if self.is_supported() { wrap_frame(id, payload, seq, full) } else { payload.to_vec() } }
    pub fn active_viewport(&self) -> Option<&Viewport> {
        if self.input_source != "0" { if let Some(vp) = self.viewports.get(&self.input_source) { return Some(vp); } }
        self.viewports.values().find(|v| v.focus).or_else(|| self.viewports.values().find(|v| v.vis))
    }
    pub fn flush(&mut self) -> Vec<u8> {
        let out = if self.scanner.drop_osc || self.scanner.buf.starts_with(HDR) { Vec::new() } else { std::mem::take(&mut self.scanner.buf) };
        self.scanner.buf.clear(); self.scanner.drop_osc = false; out
    }
    pub fn feed(&mut self, chunk: &[u8]) -> FeedResult {
        let mut res = FeedResult::default();
        let (sup, caps, vps, src) = (&mut self.supported, &mut self.capabilities, &mut self.viewports, &mut self.input_source);
        self.scanner.scan(chunk, &mut |tok| match tok {
            Tok::Pt(b) => res.passthrough.extend_from_slice(b),
            Tok::Da1 => { res.da1 = true; if sup.is_none() { *sup = Some(false); } }
            Tok::Msg(m) => { Self::apply_parts(&m, sup, caps, vps, src); res.messages.push(m); }
        });
        res
    }

    fn apply_parts(m: &Message, sup: &mut Option<bool>, caps: &mut Option<Capabilities>, vps: &mut BTreeMap<String, Viewport>, src: &mut String) {
        let p = &m.params;
        match (m.group.as_str(), m.verb.as_str()) {
            ("cap", "r") => {
                let v = p["v"].parse().unwrap_or(0);
                *caps = Some(Capabilities { version: v, max_viewports: p["max"].parse().unwrap_or(0), max_frame_bytes: p["max_frame"].parse().unwrap_or(0), features: p.get("feat").map(|f| f.split(',').map(str::to_string).collect()).unwrap_or_default() });
                *sup = Some(v == 0);
            }
            ("vp", "add" | "resize" | "state") => {
                let id = &p["id"];
                if m.verb == "add" && !vps.contains_key(id) {
                    vps.insert(id.clone(), Viewport { id: id.clone(), cols: 0, rows: 0, px: None, vis: true, focus: false, touch: false, theme: None, img: false });
                }
                let Some(vp) = vps.get_mut(id) else { return; };
                if let (Some(c), Some(r)) = (p.get("c"), p.get("r")) { vp.cols = c.parse().unwrap_or(vp.cols); vp.rows = r.parse().unwrap_or(vp.rows); }
                if let Some(px) = p.get("px") { vp.px = Some(px.clone()); }
                if let Some(th) = p.get("theme") { vp.theme = Some(th.clone()); }
                for (k, d) in [("vis", &mut vp.vis), ("touch", &mut vp.touch), ("img", &mut vp.img)] { if let Some(v) = p.get(k) { *d = v == "1"; } }
                if let Some(v) = p.get("focus") {
                    let f = v == "1";
                    if f { for o in vps.values_mut() { o.focus = false; } }
                    if let Some(vp) = vps.get_mut(id) { vp.focus = f; }
                }
            }
            ("vp", "rm") => { vps.remove(&p["id"]); if *src == p["id"] { *src = "0".into(); } }
            ("vp", "reset") => { vps.clear(); *src = "0".into(); }
            ("in", "src") => *src = p["id"].clone(),
            _ => {}
        }
    }
}

impl Scanner {
    fn scan(&mut self, chunk: &[u8], on_tok: &mut dyn FnMut(Tok<'_>)) {
        self.buf.extend_from_slice(chunk);
        while !self.buf.is_empty() {
            if !self.drop_osc && !self.buf.starts_with(HDR) {
                if self.buf[0] != 0x1b {
                    let end = self.buf.iter().position(|&b| b == 0x1b).unwrap_or(self.buf.len());
                    on_tok(Tok::Pt(&self.buf[..end])); self.buf.drain(..end); continue;
                }
                if self.buf.len() < 2 || (self.buf[1] == b']' && HDR.starts_with(&self.buf)) { break; }
                if self.buf[1] == b'[' {
                    let mut i = if self.buf.get(2) == Some(&b'?') { 3 } else { 2 };
                    while i < self.buf.len() && i < 64 && (self.buf[i].is_ascii_digit() || self.buf[i] == b';') { i += 1; }
                    if i < self.buf.len() && self.buf[i] == b'c' { on_tok(Tok::Da1); self.buf.drain(..i + 1); continue; }
                    if i == self.buf.len() && self.buf.len() < 64 { break; }
                }
                let cut = if self.buf[1] == 0x1b { 1 } else { 2 };
                on_tok(Tok::Pt(&self.buf[..cut])); self.buf.drain(..cut); continue;
            }
            let off = if self.drop_osc { 0 } else { HDR.len() };
            let Some(rel) = self.buf[off..].iter().position(|&b| matches!(b, 0x07 | 0x18 | 0x1a | 0x9c | 0x9d | 0x1b)) else {
                if self.buf.len() > MAX_MSG_BYTES { self.drop_osc = true; self.buf.clear(); } break;
            };
            let i = off + rel;
            if self.buf[i] == 0x1b && i + 1 == self.buf.len() { break; }
            if !self.drop_osc && i + 2 <= MAX_MSG_BYTES && self.buf[i] == 0x1b && self.buf[i + 1] == b'\\' {
                if let Some(m) = parse_body(&self.buf[HDR.len()..i]) { on_tok(Tok::Msg(m)); }
            }
            let cut = if self.buf[i] == 0x1b && self.buf.get(i + 1) == Some(&b'\\') { i + 2 } else if self.buf[i] == 0x1b { i } else { i + 1 };
            self.buf.drain(..cut); self.drop_osc = false;
        }
    }
}

pub fn unwrap_frame(input: &[u8]) -> Option<Frame> {
    let (mut sc, mut open, mut done, mut bad) = (Scanner::default(), None::<Frame>, None::<Frame>, false);
    sc.scan(input, &mut |tok| match tok {
        Tok::Pt(b) if !bad && done.is_none() => if let Some(f) = &mut open { f.payload.extend_from_slice(b); } else { bad = true; },
        Tok::Msg(m) if !bad => {
            let seq = m.params.get("seq").and_then(|v| v.parse().ok());
            match (m.group.as_str(), m.verb.as_str()) {
                ("f", "begin") if open.is_none() => open = Some(Frame { id: m.params["id"].clone(), seq, full: m.params.get("full").is_some_and(|v| v == "1"), payload: Vec::new() }),
                ("f", "end") if open.is_some() && done.is_none() && open.as_ref().unwrap().id == m.params["id"] && open.as_ref().unwrap().seq == seq => done = open.take(),
                _ => bad = true,
            }
        }
        _ => bad = true,
    });
    (!bad).then_some(done).flatten()
}
