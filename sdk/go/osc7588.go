// Package osc7588 implements a zero-dependency OSC 7588 (MVS Draft v=0) SDK.
package osc7588

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

const ProbeSeq, MaxMsgBytes = "\x1b]7588;cap;q\x1b\\\x1b[c", 4096

var (
	hdr, reTok, reVal = []byte("\x1b]7588;"), regexp.MustCompile(`^[a-z0-9_-]+$`), regexp.MustCompile(`^[\x21-\x3a\x3c-\x7e]+$`)
	reDA1, reDA1Part  = regexp.MustCompile(`^\x1b\[\??[0-9;]*c`), regexp.MustCompile(`^\x1b\[\??[0-9;]*$`)
	reVp, reBit       = regexp.MustCompile(`^[A-Za-z0-9._-]{6,32}$`), regexp.MustCompile(`^[01]$`)
	reDim             = regexp.MustCompile(`^([1-9][0-9]{0,2}|1000)$`)
	paramRe           = map[string]*regexp.Regexp{
		"c": reDim, "r": reDim, "vis": reBit, "focus": reBit, "touch": reBit, "img": reBit, "alt": reBit, "full": reBit,
		"theme": regexp.MustCompile(`^(dark|light)$`), "feat": regexp.MustCompile(`^[a-z0-9_-]+(,[a-z0-9_-]+)*$`), "px": regexp.MustCompile(`^[1-9][0-9]*x[1-9][0-9]*$`),
	}
	reqKeys = map[string]string{
		"cap;r": "v,max,max_frame", "vp;add": "id,c,r", "vp;sync": "alt", "vp;resize": "id,c,r",
		"vp;state": "id", "vp;redraw": "id", "vp;rm": "id", "in;src": "id", "f;begin": "id", "f;end": "id",
	}
)

type Message struct{ Group, Verb string; Params map[string]string }
type Capabilities struct{ Version uint64; MaxViewports, MaxFrameBytes uint32; Features []string }
type Viewport struct{ ID, Px, Theme string; Cols, Rows int; Vis, Focus, Touch, Img bool }
type Frame struct{ ID, Payload string; Seq *uint64; Full bool }
type Session struct {
	buf          []byte
	drop         bool
	Supported    *bool
	Capabilities *Capabilities
	Lease        string
	Viewports    map[string]*Viewport
	InputSource  string
}

