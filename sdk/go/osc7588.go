// Package osc7588 implements a zero-dependency OSC 7588 (MVS Draft 0.2, v=0:rev=2) SDK.
package osc7588

import (
	"bytes"
	"errors"
	"strconv"
	"strings"
)

const (
	ProbeSeq             = "\x1b]7588;?;v=0:rev=2\x1b\\\x1b[c"
	MaxBodyBytes         = 4096
	DefaultMaxFrameBytes = 4194304
)

var hdr = []byte("\x1b]7588;")

type Message struct {
	Cmd    string
	Params map[string]string
}

type Capabilities struct {
	Version       uint32
	Revision      uint32
	Token         string
	MaxFrameBytes uint32
	Features      []string
}

type Viewport struct {
	ID, Px, Theme string
	Cols, Rows    int
	Vis, Focus    bool
	Img           bool
}

type Frame struct {
	ID, Payload string
	Cols, Rows  int
}

func isKey(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func isCmd(s string) bool { return s == "?" || isKey(s) }

func isVal(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 0x21 && c <= 0x39) || (c >= 0x3c && c <= 0x7e)) {
			return false
		}
	}
	return true
}

func isAlphaNum(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func isVP(s string) bool {
	if len(s) < 6 || len(s) > 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !isAlphaNum(c) && c != '.' && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func isTok(s string) bool {
	if len(s) < 8 || len(s) > 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !isAlphaNum(c) && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func parseUint(s string, lo, hi uint64) (uint64, bool) {
	if len(s) == 0 || (len(s) > 1 && s[0] == '0') {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.ParseUint(s, 10, 64)
	return v, err == nil && v >= lo && v <= hi
}

func validParam(cmd, k, v string) bool {
	const u32Max = 1<<32 - 1
	const u64Max = ^uint64(0)
	switch k {
	case "v":
		if cmd == "?" {
			parts := strings.Split(v, ",")
			if len(parts) < 1 || len(parts) > 8 {
				return false
			}
			for _, p := range parts {
				if _, ok := parseUint(p, 0, u32Max); !ok {
					return false
				}
			}
			return true
		}
		_, ok := parseUint(v, 0, u32Max)
		return ok
	case "rev":
		_, ok := parseUint(v, 0, u32Max)
		return ok
	case "tok":
		return isTok(v)
	case "max_frame":
		_, ok := parseUint(v, 1, u32Max)
		return ok
	case "feat":
		for _, t := range strings.Split(v, ",") {
			if !isKey(t) {
				return false
			}
		}
		return true
	case "gen":
		_, ok := parseUint(v, 0, u64Max)
		return ok
	case "id":
		return ((cmd == "in" || cmd == "begin") && v == "0") || isVP(v)
	case "c", "r":
		_, ok := parseUint(v, 1, 4096)
		return ok
	case "px":
		w, h, ok := strings.Cut(v, "x")
		if !ok {
			return false
		}
		_, okW := parseUint(w, 1, u32Max)
		_, okH := parseUint(h, 1, u32Max)
		return okW && okH
	case "vis", "focus", "img", "redraw":
		return v == "0" || v == "1"
	case "theme":
		return v == "dark" || v == "light"
	default:
		return true
	}
}

func validCmdParams(cmd string, p map[string]string) bool {
	has := func(k string) bool { _, ok := p[k]; return ok }
	switch cmd {
	case "cap":
		return has("v") && has("tok") && (p["v"] != "0" || has("rev"))
	case "enter", "leave":
		return has("tok")
	case "vp", "begin":
		return has("id") && (has("c") == has("r"))
	case "in":
		return has("id")
	default:
		return true
	}
}

func Encode(cmd string, pairs ...string) (string, error) {
	if !isCmd(cmd) {
		return "", errors.New("osc7588: invalid command")
	}
	checked := make(map[string]string, len(pairs))
	var b strings.Builder
	b.WriteString(cmd)
	first := true
	for _, kv := range pairs {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			return "", errors.New("osc7588: parameter missing '='")
		}
		if v == "" {
			continue
		}
		if !isKey(k) || !isVal(v) || checked[k] != "" || !validParam(cmd, k, v) {
			return "", errors.New("osc7588: invalid parameter")
		}
		checked[k] = v
		if first {
			b.WriteByte(';')
			first = false
		} else {
			b.WriteByte(':')
		}
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(v)
	}
	if !validCmdParams(cmd, checked) {
		return "", errors.New("osc7588: invalid command parameters")
	}
	if b.Len() > MaxBodyBytes {
		return "", errors.New("osc7588: control body exceeds 4096 bytes")
	}
	return "\x1b]7588;" + b.String() + "\x1b\\", nil
}

func WrapFrame(id string, payload []byte, cols, rows int) ([]byte, error) {
	if !isVP(id) {
		return nil, errors.New("osc7588: invalid viewport id")
	}
	if (cols == 0) != (rows == 0) {
		return nil, errors.New("osc7588: cols and rows must be paired")
	}
	if bytes.Contains(payload, hdr) {
		return nil, errors.New("osc7588: frame payload contains OSC 7588 introducer")
	}
	pairs := []string{"id=" + id}
	if cols != 0 {
		pairs = append(pairs, "c="+strconv.Itoa(cols), "r="+strconv.Itoa(rows))
	}
	begin, err := Encode("begin", pairs...)
	if err != nil {
		return nil, err
	}
	end, _ := Encode("end")
	out := make([]byte, 0, len(begin)+len(payload)+len(end))
	out = append(out, begin...)
	out = append(out, payload...)
	out = append(out, end...)
	return out, nil
}

func ParseBody(raw []byte) *Message {
	if len(raw) == 0 || len(raw) > MaxBodyBytes {
		return nil
	}
	for _, c := range raw {
		if c < 0x21 || c > 0x7e {
			return nil
		}
	}
	s := string(raw)
	cmd, rest, hasSemi := strings.Cut(s, ";")
	if !isCmd(cmd) || (hasSemi && rest == "") {
		return nil
	}
	params := map[string]string{}
	if hasSemi {
		for _, item := range strings.Split(rest, ":") {
			k, v, ok := strings.Cut(item, "=")
			if !ok || !isKey(k) || !isVal(v) || params[k] != "" || !validParam(cmd, k, v) {
				return nil
			}
			params[k] = v
		}
	}
	if !validCmdParams(cmd, params) {
		return nil
	}
	return &Message{Cmd: cmd, Params: params}
}

const (
	vtGround = iota
	vtOtherOsc
	vtStString
)

type scanner struct {
	buf       []byte
	drop      bool
	vtState   int
	detectDa1 bool
	vtStrings bool
}

func (sc *scanner) scan(chunk []byte, onPt func([]byte), onMsg func(*Message), onDA1 func()) {
	sc.buf = append(sc.buf, chunk...)
	buf, n, pos := sc.buf, len(sc.buf), 0
	for pos < n {
		if sc.vtState != vtGround {
			i := pos
			for ; i < n; i++ {
				c := buf[i]
				if c == 0x18 || c == 0x1a || c == 0x1b || (sc.vtState == vtOtherOsc && c == 0x07) {
					break
				}
			}
			if i == n {
				onPt(buf[pos:n])
				pos = n
				break
			}
			if buf[i] == 0x1b {
				if i+1 == n {
					if i > pos {
						onPt(buf[pos:i])
					}
					pos = i
					break
				}
				if buf[i+1] == '\\' {
					onPt(buf[pos : i+2])
					pos = i + 2
					sc.vtState = vtGround
					continue
				}
				end := i + 2
				if buf[i+1] == 0x1b {
					end = i + 1
				}
				onPt(buf[pos:end])
				pos = end
				continue
			}
			onPt(buf[pos : i+1])
			pos = i + 1
			sc.vtState = vtGround
			continue
		}
		if sc.drop {
			i := pos
			for ; i < n; i++ {
				c := buf[i]
				if c == 0x07 || c == 0x18 || c == 0x1a || c == 0x1b {
					break
				}
			}
			if i == n {
				pos = n
				break
			}
			if buf[i] == 0x1b {
				if i+1 == n {
					pos = i
					break
				}
				if buf[i+1] == '\\' {
					pos = i + 2
				} else {
					pos = i
				}
				sc.drop = false
				continue
			}
			pos = i + 1
			sc.drop = false
			continue
		}
		if buf[pos] != 0x1b {
			rel := bytes.IndexByte(buf[pos:], 0x1b)
			end := n
			if rel >= 0 {
				end = pos + rel
			}
			onPt(buf[pos:end])
			pos = end
			continue
		}
		if n-pos < 2 {
			break
		}
		b1 := buf[pos+1]
		if b1 == ']' {
			avail := n - pos
			lim := avail
			if lim > len(hdr) {
				lim = len(hdr)
			}
			if !bytes.Equal(buf[pos:pos+lim], hdr[:lim]) {
				onPt(buf[pos : pos+2])
				pos += 2
				if sc.vtStrings {
					sc.vtState = vtOtherOsc
				}
				continue
			}
			if avail < len(hdr) {
				break
			}
			bodyStart := pos + len(hdr)
			i := bodyStart
			for ; i < n; i++ {
				c := buf[i]
				if c == 0x07 || c == 0x18 || c == 0x1a || c == 0x1b {
					break
				}
			}
			if i == n {
				if n-bodyStart > MaxBodyBytes {
					sc.drop = true
					pos = n
				}
				break
			}
			bodyLen := i - bodyStart
			if buf[i] == 0x1b && i+1 == n {
				if bodyLen > MaxBodyBytes {
					sc.drop = true
					pos = i
				}
				break
			}
			isBel := buf[i] == 0x07
			isSt := buf[i] == 0x1b && buf[i+1] == '\\'
			if (isBel || isSt) && bodyLen <= MaxBodyBytes {
				if m := ParseBody(buf[bodyStart:i]); m != nil {
					onMsg(m)
				}
			}
			if isSt {
				pos = i + 2
			} else if buf[i] == 0x1b {
				pos = i
			} else {
				pos = i + 1
			}
			continue
		}
		if sc.vtStrings && (b1 == 'P' || b1 == '_' || b1 == '^' || b1 == 'X') {
			onPt(buf[pos : pos+2])
			pos += 2
			sc.vtState = vtStString
			continue
		}
		if sc.detectDa1 && b1 == '[' {
			if n-pos < 3 {
				break
			}
			if buf[pos+2] == '?' {
				i := pos + 3
				for i < n && i-pos < 64 && ((buf[i] >= '0' && buf[i] <= '9') || buf[i] == ';') {
					i++
				}
				if i < n {
					if buf[i] == 'c' {
						sc.detectDa1 = false
						pos = i + 1
						onDA1()
						continue
					}
					end := i + 1
					if buf[i] == 0x1b {
						end = i
					}
					onPt(buf[pos:end])
					pos = end
					continue
				}
				if n-pos < 64 {
					break
				}
			}
			onPt(buf[pos : pos+2])
			pos += 2
			continue
		}
		end := pos + 2
		if b1 == 0x1b {
			end = pos + 1
		}
		onPt(buf[pos:end])
		pos = end
	}
	if pos >= n {
		sc.buf = nil
	} else if pos > 0 {
		rem := make([]byte, n-pos)
		copy(rem, buf[pos:n])
		sc.buf = rem
	}
}

func (sc *scanner) flush() []byte {
	if bytes.HasPrefix(sc.buf, hdr) || sc.drop {
		sc.buf, sc.drop, sc.vtState = nil, false, vtGround
		return nil
	}
	out := sc.buf
	sc.buf, sc.vtState = nil, vtGround
	return out
}

func UnwrapFrame(input []byte) *Frame {
	sc := scanner{detectDa1: false, vtStrings: true}
	var open *Frame
	var payload strings.Builder
	done, bad := false, false
	sc.scan(input, func(b []byte) {
		if bad {
			return
		}
		if open != nil && !done {
			payload.Write(b)
		} else {
			bad = true
		}
	}, func(m *Message) {
		if bad {
			return
		}
		switch {
		case m.Cmd == "begin" && open == nil && !done && m.Params["id"] != "0":
			c, _ := strconv.Atoi(m.Params["c"])
			r, _ := strconv.Atoi(m.Params["r"])
			open = &Frame{ID: m.Params["id"], Cols: c, Rows: r}
		case m.Cmd == "end" && open != nil && !done && (m.Params["id"] == "" || m.Params["id"] == open.ID):
			done = true
		default:
			bad = true
		}
	}, func() { bad = true })
	if bad || open == nil || !done || len(sc.flush()) > 0 {
		return nil
	}
	open.Payload = payload.String()
	return open
}

type Session struct {
	inited       bool
	sc           scanner
	touchSeq     map[string]uint64
	nextTouch    uint64
	reconciling  bool
	announced    map[string]bool
	Supported    *bool
	Capabilities *Capabilities
	Token        string
	Lease        string
	Synced       bool
	PendingGen   *uint64
	Viewports    map[string]*Viewport
	InputSource  string
}

func (s *Session) init() {
	if s.inited {
		return
	}
	s.inited = true
	s.sc.detectDa1 = true
	if s.Lease == "" {
		s.Lease = "legacy"
	}
	if s.InputSource == "" {
		s.InputSource = "0"
	}
	if s.Viewports == nil {
		s.Viewports = map[string]*Viewport{}
	}
	if s.touchSeq == nil {
		s.touchSeq = map[string]uint64{}
	}
}

func (s *Session) Ok() bool { return s.Supported != nil && *s.Supported }

func (s *Session) Probe() string {
	s.init()
	s.Supported, s.Capabilities, s.Token = nil, nil, ""
	s.Lease, s.Synced, s.PendingGen, s.reconciling, s.announced = "legacy", false, nil, false, nil
	s.InputSource = "0"
	s.sc.detectDa1 = true
	return ProbeSeq
}

func (s *Session) Enter(gen *uint64) string {
	s.init()
	if !s.Ok() || s.Token == "" || s.Capabilities == nil {
		return ""
	}
	s.Lease, s.InputSource, s.Synced = "active", "0", false
	s.reconciling, s.announced = true, map[string]bool{}
	s.sc.detectDa1 = false
	if gen != nil {
		g := *gen
		s.PendingGen = &g
	} else {
		s.PendingGen = nil
	}
	pairs := []string{"tok=" + s.Token, "v=" + strconv.FormatUint(uint64(s.Capabilities.Version), 10)}
	if s.Capabilities.Version == 0 {
		pairs = append(pairs, "rev="+strconv.FormatUint(uint64(s.Capabilities.Revision), 10))
	}
	if gen != nil {
		pairs = append(pairs, "gen="+strconv.FormatUint(*gen, 10))
	}
	out, _ := Encode("enter", pairs...)
	return out
}

func (s *Session) Leave() string {
	s.init()
	if !s.Ok() || s.Lease == "legacy" || s.Token == "" {
		return ""
	}
	tok := s.Token
	s.Lease, s.InputSource, s.Synced, s.PendingGen, s.reconciling, s.announced = "legacy", "0", false, nil, false, nil
	clear(s.Viewports)
	clear(s.touchSeq)
	out, _ := Encode("leave", "tok="+tok)
	return out
}

func (s *Session) Frame(id string, payload []byte, cols, rows int) ([]byte, error) {
	if !s.Ok() {
		return payload, nil
	}
	return WrapFrame(id, payload, cols, rows)
}

func (s *Session) CanonicalViewport() *Viewport {
	var bestVis *Viewport
	var bestSeq uint64
	for _, vp := range s.Viewports {
		if !vp.Vis {
			continue
		}
		if vp.Focus {
			return vp
		}
		seq := s.touchSeq[vp.ID]
		if bestVis == nil || seq > bestSeq {
			bestSeq, bestVis = seq, vp
		}
	}
	return bestVis
}

func (s *Session) Flush() []byte {
	s.init()
	return s.sc.flush()
}

func (s *Session) Feed(chunk []byte) (pt []byte, msgs []Message, da1 bool) {
	s.init()
	s.sc.scan(chunk, func(b []byte) { pt = append(pt, b...) }, func(m *Message) {
		msgs = append(msgs, *m)
		s.apply(m)
	}, func() {
		da1 = true
		if s.Supported == nil {
			f := false
			s.Supported = &f
		}
	})
	return
}

func (s *Session) apply(m *Message) {
	p := m.Params
	switch m.Cmd {
	case "cap":
		v, _ := strconv.ParseUint(p["v"], 10, 32)
		rev, _ := strconv.ParseUint(p["rev"], 10, 32)
		mf := uint64(DefaultMaxFrameBytes)
		if p["max_frame"] != "" {
			mf, _ = strconv.ParseUint(p["max_frame"], 10, 32)
		}
		var ft []string
		if p["feat"] != "" {
			ft = strings.Split(p["feat"], ",")
		}
		s.Capabilities = &Capabilities{
			Version: uint32(v), Revision: uint32(rev), Token: p["tok"],
			MaxFrameBytes: uint32(mf), Features: ft,
		}
		ok := v == 0 && rev == 2
		s.Supported = &ok
		if ok {
			s.Token = p["tok"]
		} else {
			s.Token = ""
		}
	case "vp":
		id := p["id"]
		vp, existed := s.Viewports[id]
		if !existed && (p["c"] == "" || p["r"] == "") {
			return
		}
		prevVis := true
		if existed {
			prevVis = vp.Vis
		} else {
			vp = &Viewport{ID: id, Vis: true}
			s.Viewports[id] = vp
		}
		if p["c"] != "" && p["r"] != "" {
			vp.Cols, _ = strconv.Atoi(p["c"])
			vp.Rows, _ = strconv.Atoi(p["r"])
		}
		if px, ok := p["px"]; ok {
			vp.Px = px
		}
		if vis, ok := p["vis"]; ok {
			vp.Vis = vis == "1"
		}
		if th, ok := p["theme"]; ok {
			vp.Theme = th
		}
		if img, ok := p["img"]; ok {
			vp.Img = img == "1"
		}
		if f, ok := p["focus"]; ok {
			if f == "1" {
				for _, o := range s.Viewports {
					o.Focus = false
				}
			}
			vp.Focus = f == "1"
		}
		s.nextTouch++
		s.touchSeq[id] = s.nextTouch
		if s.reconciling {
			s.announced[id] = true
		}
		if prevVis && !vp.Vis && s.InputSource == id {
			s.InputSource = "0"
		}
	case "rm":
		if id, ok := p["id"]; ok {
			delete(s.Viewports, id)
			delete(s.touchSeq, id)
			if s.InputSource == id {
				s.InputSource = "0"
			}
		} else {
			clear(s.Viewports)
			clear(s.touchSeq)
			s.InputSource = "0"
		}
	case "sync":
		if s.reconciling {
			var gen *uint64
			if gs, ok := p["gen"]; ok {
				g, _ := strconv.ParseUint(gs, 10, 64)
				gen = &g
			}
			if s.PendingGen != nil && (gen == nil || *gen != *s.PendingGen) {
				clear(s.announced)
				return
			}
			for id := range s.Viewports {
				if !s.announced[id] {
					delete(s.Viewports, id)
					delete(s.touchSeq, id)
					if s.InputSource == id {
						s.InputSource = "0"
					}
				}
			}
			s.reconciling, s.PendingGen, s.announced = false, nil, nil
		}
		s.Synced = true
	case "in":
		s.InputSource = p["id"]
	}
}
