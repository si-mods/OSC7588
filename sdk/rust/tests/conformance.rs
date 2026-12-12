use osc7588::{encode, unwrap_frame, wrap_frame, Lease, Session, MAX_BODY_BYTES};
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
        let mut raw = Vec::new();
        while b[*i] != b'"' {
            if b[*i] == b'\\' {
                *i += 1;
                match b[*i] {
                    b'"' => raw.push(b'"'), b'\\' => raw.push(b'\\'), b'/' => raw.push(b'/'),
                    b'n' => raw.push(b'\n'), b'r' => raw.push(b'\r'), b't' => raw.push(b'\t'),
                    b'u' => {
                        let hex = std::str::from_utf8(&b[*i + 1..*i + 5]).unwrap();
                        let ch = char::from_u32(u32::from_str_radix(hex, 16).unwrap()).unwrap();
                        let mut enc = [0u8; 4];
                        raw.extend_from_slice(ch.encode_utf8(&mut enc).as_bytes());
                        *i += 4;
                    }
                    c => panic!("esc {c}"),
                }
            } else { raw.push(b[*i]); }
            *i += 1;
        }
        *i += 1;
        String::from_utf8(raw).unwrap()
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
    assert_eq!(cap.version as u64, ec.idx("version").as_u64());
    assert_eq!(cap.revision as u64, ec.idx("revision").as_u64());
    assert_eq!(cap.token, ec.idx("token").as_str());
    assert_eq!(cap.max_frame_bytes as u64, ec.idx("maxFrameBytes").as_u64());
    let feats: Vec<&str> = ec.idx("features").as_arr().iter().map(|x| x.as_str()).collect();
    assert_eq!(cap.features, feats);
    assert_eq!(s.enter(Some(1)), ps.idx("expectedEnterSeq").as_str());
    assert_eq!(s.lease, Lease::Active);

    // Subsequent DA1 after probe settled passes through
    let after = s.feed(b"\x1b[?62;22c");
    assert!(!after.da1);
    assert_eq!(after.passthrough, b"\x1b[?62;22c");

    // Unsolicited cap while ACTIVE must NOT overwrite token or capabilities
    let cs = v.idx("capSecurity");
    s.feed(cs.idx("unsolicitedCapWhileActive").as_str().as_bytes());
    assert_eq!(s.token.as_deref(), Some(ec.idx("token").as_str()));
    assert_eq!(s.capabilities.as_ref().unwrap().token, ec.idx("token").as_str());

    assert_eq!(s.leave(), ps.idx("expectedLeaveSeq").as_str());
    assert_eq!(s.lease, Lease::Legacy);
    assert!(s.token.is_none());
    assert_eq!(s.enter(Some(2)), "");
    assert_eq!(s.leave(), "");

    // cap arriving after DA1 in the same chunk must be ignored
    let mut s_late = Session::new();
    s_late.probe();
    let r_late = s_late.feed(cs.idx("capAfterDa1SameChunk").as_str().as_bytes());
    assert!(r_late.da1);

    // Interleaved user input between cap and DA1 across every split boundary + 1-byte streaming
    let iv = v.idx("probeInterleavedSplit");
    let raw = iv.idx("input").as_str().as_bytes();
    let want_sup = iv.idx("expectedSupported").as_bool();
    let want_tok = iv.idx("expectedToken").as_str();
    let want_pt = iv.idx("expectedPassthrough").as_str().as_bytes();
    for cut in 1..raw.len() {
        let mut sc = Session::new();
        sc.probe();
        let r1 = sc.feed(&raw[..cut]);
        let r2 = sc.feed(&raw[cut..]);
        assert!(r1.da1 || r2.da1, "da1 cut={cut}");
        assert_eq!(sc.is_supported(), want_sup, "supported cut={cut}");
        assert_eq!(sc.token.as_deref(), Some(want_tok), "token cut={cut}");
        let mut pt = r1.passthrough;
        pt.extend_from_slice(&r2.passthrough);
        assert_eq!(pt, want_pt, "passthrough cut={cut}");
    }
    let mut s1 = Session::new();
    s1.probe();
    let mut da1_seen = false;
    let mut pt1 = Vec::new();
    for b in raw {
        let r = s1.feed(&[*b]);
        da1_seen |= r.da1;
        pt1.extend_from_slice(&r.passthrough);
    }
    assert!(da1_seen);
    assert_eq!(s1.is_supported(), want_sup);
    assert_eq!(s1.token.as_deref(), Some(want_tok));
    assert_eq!(pt1, want_pt);
    assert_eq!(s_late.supported, Some(false));
    assert!(s_late.token.is_none());
    assert!(s_late.capabilities.is_none());

    let mut leg = Session::new();
    leg.probe();
    let ul = v.idx("probeUnsupportedLegacy");
    let r2 = leg.feed(ul.idx("input").as_str().as_bytes());
    assert!(r2.da1);
    assert_eq!(leg.supported, Some(ul.idx("expectedSupported").as_bool()));
    assert_eq!(leg.enter(Some(1)), "");
    assert_eq!(leg.leave(), "");
    assert_eq!(leg.frame("k7m2x9", ul.idx("framePayload").as_str().as_bytes(), None).unwrap(), ul.idx("expectedFrameOutput").as_str().as_bytes());
    let after_leg = leg.feed(b"\x1b[?62;22c");
    assert!(!after_leg.da1);
    assert_eq!(after_leg.passthrough, b"\x1b[?62;22c");

    for key in ["probeUnsupportedVersion", "probeWrongDraftRev"] {
        let mut uv = Session::new();
        uv.probe();
        uv.feed(v.idx(key).idx("input").as_str().as_bytes());
        assert_eq!(uv.supported, Some(false), "{key}");
        assert_eq!(uv.enter(None), "", "{key}");
    }

    let mut uf = Session::new();
    uf.probe();
    let puf = v.idx("probeUnknownParamsAndFeatures");
    let r_uf = uf.feed(puf.idx("input").as_str().as_bytes());
    assert!(uf.is_supported());
    assert_eq!(uf.capabilities.as_ref().unwrap().max_frame_bytes, 4_194_304);
    assert_eq!(uf.capabilities.as_ref().unwrap().features, vec!["future_feat"]);
    assert_eq!(r_uf.messages[0].params["constructor"], "1");
    assert_eq!(r_uf.messages[0].params["__proto__"], "pollute");
}

