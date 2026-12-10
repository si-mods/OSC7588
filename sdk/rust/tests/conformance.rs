use osc7588::{encode, unwrap_frame, wrap_frame, Lease, Session};
use std::collections::BTreeMap;

#[derive(Debug)]
enum J {
    Null,
    Bool(bool),
    Num(u64),
    Str(String),
    Arr(Vec<J>),
    Obj(BTreeMap<String, J>),
}
impl J {
    fn as_str(&self) -> &str { match self { J::Str(s) => s, _ => panic!("expected str: {self:?}") } }
    fn as_u64(&self) -> u64 { match self { J::Num(n) => *n, _ => panic!("expected num: {self:?}") } }
    fn as_bool(&self) -> bool { match self { J::Bool(b) => *b, _ => panic!("expected bool: {self:?}") } }
    fn as_arr(&self) -> &[J] { match self { J::Arr(a) => a, _ => panic!("expected arr: {self:?}") } }
    fn get(&self, k: &str) -> Option<&J> { match self { J::Obj(m) => m.get(k), _ => None } }
    fn idx(&self, k: &str) -> &J { self.get(k).unwrap_or_else(|| panic!("missing key {k}")) }
}

fn parse_json(src: &str) -> J {
    fn ws(b: &[u8], i: &mut usize) { while *i < b.len() && b[*i].is_ascii_whitespace() { *i += 1; } }
    fn p_str(b: &[u8], i: &mut usize) -> String {
        *i += 1;
        let mut s = String::new();
        while b[*i] != b'"' {
            if b[*i] == b'\\' {
                *i += 1;
                match b[*i] {
                    b'"' => s.push('"'), b'\\' => s.push('\\'), b'/' => s.push('/'),
                    b'n' => s.push('\n'), b'r' => s.push('\r'), b't' => s.push('\t'),
                    b'u' => {
                        let hex = std::str::from_utf8(&b[*i + 1..*i + 5]).unwrap();
                        s.push(char::from_u32(u32::from_str_radix(hex, 16).unwrap()).unwrap());
                        *i += 4;
                    }
                    c => panic!("esc {c}"),
                }
            } else { s.push(b[*i] as char); }
            *i += 1;
        }
        *i += 1;
        s
    }
    fn p_val(b: &[u8], i: &mut usize) -> J {
        ws(b, i);
        match b[*i] {
            b'"' => J::Str(p_str(b, i)),
            b'{' => {
                *i += 1;
                let mut m = BTreeMap::new();
                loop {
                    ws(b, i);
                    if b[*i] == b'}' { *i += 1; break; }
                    let k = p_str(b, i);
                    ws(b, i);
                    assert_eq!(b[*i], b':');
                    *i += 1;
                    m.insert(k, p_val(b, i));
                    ws(b, i);
                    if b[*i] == b',' { *i += 1; } else { assert_eq!(b[*i], b'}'); *i += 1; break; }
                }
                J::Obj(m)
            }
            b'[' => {
                *i += 1;
                let mut a = Vec::new();
                loop {
                    ws(b, i);
                    if b[*i] == b']' { *i += 1; break; }
                    a.push(p_val(b, i));
                    ws(b, i);
                    if b[*i] == b',' { *i += 1; } else { assert_eq!(b[*i], b']'); *i += 1; break; }
                }
                J::Arr(a)
            }
            b't' => { *i += 4; J::Bool(true) }
            b'f' => { *i += 5; J::Bool(false) }
            b'n' => { *i += 4; J::Null }
            _ => {
                let start = *i;
                while *i < b.len() && b[*i].is_ascii_digit() { *i += 1; }
                J::Num(std::str::from_utf8(&b[start..*i]).unwrap().parse().unwrap())
            }
        }
    }
    let mut i = 0;
    p_val(src.as_bytes(), &mut i)
}

fn vectors() -> J {
    let path = concat!(env!("CARGO_MANIFEST_DIR"), "/../conformance/vectors.json");
    parse_json(&std::fs::read_to_string(path).unwrap())
}

#[test]
fn conformance_probe_and_fallback() {
    let v = vectors();
    let mut s = Session::new();
    assert_eq!(s.probe(), v.idx("probeSeq").as_str());
    let ps = v.idx("probeSupported");
    let res = s.feed(ps.idx("input").as_str().as_bytes());
    assert!(res.da1);
    assert_eq!(s.is_supported(), ps.idx("expectedSupported").as_bool());
    let cap = s.capabilities.as_ref().unwrap();
    let ec = ps.idx("expectedCapabilities");
    assert_eq!(cap.version, ec.idx("version").as_u64());
    assert_eq!(cap.max_viewports as u64, ec.idx("maxViewports").as_u64());
    assert_eq!(cap.max_frame_bytes as u64, ec.idx("maxFrameBytes").as_u64());
    let feats: Vec<&str> = ec.idx("features").as_arr().iter().map(|x| x.as_str()).collect();
    assert_eq!(cap.features, feats);
    assert_eq!(s.enter(1, Some(1)), ps.idx("expectedEnterSeq").as_str());
    assert_eq!(s.lease, Lease::Active);

    let mut leg = Session::new();
    leg.probe();
    let ul = v.idx("probeUnsupportedLegacy");
    let r2 = leg.feed(ul.idx("input").as_str().as_bytes());
    assert!(r2.da1);
    assert_eq!(leg.supported, Some(ul.idx("expectedSupported").as_bool()));
    assert_eq!(leg.enter(1, Some(1)), "");
    assert_eq!(leg.suspend(), "");
    assert_eq!(leg.resume(Some(1), Some(1)), "");
    assert_eq!(leg.leave(), "");
    assert_eq!(leg.frame("k7m2x9", ul.idx("framePayload").as_str().as_bytes(), None, false), ul.idx("expectedFrameOutput").as_str().as_bytes());

    let mut uv = Session::new();
    uv.probe();
    uv.feed(v.idx("probeUnsupportedVersion").idx("input").as_str().as_bytes());
    assert_eq!(uv.supported, Some(false));
    assert_eq!(uv.enter(1, None), "");

    let mut uf = Session::new();
    uf.probe();
    let puf = v.idx("probeUnknownParamsAndFeatures");
    uf.feed(puf.idx("input").as_str().as_bytes());
    assert!(uf.is_supported());
    assert_eq!(uf.capabilities.as_ref().unwrap().max_viewports, 8);
}

