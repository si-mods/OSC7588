// Package osc7588 implements a zero-dependency OSC 7588 (MVS Draft 0.2, v=0:rev=2) SDK.
package osc7588

import (
	"bytes"
	"errors"
	"regexp"
	"strconv"
	"strings"
)

const (
	ProbeSeq                                = "\x1b]7588;?;v=0:rev=2\x1b\\\x1b[c"
	MaxBodyBytes                            = 4096
	DefaultMaxFrameBytes                    = 4194304
	vtGround, vtOtherOsc, vtStString, vtSos = 0, 1, 2, 3
)

var (
	hdr       = []byte("\x1b]7588;")
	vtTerms   = [4]string{"", "\x07\x18\x1a\x1b", "\x18\x1a\x1b", "\x1b"}
	reCmd     = regexp.MustCompile(`^(\?|[a-z0-9_-]+)$`)
	reKey     = regexp.MustCompile(`^[a-z0-9_-]+$`)
	reVal     = regexp.MustCompile(`^[\x21-\x39\x3c-\x7e]+$`)
	reVP      = regexp.MustCompile(`^[A-Za-z0-9._-]{6,32}$`)
	reUint    = regexp.MustCompile(`^(0|[1-9][0-9]*)$`)
	reBit     = regexp.MustCompile(`^[01]$`)
	reDA1     = regexp.MustCompile(`^\x1b\[\?[0-9;]{0,60}c`)
	reDA1Part = regexp.MustCompile(`^\x1b\[(\?[0-9;]{0,60})?$`)
	paramRe   = map[string]*regexp.Regexp{
		"tok": regexp.MustCompile(`^[A-Za-z0-9_-]{8,32}$`), "feat": regexp.MustCompile(`^[a-z0-9_-]+(,[a-z0-9_-]+)*$`),
		"vis": reBit, "focus": reBit, "img": reBit, "redraw": reBit, "theme": regexp.MustCompile(`^(dark|light)$`),
	}
	reqKeys = map[string]string{"cap": "v,tok", "enter": "tok", "leave": "tok", "vp": "id", "begin": "id", "in": "id"}
)

type Message struct {
	Cmd    string
	Params map[string]string
}
type Capabilities struct {
	Version, Revision uint32
	Token             string
	MaxFrameBytes     uint32
	Features          []string
}
type Viewport struct {
	ID, Px, Theme   string
	Cols, Rows      int
	Vis, Focus, Img bool
}
type Frame struct {
	ID, Payload string
	Cols, Rows  int
}

func uintIn(s string, lo, hi uint64) bool {
	v, err := strconv.ParseUint(s, 10, 64)
	return err == nil && reUint.MatchString(s) && v >= lo && v <= hi
}

func splitUints(s, sep string, minN, maxN int, lo, hi uint64) bool {
	parts := strings.Split(s, sep)
	for _, p := range parts {
		if !uintIn(p, lo, hi) {
			return false
		}
	}
	return len(parts) >= minN && len(parts) <= maxN
}

func validParam(cmd, k, v string) bool {
	const u32Max, u64Max = uint64(1<<32 - 1), ^uint64(0)
	if re := paramRe[k]; re != nil {
		return re.MatchString(v)
	}
	switch k {
	case "v":
		return (cmd == "?" && splitUints(v, ",", 1, 8, 0, u32Max)) || (cmd != "?" && uintIn(v, 0, u32Max))
	case "rev":
		return uintIn(v, 0, u32Max)
	case "max_frame":
		return uintIn(v, 1, u32Max)
	case "gen":
		return uintIn(v, 0, u64Max)
	case "id":
		return ((cmd == "in" || cmd == "begin") && v == "0") || reVP.MatchString(v)
	case "c", "r":
		return uintIn(v, 1, 4096)
	case "px":
		return splitUints(v, "x", 2, 2, 1, u32Max)
	}
	return true
}