#[test]
fn conformance_viewport_lifecycle_and_pipelined_sync() {
    let v = vectors();
    let vl = v.idx("viewportLifecycle");
    let mut s = Session::new();
    s.probe();
    s.feed(vl.idx("probeInput").as_str().as_bytes());
    s.enter(Some(1));
    for ev in vl.idx("events").as_arr() {
        s.feed(ev.as_str().as_bytes());
    }
    assert_eq!(s.viewports.len() as u64, vl.idx("expectedViewportCount").as_u64());
    assert_eq!(s.input_source, vl.idx("expectedInputSource").as_str());
    assert_eq!(s.canonical_viewport().unwrap().id, vl.idx("expectedCanonicalId").as_str());
    let mob = &s.viewports["p4q8n1"];
    let em = vl.idx("expectedMobile");
    assert_eq!(mob.cols as u64, em.idx("cols").as_u64());
    assert_eq!(mob.rows as u64, em.idx("rows").as_u64());
    assert_eq!(mob.px.as_deref(), Some(em.idx("px").as_str()));
    assert_eq!(mob.vis, em.idx("vis").as_bool());
    assert_eq!(mob.focus, em.idx("focus").as_bool());
    assert_eq!(mob.theme.as_deref(), Some(em.idx("theme").as_str()));
    assert_eq!(mob.img, em.idx("img").as_bool());

    for ev in vl.idx("orderingEvents").as_arr() { s.feed(ev.as_str().as_bytes()); }
    assert_eq!(s.canonical_viewport().unwrap().id, vl.idx("expectedAfterAddOrderCanonicalId").as_str());
    s.feed(vl.idx("touchUpdateEvent").as_str().as_bytes());
    assert_eq!(s.canonical_viewport().unwrap().id, vl.idx("expectedAfterTouchCanonicalId").as_str());
    s.feed(vl.idx("focusTransferEvent").as_str().as_bytes());
    assert_eq!(s.canonical_viewport().unwrap().id, vl.idx("expectedAfterFocusCanonicalId").as_str());

    for ev in vl.idx("removeEvents").as_arr() { s.feed(ev.as_str().as_bytes()); }
    assert_eq!(s.viewports.len() as u64, vl.idx("expectedAfterRemoveCount").as_u64());
    assert_eq!(s.canonical_viewport().unwrap().id, vl.idx("expectedAfterRemoveCanonicalId").as_str());

    s.feed(vl.idx("clearAllEvent").as_str().as_bytes());
    assert!(s.viewports.is_empty());
    assert_eq!(s.input_source, "0");
    assert!(s.canonical_viewport().is_none());

    // Pipelined enter + uint64 max gen reconciliation
    let pe = v.idx("pipelinedEnterSync");
    let mut sp = Session::new();
    sp.probe();
    sp.feed(pe.idx("probeInput").as_str().as_bytes());
    sp.enter(Some(1));
    for ev in pe.idx("initialEvents").as_arr() { sp.feed(ev.as_str().as_bytes()); }
    assert!(sp.synced);
    assert_eq!(sp.viewports.len(), 2);

    sp.enter(Some(pe.idx("reenterGen").as_str().parse::<u64>().unwrap()));
    assert!(!sp.synced);
    for ev in pe.idx("staleEvents").as_arr() { sp.feed(ev.as_str().as_bytes()); }
    assert!(!sp.synced);
    assert_eq!(sp.viewports.len(), 2);

    for ev in pe.idx("freshEvents").as_arr() { sp.feed(ev.as_str().as_bytes()); }
    assert!(sp.synced);
    let surviving: Vec<&str> = sp.viewports.keys().map(String::as_str).collect();
    let expected: Vec<&str> = pe.idx("expectedSurvivingIds").as_arr().iter().map(|x| x.as_str()).collect();
    assert_eq!(surviving, expected);
}