func okU(s string, bits int, min1 bool) bool { v, e := strconv.ParseUint(s, 10, bits); return e == nil && (!min1 || v > 0) }
func Encode(group, verb string, pairs ...string) string {
	out := "\x1b]7588;" + group + ";" + verb
	for _, kv := range pairs {
		if _, v, ok := strings.Cut(kv, "="); ok && v != "" {
			out += ";" + kv
		}
	}
	return out + "\x1b\\"
}
func WrapFrame(id string, payload []byte, seq *uint64, full bool) []byte {
	var b, e []string
	b, e = append(b, "id="+id), append(e, "id="+id)
	if seq != nil {
		s := fmt.Sprintf("seq=%d", *seq)
		b, e = append(b, s), append(e, s)
	}
	if full {
		b = append(b, "full=1")
	}
	return append(append([]byte(Encode("f", "begin", b...)), payload...), Encode("f", "end", e...)...)
}
func ParseBody(raw []byte) *Message {
	p := strings.Split(string(raw), ";")
	if len(p) < 2 || !reTok.MatchString(p[0]) || !reTok.MatchString(p[1]) {
		return nil
	}
	cmd, kv := p[0]+";"+p[1], make(map[string]string, len(p)-2)
	for _, item := range p[2:] {
		k, v, ok := strings.Cut(item, "=")
		a, b, hx := strings.Cut(v, "x")
		if !ok || !reTok.MatchString(k) || !reVal.MatchString(v) || kv[k] != "" || (paramRe[k] != nil && !paramRe[k].MatchString(v)) ||
			(k == "id" && !(cmd == "in;src" && v == "0") && !reVp.MatchString(v)) || ((k == "v" || k == "seq" || k == "gen") && !okU(v, 64, false)) ||
			((k == "max" || k == "max_frame") && !okU(v, 32, true)) || (k == "px" && (!hx || !okU(a, 32, true) || !okU(b, 32, true))) {
			return nil
		}
		kv[k] = v
	}
	for _, k := range strings.Split(reqKeys[cmd], ",") {
		if k != "" && kv[k] == "" {
			return nil
		}
	}
	return &Message{Group: p[0], Verb: p[1], Params: kv}
}
func (s *Session) Ok() bool    { return s.Supported != nil && *s.Supported }
func (s *Session) Probe() string { s.Supported, s.Lease, s.InputSource = nil, "legacy", "0"; return ProbeSeq }
func (s *Session) Frame(id string, payload []byte, seq *uint64, full bool) []byte {
	if !s.Ok() {
		return payload
	}
	return WrapFrame(id, payload, seq, full)
}
func (s *Session) Mode(verb string, pairs ...string) string {
	if !s.Ok() || (verb == "suspend" && s.Lease != "active") || (verb == "leave" && s.Lease != "active" && s.Lease != "suspended") {
		return ""
	}
	s.Lease = map[string]string{"enter": "active", "resume": "active", "suspend": "suspended", "leave": "legacy"}[verb]
	if verb == "leave" {
		s.InputSource = "0"
		clear(s.Viewports)
	}
	return Encode("mode", verb, pairs...)
}
func (s *Session) ActiveViewport() *Viewport {
	if vp := s.Viewports[s.InputSource]; s.InputSource != "0" && vp != nil {
		return vp
	}
	var vis *Viewport
	for _, vp := range s.Viewports {
		if vp.Focus {
			return vp
		}
		if vp.Vis && vis == nil {
			vis = vp
		}
	}
	return vis
}
func (s *Session) Flush() []byte {
	if bytes.HasPrefix(s.buf, hdr) || s.drop {
		s.buf, s.drop = nil, false
		return nil
	}
	out := s.buf
	s.buf = nil
	return out
}
func (s *Session) Feed(chunk []byte) (pt []byte, msgs []Message, da1 bool) {
	s.scan(chunk, func(b []byte) { pt = append(pt, b...) }, func(m *Message) { msgs = append(msgs, *m); s.apply(m) },
		func() { da1 = true; if s.Supported == nil { f := false; s.Supported = &f } })
	return
}
func (s *Session) scan(chunk []byte, onPt func([]byte), onMsg func(*Message), onDA1 func()) {
	s.buf = append(s.buf, chunk...)
	emit := func(n int) { onPt(s.buf[:n]); s.buf = s.buf[n:] }
	for len(s.buf) > 0 {
		if !s.drop && !bytes.HasPrefix(s.buf, hdr) {
			if i := bytes.IndexByte(s.buf, 0x1b); i != 0 {
				if i < 0 { i = len(s.buf) }
				emit(i); continue
			}
			if len(s.buf) < 2 || (s.buf[1] == ']' && bytes.HasPrefix(hdr, s.buf)) { return }
			if m := reDA1.FindIndex(s.buf); m != nil { onDA1(); s.buf = s.buf[m[1]:]; continue }
			if len(s.buf) < 64 && reDA1Part.Match(s.buf) { return }
			if s.buf[1] == 0x1b { emit(1) } else { emit(2) }
			continue
		}
		off := len(hdr); if s.drop { off = 0 }
		rel := bytes.IndexAny(s.buf[off:], "\x07\x18\x1a\x9c\x9d\x1b")
		if rel < 0 { if len(s.buf) > MaxMsgBytes { s.drop, s.buf = true, nil }; return }
		i := off + rel
		if s.buf[i] == 0x1b && i+1 == len(s.buf) { return }
		if !s.drop && i+2 <= MaxMsgBytes && s.buf[i] == 0x1b && s.buf[i+1] == '\\' {
			if m := ParseBody(s.buf[len(hdr):i]); m != nil { onMsg(m) }
		}
		if s.buf[i] == 0x1b && s.buf[i+1] == '\\' { i += 2 } else if s.buf[i] != 0x1b { i++ }
		s.buf, s.drop = s.buf[i:], false
	}
}
func (s *Session) apply(m *Message) {
	p := m.Params; if s.Viewports == nil { s.Viewports = map[string]*Viewport{} }
	switch m.Group + ";" + m.Verb {
	case "cap;r":
		v, _ := strconv.ParseUint(p["v"], 10, 64); mx, _ := strconv.ParseUint(p["max"], 10, 32); mf, _ := strconv.ParseUint(p["max_frame"], 10, 32)
		var ft []string; if p["feat"] != "" { ft = strings.Split(p["feat"], ",") }
		s.Capabilities = &Capabilities{v, uint32(mx), uint32(mf), ft}; sup := v == 0; s.Supported = &sup
	case "vp;add", "vp;resize", "vp;state":
		vp := s.Viewports[p["id"]]
		if m.Verb == "add" && vp == nil { vp = &Viewport{ID: p["id"], Vis: true}; s.Viewports[p["id"]] = vp }
		if vp == nil { return }
		if p["c"] != "" { vp.Cols, _ = strconv.Atoi(p["c"]); vp.Rows, _ = strconv.Atoi(p["r"]) }
		if p["px"] != "" { vp.Px = p["px"] }; if p["theme"] != "" { vp.Theme = p["theme"] }
		for k, d := range map[string]*bool{"vis": &vp.Vis, "touch": &vp.Touch, "img": &vp.Img} { if v, ok := p[k]; ok { *d = v == "1" } }
		if v, ok := p["focus"]; ok { for _, o := range s.Viewports { o.Focus = (o == vp && v == "1") || (v != "1" && o.Focus && o != vp) } }
	case "vp;rm": delete(s.Viewports, p["id"]); if s.InputSource == p["id"] { s.InputSource = "0" }
	case "vp;reset": clear(s.Viewports); s.InputSource = "0"
	case "in;src": s.InputSource = p["id"]
	}
}
func UnwrapFrame(input []byte) *Frame {
	var s Session; var open, done *Frame; bad := false
	s.scan(input, func(b []byte) { if open == nil || done != nil { bad = true } else { open.Payload += string(b) } },
		func(m *Message) {
			seq, err := strconv.ParseUint(m.Params["seq"], 10, 64); var sp *uint64; if err == nil { sp = &seq }
			if m.Group == "f" && m.Verb == "begin" && open == nil { open = &Frame{ID: m.Params["id"], Seq: sp, Full: m.Params["full"] == "1"} } else if m.Group == "f" && m.Verb == "end" && open != nil && done == nil && m.Params["id"] == open.ID && ((sp == nil && open.Seq == nil) || (sp != nil && open.Seq != nil && *sp == *open.Seq)) {
				done = open
			} else { bad = true }
		}, func() { bad = true })
	if bad { return nil }; return done
}