func ParseBody(raw []byte) *Message {
	if len(raw) == 0 || len(raw) > MaxBodyBytes {
		return nil
	}
	cmd, rest, hasSemi := strings.Cut(string(raw), ";")
	if !reCmd.MatchString(cmd) || (hasSemi && rest == "") {
		return nil
	}
	p := map[string]string{}
	if hasSemi {
		for _, item := range strings.Split(rest, ":") {
			k, v, ok := strings.Cut(item, "=")
			if !ok || !reKey.MatchString(k) || !reVal.MatchString(v) || p[k] != "" || !validParam(cmd, k, v) {
				return nil
			}
			p[k] = v
		}
	}
	for _, k := range strings.Split(reqKeys[cmd], ",") {
		if k != "" && p[k] == "" {
			return nil
		}
	}
	if (cmd == "cap" && p["v"] == "0" && p["rev"] == "") || ((cmd == "vp" || cmd == "begin") && (p["c"] != "") != (p["r"] != "")) {
		return nil
	}
	return &Message{Cmd: cmd, Params: p}
}

func Encode(cmd string, pairs ...string) (string, error) {
	var b strings.Builder
	b.WriteString(cmd)
	sep := byte(';')
	for _, kv := range pairs {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || (v != "" && (!reKey.MatchString(k) || !reVal.MatchString(v))) {
			return "", errors.New("osc7588: invalid parameter")
		}
		if v != "" {
			b.WriteByte(sep)
			sep = ':'
			b.WriteString(k + "=" + v)
		}
	}
	if ParseBody([]byte(b.String())) == nil {
		return "", errors.New("osc7588: invalid message")
	}
	return "\x1b]7588;" + b.String() + "\x1b\\", nil
}

