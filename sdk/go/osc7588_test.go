package osc7588

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type vectors struct {
	ProbeSeq       string `json:"probeSeq"`
	ProbeSupported struct {
		Input                string       `json:"input"`
		ExpectedSupported    bool         `json:"expectedSupported"`
		ExpectedCapabilities Capabilities `json:"expectedCapabilities"`
		ExpectedEnterSeq     string       `json:"expectedEnterSeq"`
	} `json:"probeSupported"`
	ProbeUnsupportedLegacy struct {
		Input               string `json:"input"`
		ExpectedSupported   bool   `json:"expectedSupported"`
		FramePayload        string `json:"framePayload"`
		ExpectedFrameOutput string `json:"expectedFrameOutput"`
	} `json:"probeUnsupportedLegacy"`
	ProbeUnsupportedVersion struct {
		Input             string `json:"input"`
		ExpectedSupported bool   `json:"expectedSupported"`
	} `json:"probeUnsupportedVersion"`
	ProbeUnknownParamsAndFeatures struct {
		Input                string       `json:"input"`
		ExpectedSupported    bool         `json:"expectedSupported"`
		ExpectedCapabilities Capabilities `json:"expectedCapabilities"`
	} `json:"probeUnknownParamsAndFeatures"`
	ViewportLifecycle struct {
		ProbeInput                  string   `json:"probeInput"`
		Events                      []string `json:"events"`
		ExpectedViewportCount       int      `json:"expectedViewportCount"`
		ExpectedActiveID            string   `json:"expectedActiveId"`
		ExpectedMobile              Viewport `json:"expectedMobile"`
		AfterRemoveEvents           []string `json:"afterRemoveEvents"`
		ExpectedAfterRemoveCount    int      `json:"expectedAfterRemoveCount"`
		ExpectedAfterRemoveActiveID string   `json:"expectedAfterRemoveActiveId"`
	} `json:"viewportLifecycle"`
	FrameWrapping struct {
		ID            string   `json:"id"`
		Seq           uint64   `json:"seq"`
		Full          bool     `json:"full"`
		Payload       string   `json:"payload"`
		ExpectedWire  string   `json:"expectedWire"`
		InvalidFrames []string `json:"invalidFrames"`
	} `json:"frameWrapping"`
	ChunkedStream struct {
		Stream              string `json:"stream"`
		ExpectedPassthrough string `json:"expectedPassthrough"`
		ExpectedMessages    []struct {
			Group string `json:"group"`
			Verb  string `json:"verb"`
			ID    string `json:"id"`
		} `json:"expectedMessages"`
	} `json:"chunkedStream"`
	MalformedIgnored []struct {
		Name                string `json:"name"`
		Input               string `json:"input"`
		ExpectedPassthrough string `json:"expectedPassthrough"`
		ExpectedMessageCount int   `json:"expectedMessageCount"`
		ExpectedDa1         *bool  `json:"expectedDa1"`
	} `json:"malformedIgnored"`
}