#[test]
fn conformance_viewport_lifecycle() {
    let v = vectors();
    let vl = v.idx("viewportLifecycle");
    let mut s = Session::new();
    s.probe();
    s.feed(vl.idx("probeInput").as_str().as_bytes());
    s.enter(1, Some(1));
    for ev in vl.idx("events").as_arr() {
        s.feed(ev.as_str().as_bytes());
    }
    assert_eq!(s.viewports.len() as u64, vl.idx("expectedViewportCount").as_u64());
    assert_eq!(s.active_viewport().unwrap().id, vl.idx("expectedActiveId").as_str());
    let mob = &s.viewports["p4q8n1"];
    let em = vl.idx("expectedMobile");
    assert_eq!(mob.cols as u64, em.idx("cols").as_u64());
    assert_eq!(mob.rows as u64, em.idx("rows").as_u64());
    assert_eq!(mob.px.as_deref(), Some(em.idx("px").as_str()));
    assert_eq!(mob.vis, em.idx("vis").as_bool());
    assert_eq!(mob.focus, em.idx("focus").as_bool());
    assert_eq!(mob.touch, em.idx("touch").as_bool());
    assert_eq!(mob.theme.as_deref(), Some(em.idx("theme").as_str()));
    assert_eq!(mob.img, em.idx("img").as_bool());

    for ev in vl.idx("afterRemoveEvents").as_arr() {
        s.feed(ev.as_str().as_bytes());
    }
    assert_eq!(s.viewports.len() as u64, vl.idx("expectedAfterRemoveCount").as_u64());
    assert_eq!(s.active_viewport().unwrap().id, vl.idx("expectedAfterRemoveActiveId").as_str());
    assert_eq!(s.suspend(), encode("mode", "suspend", &[]));
    assert_eq!(s.lease, Lease::Suspended);
    assert_eq!(s.resume(Some(1), Some(2)), encode("mode", "resume", &[("alt", "1"), ("gen", "2")]));
    assert_eq!(s.lease, Lease::Active);
    assert_eq!(s.leave(), encode("mode", "leave", &[]));
    assert_eq!(s.lease, Lease::Legacy);
}

#[test]
fn conformance_frames_chunked_and_malformed() {
    let v = vectors();
    let fw = v.idx("frameWrapping");
    let wire = wrap_frame(fw.idx("id").as_str(), fw.idx("payload").as_str().as_bytes(), Some(fw.idx("seq").as_u64()), fw.idx("full").as_bool());
    assert_eq!(wire, fw.idx("expectedWire").as_str().as_bytes());
    let f = unwrap_frame(&wire).unwrap();
    assert_eq!(f.id, fw.idx("id").as_str());
    assert_eq!(f.seq, Some(fw.idx("seq").as_u64()));
    assert_eq!(f.full, fw.idx("full").as_bool());
    assert_eq!(f.payload, fw.idx("payload").as_str().as_bytes());
    for bad in fw.idx("invalidFrames").as_arr() {
        assert!(unwrap_frame(bad.as_str().as_bytes()).is_none());
    }

    let cs = v.idx("chunkedStream");
    let mut s = Session::new();
    let (mut pt, mut msgs) = (Vec::new(), Vec::new());
    for &b in cs.idx("stream").as_str().as_bytes() {
        let r = s.feed(&[b]);
        pt.extend_from_slice(&r.passthrough);
        msgs.extend(r.messages);
    }
    pt.extend_from_slice(&s.flush());
    assert_eq!(pt, cs.idx("expectedPassthrough").as_str().as_bytes());
    let em = cs.idx("expectedMessages").as_arr();
    assert_eq!(msgs.len(), em.len());
    for (got, want) in msgs.iter().zip(em) {
        assert_eq!(got.group, want.idx("group").as_str());
        assert_eq!(got.verb, want.idx("verb").as_str());
        assert_eq!(got.params["id"], want.idx("id").as_str());
    }

    for c in v.idx("malformedIgnored").as_arr() {
        let mut s = Session::new();
        let r = s.feed(c.idx("input").as_str().as_bytes());
        assert_eq!(r.passthrough, c.idx("expectedPassthrough").as_str().as_bytes(), "{}", c.idx("name").as_str());
        assert_eq!(r.messages.len() as u64, c.idx("expectedMessageCount").as_u64(), "{}", c.idx("name").as_str());
        if let Some(da1) = c.get("expectedDa1") {
            assert_eq!(r.da1, da1.as_bool(), "{}", c.idx("name").as_str());
        }
    }

    let mut s = Session::new();
    let huge = format!("\x1b]7588;vp;add;id=k7m2x9;c=80;r=24;x={}\x1b\\clean", "a".repeat(4200));
    let r = s.feed(huge.as_bytes());
    assert!(r.messages.is_empty());
    assert_eq!(r.passthrough, b"clean");
}