#[test]
fn conformance_frames_chunked_malformed_and_boundaries() {
    let v = vectors();
    let fw = v.idx("frameWrapping");
    let wire = wrap_frame(
        fw.idx("id").as_str(),
        fw.idx("payload").as_str().as_bytes(),
        Some((fw.idx("cols").as_u64() as u16, fw.idx("rows").as_u64() as u16)),
    ).unwrap();
    assert_eq!(wire, fw.idx("expectedWire").as_str().as_bytes());
    let f = unwrap_frame(&wire).unwrap();
    assert_eq!(f.id, fw.idx("id").as_str());
    assert_eq!(f.cols, Some(fw.idx("cols").as_u64() as u16));
    assert_eq!(f.rows, Some(fw.idx("rows").as_u64() as u16));
    assert_eq!(f.payload, fw.idx("payload").as_str().as_bytes());

    for vf in fw.idx("validFrames").as_arr() {
        let name = vf.idx("name").as_str();
        let got = unwrap_frame(vf.idx("wire").as_str().as_bytes()).unwrap_or_else(|| panic!("failed {name}"));
        assert_eq!(got.id, vf.idx("expectedId").as_str(), "{name}");
        assert_eq!(got.cols.map(|n| n as u64), vf.get("expectedCols").map(|x| x.as_u64()), "{name}");
        assert_eq!(got.rows.map(|n| n as u64), vf.get("expectedRows").map(|x| x.as_u64()), "{name}");
        assert_eq!(got.payload, vf.idx("expectedPayload").as_str().as_bytes(), "{name}");
    }
    for bad in fw.idx("invalidFrames").as_arr() {
        assert!(unwrap_frame(bad.as_str().as_bytes()).is_none(), "{}", bad.as_str());
    }

    assert!(wrap_frame("0", b"bad", None).is_err());
    assert!(wrap_frame("k7m2x9", b"hi\x1b]7588;end\x1b\\", None).is_err());
    assert!(encode("enter", &[]).is_err());
    assert!(encode("vp", &[("id", "k7m2x9"), ("c", "4097"), ("r", "24")]).is_err());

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
        assert_eq!(got.cmd, want.idx("cmd").as_str());
        assert_eq!(got.params["id"], want.idx("id").as_str());
    }

    for vm in v.idx("validMessages").as_arr() {
        let name = vm.idx("name").as_str();
        let mut s = Session::new();
        let r = s.feed(vm.idx("input").as_str().as_bytes());
        assert_eq!(r.messages.len(), 1, "{name}");
        assert_eq!(r.messages[0].cmd, vm.idx("expectedCmd").as_str(), "{name}");
        if let Some(id) = vm.get("expectedId") {
            assert_eq!(r.messages[0].params["id"], id.as_str(), "{name}");
        }
    }

    for c in v.idx("malformedIgnored").as_arr() {
        let name = c.idx("name").as_str();
        let mut s = Session::new();
        let r = s.feed(c.idx("input").as_str().as_bytes());
        assert_eq!(r.passthrough, c.idx("expectedPassthrough").as_str().as_bytes(), "{name}");
        assert_eq!(r.messages.len() as u64, c.idx("expectedMessageCount").as_u64(), "{name}");
        if let Some(da1) = c.get("expectedDa1") {
            assert_eq!(r.da1, da1.as_bool(), "{name}");
        }
    }

    // Exact 4096-byte body accepted across split ST
    let prefix = "future;x=";
    let body4096 = format!("{prefix}{}", "a".repeat(MAX_BODY_BYTES - prefix.len()));
    assert_eq!(body4096.len(), MAX_BODY_BYTES);
    let mut s4096 = Session::new();
    assert!(s4096.feed(format!("\x1b]7588;{body4096}\x1b").as_bytes()).messages.is_empty());
    let r4096 = s4096.feed(b"\\ok");
    assert_eq!(r4096.messages.len(), 1);
    assert_eq!(r4096.messages[0].cmd, "future");
    assert_eq!(r4096.passthrough, b"ok");

    // 4097-byte body rejected + multi-chunk drop recovery with split ST
    let body4097 = format!("{prefix}{}", "a".repeat(MAX_BODY_BYTES + 1 - prefix.len()));
    let mut sdrop = Session::new();
    assert!(sdrop.feed(format!("\x1b]7588;{body4097}").as_bytes()).messages.is_empty());
    assert!(sdrop.feed(&vec![b'b'; 8192]).passthrough.is_empty());
    assert!(sdrop.feed(format!("{}\x1b", "c".repeat(100)).as_bytes()).passthrough.is_empty());
    let rec = sdrop.feed(b"\\clean");
    assert!(rec.messages.is_empty());
    assert_eq!(rec.passthrough, b"clean");
}
