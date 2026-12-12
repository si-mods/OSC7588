package osc7588

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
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
		ExpectedLeaveSeq     string       `json:"expectedLeaveSeq"`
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
	ProbeWrongDraftRev struct {
		Input             string `json:"input"`
		ExpectedSupported bool   `json:"expectedSupported"`
	} `json:"probeWrongDraftRev"`
	ProbeUnknownParamsAndFeatures struct {
		Input                string       `json:"input"`
		ExpectedSupported    bool         `json:"expectedSupported"`
		ExpectedCapabilities Capabilities `json:"expectedCapabilities"`
	} `json:"probeUnknownParamsAndFeatures"`
	ViewportLifecycle struct {
		ProbeInput                     string   `json:"probeInput"`
		Events                         []string `json:"events"`
		ExpectedViewportCount          int      `json:"expectedViewportCount"`
		ExpectedInputSource            string   `json:"expectedInputSource"`
		ExpectedCanonicalID            string   `json:"expectedCanonicalId"`
		ExpectedMobile                 Viewport `json:"expectedMobile"`
		OrderingEvents                 []string `json:"orderingEvents"`
		ExpectedAfterAddOrderCanonical string   `json:"expectedAfterAddOrderCanonicalId"`
		TouchUpdateEvent               string   `json:"touchUpdateEvent"`
		ExpectedAfterTouchCanonical    string   `json:"expectedAfterTouchCanonicalId"`
		FocusTransferEvent             string   `json:"focusTransferEvent"`
		ExpectedAfterFocusCanonical    string   `json:"expectedAfterFocusCanonicalId"`
		RemoveEvents                   []string `json:"removeEvents"`
		ExpectedAfterRemoveCount       int      `json:"expectedAfterRemoveCount"`
		ExpectedAfterRemoveCanonicalID string   `json:"expectedAfterRemoveCanonicalId"`
		ClearAllEvent                  string   `json:"clearAllEvent"`
	} `json:"viewportLifecycle"`
	PipelinedEnterSync struct {
		ProbeInput           string   `json:"probeInput"`
		InitialEvents        []string `json:"initialEvents"`
		ReenterGen           string   `json:"reenterGen"`
		StaleEvents          []string `json:"staleEvents"`
		FreshEvents          []string `json:"freshEvents"`
		ExpectedSurvivingIDs []string `json:"expectedSurvivingIds"`
	} `json:"pipelinedEnterSync"`
	FrameWrapping struct {
		ID           string `json:"id"`
		Cols         int    `json:"cols"`
		Rows         int    `json:"rows"`
		Payload      string `json:"payload"`
		ExpectedWire string `json:"expectedWire"`
		ValidFrames  []struct {
			Name            string `json:"name"`
			Wire            string `json:"wire"`
			ExpectedID      string `json:"expectedId"`
			ExpectedCols    int    `json:"expectedCols"`
			ExpectedRows    int    `json:"expectedRows"`
			ExpectedPayload string `json:"expectedPayload"`
		} `json:"validFrames"`
		InvalidFrames []string `json:"invalidFrames"`
	} `json:"frameWrapping"`
	CapSecurity struct {
		CapAfterDa1SameChunk      string `json:"capAfterDa1SameChunk"`
		UnsolicitedCapWhileActive string `json:"unsolicitedCapWhileActive"`
	} `json:"capSecurity"`
	ProbeInterleavedSplit struct {
		Input               string `json:"input"`
		ExpectedSupported   bool   `json:"expectedSupported"`
		ExpectedToken       string `json:"expectedToken"`
		ExpectedPassthrough string `json:"expectedPassthrough"`
	} `json:"probeInterleavedSplit"`
	ChunkedStream struct {
		Stream              string `json:"stream"`
		ExpectedPassthrough string `json:"expectedPassthrough"`
		ExpectedMessages    []struct {
			Cmd string `json:"cmd"`
			ID  string `json:"id"`
		} `json:"expectedMessages"`
	} `json:"chunkedStream"`
	ValidMessages []struct {
		Name        string `json:"name"`
		Input       string `json:"input"`
		ExpectedCmd string `json:"expectedCmd"`
		ExpectedID  string `json:"expectedId"`
	} `json:"validMessages"`
	MalformedIgnored []struct {
		Name                 string `json:"name"`
		Input                string `json:"input"`
		ExpectedPassthrough  string `json:"expectedPassthrough"`
		ExpectedMessageCount int    `json:"expectedMessageCount"`
		ExpectedDa1          *bool  `json:"expectedDa1"`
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

func u64ptr(n uint64) *uint64 { return &n }

func TestConformance(t *testing.T) {
	v := loadVectors(t)

	t.Run("probe supported and post-probe DA1 passthrough", func(t *testing.T) {
		var s Session
		if got := s.Probe(); got != v.ProbeSeq {
			t.Fatalf("probe=%q want %q", got, v.ProbeSeq)
		}
		_, _, da1 := s.Feed([]byte(v.ProbeSupported.Input))
		if !da1 || s.Ok() != v.ProbeSupported.ExpectedSupported {
			t.Fatalf("da1=%v ok=%v", da1, s.Ok())
		}
		// Interleaved user input between cap and DA1 across every split boundary + 1-byte streaming
		iv := v.ProbeInterleavedSplit
		raw := []byte(iv.Input)
		for cut := 1; cut < len(raw); cut++ {
			var sc Session
			sc.Probe()
			p1, _, d1 := sc.Feed(raw[:cut])
			p2, _, d2 := sc.Feed(raw[cut:])
			gotPT := string(append(p1, p2...))
			if !(d1 || d2) || sc.Ok() != iv.ExpectedSupported || sc.Token != iv.ExpectedToken || gotPT != iv.ExpectedPassthrough {
				t.Fatalf("cut=%d: da1=%v ok=%v tok=%q pt=%q want %q", cut, d1 || d2, sc.Ok(), sc.Token, gotPT, iv.ExpectedPassthrough)
			}
		}
		var s1 Session
		s1.Probe()
		var pt1 []byte
		da1Seen := false
		for i := range raw {
			p, _, d := s1.Feed(raw[i : i+1])
			if d {
				da1Seen = true
			}
			pt1 = append(pt1, p...)
		}
		if !da1Seen || s1.Ok() != iv.ExpectedSupported || s1.Token != iv.ExpectedToken || string(pt1) != iv.ExpectedPassthrough {
			t.Fatalf("1-byte: da1=%v ok=%v tok=%q pt=%q want %q", da1Seen, s1.Ok(), s1.Token, string(pt1), iv.ExpectedPassthrough)
		}
		want := v.ProbeSupported.ExpectedCapabilities
		if len(want.Features) == 0 {
			want.Features = nil
		}
		if !reflect.DeepEqual(*s.Capabilities, want) {
			t.Fatalf("caps=%+v want %+v", *s.Capabilities, want)
		}
		if got := s.Enter(u64ptr(1)); got != v.ProbeSupported.ExpectedEnterSeq {
			t.Fatalf("enter=%q want %q", got, v.ProbeSupported.ExpectedEnterSeq)
		}
		if s.Lease != "active" {
			t.Fatalf("lease=%q", s.Lease)
		}
		pt, _, da1After := s.Feed([]byte("\x1b[?62;22c"))
		if da1After || string(pt) != "\x1b[?62;22c" {
			t.Fatalf("post-probe DA1: da1=%v pt=%q", da1After, pt)
		}
		s.Feed([]byte(v.CapSecurity.UnsolicitedCapWhileActive))
		if s.Token != want.Token || !reflect.DeepEqual(*s.Capabilities, want) {
			t.Fatalf("unsolicited cap overwrote state: tok=%q caps=%+v", s.Token, s.Capabilities)
		}
		if got := s.Leave(); got != v.ProbeSupported.ExpectedLeaveSeq {
			t.Fatalf("leave=%q want %q", got, v.ProbeSupported.ExpectedLeaveSeq)
		}
		if s.Lease != "legacy" || s.Token != "" || s.Enter(u64ptr(2)) != "" || s.Leave() != "" {
			t.Fatalf("unexpected leave state: lease=%q tok=%q", s.Lease, s.Token)
		}
		var sLate Session
		sLate.Probe()
		_, _, lateDa1 := sLate.Feed([]byte(v.CapSecurity.CapAfterDa1SameChunk))
		if !lateDa1 || sLate.Ok() || sLate.Token != "" || sLate.Capabilities != nil {
			t.Fatalf("late cap after DA1 was not ignored: ok=%v tok=%q caps=%+v", sLate.Ok(), sLate.Token, sLate.Capabilities)
		}
	})

	t.Run("legacy unsupported fallback", func(t *testing.T) {
		var s Session
		s.Probe()
		_, _, da1 := s.Feed([]byte(v.ProbeUnsupportedLegacy.Input))
		if !da1 || s.Ok() || s.Supported == nil || *s.Supported != v.ProbeUnsupportedLegacy.ExpectedSupported {
			t.Fatalf("unexpected probe state: da1=%v supported=%v", da1, s.Supported)
		}
		if s.Enter(u64ptr(1)) != "" || s.Leave() != "" {
			t.Fatal("expected zero bytes emitted on unsupported terminal")
		}
		got, err := s.Frame("k7m2x9", []byte(v.ProbeUnsupportedLegacy.FramePayload), 0, 0)
		if err != nil || string(got) != v.ProbeUnsupportedLegacy.ExpectedFrameOutput {
			t.Fatalf("frame=%q err=%v want %q", got, err, v.ProbeUnsupportedLegacy.ExpectedFrameOutput)
		}
		pt, _, da1After := s.Feed([]byte("\x1b[?62;22c"))
		if da1After || string(pt) != "\x1b[?62;22c" {
			t.Fatalf("post-fallback DA1: da1=%v pt=%q", da1After, pt)
		}
	})

	t.Run("unsupported version, wrong draft rev, and unknown future params", func(t *testing.T) {
		for name, input := range map[string]string{
			"unsupportedVersion": v.ProbeUnsupportedVersion.Input,
			"wrongDraftRev":      v.ProbeWrongDraftRev.Input,
		} {
			var s Session
			s.Probe()
			s.Feed([]byte(input))
			if s.Ok() || s.Enter(nil) != "" {
				t.Fatalf("%s: expected MVS disabled", name)
			}
		}
		var s2 Session
		s2.Probe()
		_, msgs, _ := s2.Feed([]byte(v.ProbeUnknownParamsAndFeatures.Input))
		if !s2.Ok() || !reflect.DeepEqual(*s2.Capabilities, v.ProbeUnknownParamsAndFeatures.ExpectedCapabilities) {
			t.Fatalf("caps=%+v", s2.Capabilities)
		}
		if msgs[0].Params["constructor"] != "1" || msgs[0].Params["__proto__"] != "pollute" {
			t.Fatalf("proto keys=%+v", msgs[0].Params)
		}
	})

	t.Run("viewport lifecycle and deterministic canonical ordering", func(t *testing.T) {
		vl := v.ViewportLifecycle
		var s Session
		s.Probe()
		s.Feed([]byte(vl.ProbeInput))
		s.Enter(u64ptr(1))
		for _, ev := range vl.Events {
			s.Feed([]byte(ev))
		}
		if len(s.Viewports) != vl.ExpectedViewportCount || s.InputSource != vl.ExpectedInputSource {
			t.Fatalf("vp=%d in=%q", len(s.Viewports), s.InputSource)
		}
		if act := s.CanonicalViewport(); act == nil || act.ID != vl.ExpectedCanonicalID {
			t.Fatalf("canonical=%+v want %s", act, vl.ExpectedCanonicalID)
		}
		if !reflect.DeepEqual(*s.Viewports["p4q8n1"], vl.ExpectedMobile) {
			t.Fatalf("mobile=%+v want %+v", *s.Viewports["p4q8n1"], vl.ExpectedMobile)
		}
		for _, ev := range vl.OrderingEvents {
			s.Feed([]byte(ev))
		}
		if act := s.CanonicalViewport(); act == nil || act.ID != vl.ExpectedAfterAddOrderCanonical {
			t.Fatalf("after add canonical=%+v want %s", act, vl.ExpectedAfterAddOrderCanonical)
		}
		s.Feed([]byte(vl.TouchUpdateEvent))
		if act := s.CanonicalViewport(); act == nil || act.ID != vl.ExpectedAfterTouchCanonical {
			t.Fatalf("after touch canonical=%+v want %s", act, vl.ExpectedAfterTouchCanonical)
		}
		s.Feed([]byte(vl.FocusTransferEvent))
		if act := s.CanonicalViewport(); act == nil || act.ID != vl.ExpectedAfterFocusCanonical {
			t.Fatalf("after focus canonical=%+v want %s", act, vl.ExpectedAfterFocusCanonical)
		}
		for _, ev := range vl.RemoveEvents {
			s.Feed([]byte(ev))
		}
		if len(s.Viewports) != vl.ExpectedAfterRemoveCount || s.CanonicalViewport().ID != vl.ExpectedAfterRemoveCanonicalID {
			t.Fatalf("after remove: count=%d canonical=%+v", len(s.Viewports), s.CanonicalViewport())
		}
		s.Feed([]byte(vl.ClearAllEvent))
		if len(s.Viewports) != 0 || s.InputSource != "0" || s.CanonicalViewport() != nil {
			t.Fatalf("after clear all: count=%d in=%q", len(s.Viewports), s.InputSource)
		}
	})

	t.Run("pipelined enter sync with uint64 max gen", func(t *testing.T) {
		pe := v.PipelinedEnterSync
		var s Session
		s.Probe()
		s.Feed([]byte(pe.ProbeInput))
		s.Enter(u64ptr(1))
		for _, ev := range pe.InitialEvents {
			s.Feed([]byte(ev))
		}
		if !s.Synced || len(s.Viewports) != 2 {
			t.Fatalf("initial sync=%v vps=%d", s.Synced, len(s.Viewports))
		}
		reGen, err := strconv.ParseUint(pe.ReenterGen, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		s.Enter(&reGen)
		for _, ev := range pe.StaleEvents {
			s.Feed([]byte(ev))
		}
		if s.Synced || len(s.Viewports) != 2 {
			t.Fatalf("stale sync should not settle: synced=%v vps=%d", s.Synced, len(s.Viewports))
		}
		for _, ev := range pe.FreshEvents {
			s.Feed([]byte(ev))
		}
		if !s.Synced {
			t.Fatal("expected synced after matching gen")
		}
		var ids []string
		for id := range s.Viewports {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		if !reflect.DeepEqual(ids, pe.ExpectedSurvivingIDs) {
			t.Fatalf("surviving=%v want %v", ids, pe.ExpectedSurvivingIDs)
		}
	})

	t.Run("frame wrapping, VT-state-aware unwrapping, and encoder safety", func(t *testing.T) {
		fw := v.FrameWrapping
		wire, err := WrapFrame(fw.ID, []byte(fw.Payload), fw.Cols, fw.Rows)
		if err != nil {
			t.Fatal(err)
		}
		if string(wire) != fw.ExpectedWire {
			t.Fatalf("wire=%q want %q", wire, fw.ExpectedWire)
		}
		f := UnwrapFrame(wire)
		if f == nil || f.ID != fw.ID || f.Cols != fw.Cols || f.Rows != fw.Rows || f.Payload != fw.Payload {
			t.Fatalf("unwrap=%+v", f)
		}
		for _, vf := range fw.ValidFrames {
			got := UnwrapFrame([]byte(vf.Wire))
			if got == nil || got.ID != vf.ExpectedID || got.Cols != vf.ExpectedCols || got.Rows != vf.ExpectedRows || got.Payload != vf.ExpectedPayload {
				t.Fatalf("%s: got=%+v", vf.Name, got)
			}
		}
		for _, bad := range fw.InvalidFrames {
			if UnwrapFrame([]byte(bad)) != nil {
				t.Fatalf("expected nil for invalid frame %q", bad)
			}
		}
		if _, err := WrapFrame("0", []byte("bad"), 0, 0); err == nil {
			t.Fatal("expected error for id=0")
		}
		if _, err := WrapFrame("k7m2x9", []byte("bad"), 80, 0); err == nil {
			t.Fatal("expected error for unpaired dims")
		}
		if _, err := WrapFrame("k7m2x9", []byte("hi\x1b]7588;end\x1b\\"), 0, 0); err == nil {
			t.Fatal("expected error for embedded OSC 7588 introducer")
		}
		if _, err := Encode("enter"); err == nil {
			t.Fatal("expected error for enter without tok")
		}
		if _, err := Encode("vp", "id=k7m2x9", "c=4097", "r=24"); err == nil {
			t.Fatal("expected error for c=4097")
		}
	})

	t.Run("chunked byte-by-byte stream", func(t *testing.T) {
		var s Session
		var pt []byte
		var got []struct{ Cmd, ID string }
		for _, b := range []byte(v.ChunkedStream.Stream) {
			p, msgs, _ := s.Feed([]byte{b})
			pt = append(pt, p...)
			for _, m := range msgs {
				got = append(got, struct{ Cmd, ID string }{m.Cmd, m.Params["id"]})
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
			if got[i].Cmd != want.Cmd || got[i].ID != want.ID {
				t.Fatalf("msg[%d]=%+v want %+v", i, got[i], want)
			}
		}
	})

	t.Run("valid messages, malformed rejections, and 4096/4097 drop recovery", func(t *testing.T) {
		for _, vm := range v.ValidMessages {
			var s Session
			_, msgs, _ := s.Feed([]byte(vm.Input))
			if len(msgs) != 1 || msgs[0].Cmd != vm.ExpectedCmd || (vm.ExpectedID != "" && msgs[0].Params["id"] != vm.ExpectedID) {
				t.Fatalf("%s: msgs=%+v", vm.Name, msgs)
			}
		}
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

		// Exact 4096-byte body accepted across split ST
		prefix := "future;x="
		body4096 := prefix + strings.Repeat("a", MaxBodyBytes-len(prefix))
		var s4096 Session
		_, m1, _ := s4096.Feed([]byte("\x1b]7588;" + body4096 + "\x1b"))
		pt2, m2, _ := s4096.Feed([]byte("\\ok"))
		if len(m1) != 0 || len(m2) != 1 || m2[0].Cmd != "future" || string(pt2) != "ok" {
			t.Fatalf("4096 boundary failed: m1=%d m2=%d pt=%q", len(m1), len(m2), pt2)
		}

		// 4097-byte body rejected + multi-chunk drop recovery with split ST
		body4097 := prefix + strings.Repeat("a", MaxBodyBytes+1-len(prefix))
		var sDrop Session
		_, dm1, _ := sDrop.Feed([]byte("\x1b]7588;" + body4097))
		dpt2, _, _ := sDrop.Feed([]byte(strings.Repeat("b", 8192)))
		dpt3, _, _ := sDrop.Feed([]byte(strings.Repeat("c", 100) + "\x1b"))
		dpt4, dm4, _ := sDrop.Feed([]byte("\\clean"))
		if len(dm1) != 0 || len(dpt2) != 0 || len(dpt3) != 0 || len(dm4) != 0 || string(dpt4) != "clean" {
			t.Fatalf("4097 drop recovery failed: dm1=%d dpt2=%d dpt3=%d dm4=%d dpt4=%q", len(dm1), len(dpt2), len(dpt3), len(dm4), dpt4)
		}
	})
}