func loadVectors(t *testing.T) vectors {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "conformance", "vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v vectors
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestConformance(t *testing.T) {
	v := loadVectors(t)

	t.Run("probe supported", func(t *testing.T) {
		var s Session
		if got := s.Probe(); got != v.ProbeSeq {
			t.Fatalf("probe=%q want %q", got, v.ProbeSeq)
		}
		_, _, da1 := s.Feed([]byte(v.ProbeSupported.Input))
		if !da1 || s.Ok() != v.ProbeSupported.ExpectedSupported {
			t.Fatalf("da1=%v ok=%v", da1, s.Ok())
		}
		if !reflect.DeepEqual(*s.Capabilities, v.ProbeSupported.ExpectedCapabilities) {
			t.Fatalf("caps=%+v want %+v", *s.Capabilities, v.ProbeSupported.ExpectedCapabilities)
		}
		if got := s.Mode("enter", "alt=1", "gen=1"); got != v.ProbeSupported.ExpectedEnterSeq {
			t.Fatalf("enter=%q want %q", got, v.ProbeSupported.ExpectedEnterSeq)
		}
		if s.Lease != "active" {
			t.Fatalf("lease=%q", s.Lease)
		}
	})

	t.Run("legacy unsupported fallback", func(t *testing.T) {
		var s Session
		s.Probe()
		_, _, da1 := s.Feed([]byte(v.ProbeUnsupportedLegacy.Input))
		if !da1 || s.Ok() || s.Supported == nil || *s.Supported != v.ProbeUnsupportedLegacy.ExpectedSupported {
			t.Fatalf("unexpected probe state: da1=%v supported=%v", da1, s.Supported)
		}
		if s.Mode("enter", "alt=1", "gen=1") != "" || s.Mode("suspend") != "" || s.Mode("leave") != "" {
			t.Fatal("expected zero bytes emitted on unsupported terminal")
		}
		got := string(s.Frame("k7m2x9", []byte(v.ProbeUnsupportedLegacy.FramePayload), nil, false))
		if got != v.ProbeUnsupportedLegacy.ExpectedFrameOutput {
			t.Fatalf("frame=%q want %q", got, v.ProbeUnsupportedLegacy.ExpectedFrameOutput)
		}
	})

	t.Run("unsupported version and unknown future params", func(t *testing.T) {
		var s1 Session
		s1.Probe()
		s1.Feed([]byte(v.ProbeUnsupportedVersion.Input))
		if s1.Ok() || s1.Mode("enter") != "" {
			t.Fatal("expected unsupported version to disable MVS")
		}
		var s2 Session
		s2.Probe()
		s2.Feed([]byte(v.ProbeUnknownParamsAndFeatures.Input))
		if !s2.Ok() || !reflect.DeepEqual(*s2.Capabilities, v.ProbeUnknownParamsAndFeatures.ExpectedCapabilities) {
			t.Fatalf("caps=%+v", s2.Capabilities)
		}
	})

	t.Run("viewport lifecycle", func(t *testing.T) {
		var s Session
		s.Probe()
		s.Feed([]byte(v.ViewportLifecycle.ProbeInput))
		s.Mode("enter", "alt=1", "gen=1")
		for _, ev := range v.ViewportLifecycle.Events {
			s.Feed([]byte(ev))
		}
		if len(s.Viewports) != v.ViewportLifecycle.ExpectedViewportCount {
			t.Fatalf("vp count=%d", len(s.Viewports))
		}
		if act := s.ActiveViewport(); act == nil || act.ID != v.ViewportLifecycle.ExpectedActiveID {
			t.Fatalf("active=%+v", act)
		}
		if !reflect.DeepEqual(*s.Viewports["p4q8n1"], v.ViewportLifecycle.ExpectedMobile) {
			t.Fatalf("mobile=%+v want %+v", *s.Viewports["p4q8n1"], v.ViewportLifecycle.ExpectedMobile)
		}
		for _, ev := range v.ViewportLifecycle.AfterRemoveEvents {
			s.Feed([]byte(ev))
		}
		if len(s.Viewports) != v.ViewportLifecycle.ExpectedAfterRemoveCount || s.ActiveViewport().ID != v.ViewportLifecycle.ExpectedAfterRemoveActiveID {
			t.Fatalf("after remove: count=%d active=%+v", len(s.Viewports), s.ActiveViewport())
		}
		if s.Mode("suspend") != Encode("mode", "suspend") || s.Lease != "suspended" {
			t.Fatal("suspend failed")
		}
		if s.Mode("resume", "alt=1", "gen=2") != Encode("mode", "resume", "alt=1", "gen=2") || s.Lease != "active" {
			t.Fatal("resume failed")
		}
		if s.Mode("leave") != Encode("mode", "leave") || s.Lease != "legacy" {
			t.Fatal("leave failed")
		}
	})

	t.Run("frame wrapping and unwrapping", func(t *testing.T) {
		fw := v.FrameWrapping
		wire := WrapFrame(fw.ID, []byte(fw.Payload), &fw.Seq, fw.Full)
		if string(wire) != fw.ExpectedWire {
			t.Fatalf("wire=%q want %q", wire, fw.ExpectedWire)
		}
		f := UnwrapFrame(wire)
		if f == nil || f.ID != fw.ID || f.Seq == nil || *f.Seq != fw.Seq || f.Full != fw.Full || f.Payload != fw.Payload {
			t.Fatalf("unwrap=%+v", f)
		}
		for _, bad := range fw.InvalidFrames {
			if UnwrapFrame([]byte(bad)) != nil {
				t.Fatalf("expected nil for invalid frame %q", bad)
			}
		}
	})

	t.Run("chunked byte-by-byte stream", func(t *testing.T) {
		var s Session
		var pt []byte
		var got []struct{ Group, Verb, ID string }
		for _, b := range []byte(v.ChunkedStream.Stream) {
			p, msgs, _ := s.Feed([]byte{b})
			pt = append(pt, p...)
			for _, m := range msgs {
				got = append(got, struct{ Group, Verb, ID string }{m.Group, m.Verb, m.Params["id"]})
			}
		}
		pt = append(pt, s.Flush()...)
		if string(pt) != v.ChunkedStream.ExpectedPassthrough {
			t.Fatalf("pt=%q want %q", pt, v.ChunkedStream.ExpectedPassthrough)
		}
		if len(got) != len(v.ChunkedStream.ExpectedMessages) {
			t.Fatalf("msgs=%+v", got)
		}
		for i, want := range v.ChunkedStream.ExpectedMessages {
			if got[i].Group != want.Group || got[i].Verb != want.Verb || got[i].ID != want.ID {
				t.Fatalf("msg[%d]=%+v want %+v", i, got[i], want)
			}
		}
	})

	t.Run("malformed and oversized", func(t *testing.T) {
		for _, c := range v.MalformedIgnored {
			var s Session
			pt, msgs, da1 := s.Feed([]byte(c.Input))
			if string(pt) != c.ExpectedPassthrough || len(msgs) != c.ExpectedMessageCount {
				t.Fatalf("%s: pt=%q msgs=%d", c.Name, pt, len(msgs))
			}
			if c.ExpectedDa1 != nil && da1 != *c.ExpectedDa1 {
				t.Fatalf("%s: da1=%v want %v", c.Name, da1, *c.ExpectedDa1)
			}
		}
		var s Session
		huge := "\x1b]7588;vp;add;id=k7m2x9;c=80;r=24;x=" + strings.Repeat("a", 4200)
		pt, msgs, _ := s.Feed([]byte(huge + "\x1b\\clean"))
		if len(msgs) != 0 || string(pt) != "clean" {
			t.Fatalf("huge: msgs=%d pt=%q", len(msgs), pt)
		}
	})
}