func WrapFrame(id string, payload []byte, cols, rows int) ([]byte, error) {
	if !reVP.MatchString(id) || (cols == 0) != (rows == 0) || bytes.Contains(payload, hdr) {
		return nil, errors.New("osc7588: invalid frame parameters or payload")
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
	return append(append(append(make([]byte, 0, len(begin)+len(payload)+len(end)), begin...), payload...), end...), nil
}

type scanner struct {
	buf                        []byte
	vtState                    int
	drop, detectDa1, vtStrings bool
}

func (sc *scanner) scanOsc(buf []byte, pos int, onMsg func(*Message)) (int, bool) {
	start := pos
	if !sc.drop {
		start += len(hdr)
	}
	rel := bytes.IndexAny(buf[start:], "\x07\x18\x1a\x1b")
	if rel < 0 {
		if sc.drop || len(buf)-start > MaxBodyBytes {
			sc.drop = true
			return len(buf), false
		}
		return pos, false
	}
	i := start + rel
	if buf[i] == 0x1b && i+1 == len(buf) {
		if sc.drop || rel > MaxBodyBytes {
			sc.drop = true
			return i, false
		}
		return pos, false
	}
	isSt := buf[i] == 0x1b && buf[i+1] == '\\'
	if !sc.drop && (buf[i] == 0x07 || isSt) && rel <= MaxBodyBytes {
		if m := ParseBody(buf[start:i]); m != nil {
			onMsg(m)
		}
	}
	sc.drop = false
	switch {
	case isSt:
		return i + 2, true
	case buf[i] == 0x1b:
		return i, true
	default:
		return i + 1, true
	}
}

func (sc *scanner) scan(chunk []byte, onPt func([]byte), onMsg func(*Message), onDA1 func()) {
	sc.buf = append(sc.buf, chunk...)
	buf, n, pos := sc.buf, len(sc.buf), 0
	emit := func(end int) {
		if end > pos {
			onPt(buf[pos:end])
		}
		pos = end
	}
	for pos < n {
		switch {
		case sc.vtState != vtGround:
			if rel := bytes.IndexAny(buf[pos:], vtTerms[sc.vtState]); rel < 0 {
				emit(n)
				goto done
			} else if i := pos + rel; buf[i] == 0x1b && i+1 == n {
				emit(i)
				goto done
			} else if buf[i] == 0x1b && buf[i+1] != '\\' {
				if sc.vtState == vtSos {
					if buf[i+1] == 0x1b {
						emit(i + 1)
					} else {
						emit(i + 2)
					}
				} else {
					emit(i)
					sc.vtState = vtGround
				}
			} else if buf[i] == 0x1b {
				emit(i + 2)
				sc.vtState = vtGround
			} else {
				emit(i + 1)
				sc.vtState = vtGround
			}
		case sc.drop:
			if next, cont := sc.scanOsc(buf, pos, onMsg); !cont {
				pos = next
				goto done
			} else {
				pos = next
			}
		case buf[pos] != 0x1b:
			if rel := bytes.IndexByte(buf[pos:], 0x1b); rel >= 0 {
				emit(pos + rel)
			} else {
				emit(n)
			}
		case n-pos < 2:
			goto done
		case buf[pos+1] == ']':
			if lim := min(n-pos, len(hdr)); !bytes.Equal(buf[pos:pos+lim], hdr[:lim]) {
				emit(pos + 2)
				if sc.vtStrings {
					sc.vtState = vtOtherOsc
				}
			} else if n-pos < len(hdr) {
				goto done
			} else if next, cont := sc.scanOsc(buf, pos, onMsg); !cont {
				pos = next
				goto done
			} else {
				pos = next
			}
		case sc.vtStrings && bytes.IndexByte([]byte("P_^X"), buf[pos+1]) >= 0:
			if buf[pos+1] == 'X' {
				sc.vtState = vtSos
			} else {
				sc.vtState = vtStString
			}
			emit(pos + 2)
		case sc.detectDa1 && buf[pos+1] == '[':
			if m := reDA1.FindIndex(buf[pos:]); m != nil {
				sc.detectDa1, pos = false, pos+m[1]
				onDA1()
			} else if n-pos < 64 && reDA1Part.Match(buf[pos:]) {
				goto done
			} else {
				emit(pos + 2)
			}
		case buf[pos+1] == 0x1b:
			emit(pos + 1)
		default:
			emit(pos + 2)
		}
	}
done:
	if pos >= n {
		sc.buf = nil
	} else if pos > 0 {
		sc.buf = append([]byte(nil), buf[pos:n]...)
	}
}

func (sc *scanner) flush() []byte {
	out := sc.buf
	if bytes.HasPrefix(sc.buf, hdr) || sc.drop {
		out = nil
	}
	sc.buf, sc.drop, sc.vtState = nil, false, vtGround
	return out
}

func UnwrapFrame(input []byte) *Frame {
	sc := scanner{vtStrings: true}
	var open *Frame
	var payload strings.Builder
	done, bad := false, false
	sc.scan(input, func(b []byte) {
		if !bad && open != nil && !done {
			payload.Write(b)
		} else {
			bad = true
		}
	}, func(m *Message) {
		switch {
		case !bad && m.Cmd == "begin" && open == nil && !done && m.Params["id"] != "0":
			c, _ := strconv.Atoi(m.Params["c"])
			r, _ := strconv.Atoi(m.Params["r"])
			open = &Frame{ID: m.Params["id"], Cols: c, Rows: r}
		case !bad && m.Cmd == "end" && open != nil && !done && (m.Params["id"] == "" || m.Params["id"] == open.ID):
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
	sc                        scanner
	touchSeq                  map[string]uint64
	nextTouch                 uint64
	announced                 map[string]bool
	inited, reconciling       bool
	Supported                 *bool
	Capabilities              *Capabilities
	Token, Lease, InputSource string
	Synced                    bool
	PendingGen                *uint64
	Viewports                 map[string]*Viewport
}

func (s *Session) init() {
	if !s.inited {
		s.inited, s.sc.detectDa1, s.Lease, s.InputSource = true, true, "legacy", "0"
		s.Viewports, s.touchSeq = map[string]*Viewport{}, map[string]uint64{}
	}
}
func (s *Session) delVP(id string) {
	delete(s.Viewports, id)
	delete(s.touchSeq, id)
	if s.InputSource == id {
		s.InputSource = "0"
	}
}
func (s *Session) clearVPs()     { clear(s.Viewports); clear(s.touchSeq); s.InputSource = "0" }
func (s *Session) Ok() bool      { return s.Supported != nil && *s.Supported }
func (s *Session) Flush() []byte { s.init(); return s.sc.flush() }

func (s *Session) resetSync(lease string, reconciling bool) {
	s.Lease, s.Synced, s.PendingGen, s.reconciling, s.announced = lease, false, nil, reconciling, nil
	if reconciling {
		s.announced = map[string]bool{}
	}
}

func (s *Session) Probe() string {
	s.init()
	s.Supported, s.Capabilities, s.Token, s.InputSource, s.sc.detectDa1 = nil, nil, "", "0", true
	s.resetSync("legacy", false)
	return ProbeSeq
}

func (s *Session) Enter(gen *uint64) string {
	s.init()
	if !s.Ok() || s.Token == "" || s.Capabilities == nil {
		return ""
	}
	s.resetSync("active", true)
	s.InputSource, s.sc.detectDa1 = "0", false
	pairs := []string{"tok=" + s.Token, "v=" + strconv.FormatUint(uint64(s.Capabilities.Version), 10)}
	if s.Capabilities.Version == 0 {
		pairs = append(pairs, "rev="+strconv.FormatUint(uint64(s.Capabilities.Revision), 10))
	}
	if gen != nil {
		g := *gen
		s.PendingGen = &g
		pairs = append(pairs, "gen="+strconv.FormatUint(g, 10))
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
	s.Token = ""
	s.resetSync("legacy", false)
	s.clearVPs()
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
	var best *Viewport
	var bestSeq uint64
	for _, vp := range s.Viewports {
		if vp.Vis && vp.Focus {
			return vp
		}
		if seq := s.touchSeq[vp.ID]; vp.Vis && (best == nil || seq > bestSeq) {
			bestSeq, best = seq, vp
		}
	}
	return best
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
		if s.Supported != nil || s.Lease != "legacy" {
			return
		}
		v, _ := strconv.ParseUint(p["v"], 10, 32)
		rev, _ := strconv.ParseUint(p["rev"], 10, 32)
		mf, err := strconv.ParseUint(p["max_frame"], 10, 32)
		if err != nil {
			mf = DefaultMaxFrameBytes
		}
		var ft []string
		if p["feat"] != "" {
			ft = strings.Split(p["feat"], ",")
		}
		s.Capabilities = &Capabilities{uint32(v), uint32(rev), p["tok"], uint32(mf), ft}
		ok := v == 0 && rev == 2
		s.Supported, s.Token = &ok, ""
		if ok {
			s.Token = p["tok"]
		}
	case "vp":
		id := p["id"]
		vp, existed := s.Viewports[id]
		if !existed && (p["c"] == "" || p["r"] == "") {
			return
		}
		prevVis := !existed || vp.Vis
		if !existed {
			vp = &Viewport{ID: id, Vis: true}
			s.Viewports[id] = vp
		}
		if p["c"] != "" && p["r"] != "" {
			vp.Cols, _ = strconv.Atoi(p["c"])
			vp.Rows, _ = strconv.Atoi(p["r"])
		}
		if v, ok := p["px"]; ok {
			vp.Px = v
		}
		if v, ok := p["theme"]; ok {
			vp.Theme = v
		}
		if v, ok := p["vis"]; ok {
			vp.Vis = v == "1"
		}
		if v, ok := p["img"]; ok {
			vp.Img = v == "1"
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
			s.delVP(id)
		} else {
			s.clearVPs()
		}
	case "sync":
		if s.reconciling {
			g, err := strconv.ParseUint(p["gen"], 10, 64)
			if s.PendingGen != nil && (err != nil || g != *s.PendingGen) {
				clear(s.announced)
				return
			}
			for id := range s.Viewports {
				if !s.announced[id] {
					s.delVP(id)
				}
			}
			s.resetSync(s.Lease, false)
		}
		s.Synced = true
	case "in":
		s.InputSource = p["id"]
	}
}
