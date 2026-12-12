import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { MAX_BODY_BYTES, PROBE_SEQ, Session, encode, unwrapFrame, wrapFrame } from "./osc7588.ts";

const vectors = JSON.parse(readFileSync(new URL("../conformance/vectors.json", import.meta.url), "utf8"));

test("probe sequence, supported cap + DA1, and post-probe DA1 passthrough", () => {
  const s = new Session();
  assert.equal(s.probe(), vectors.probeSeq);
  assert.equal(PROBE_SEQ, vectors.probeSeq);
  const res = s.feed(vectors.probeSupported.input);
  assert.equal(res.da1, true);
  assert.equal(s.supported, vectors.probeSupported.expectedSupported);
  assert.deepEqual(s.capabilities, vectors.probeSupported.expectedCapabilities);
  assert.equal(s.token, vectors.probeSupported.expectedCapabilities.token);
  assert.equal(s.enter({ gen: 1n }), vectors.probeSupported.expectedEnterSeq);
  assert.equal(s.lease, "active");

  // Once probe settled, subsequent DA1 responses must pass through untouched
  const after = s.feed("\x1b[?62;22c");
  assert.equal(after.da1, false);
  assert.equal(after.passthroughText, "\x1b[?62;22c");

  // Unsolicited cap while ACTIVE must NOT overwrite token or capabilities
  s.feed(vectors.capSecurity.unsolicitedCapWhileActive);
  assert.equal(s.token, vectors.probeSupported.expectedCapabilities.token);
  assert.deepEqual(s.capabilities, vectors.probeSupported.expectedCapabilities);

  assert.equal(s.leave(), vectors.probeSupported.expectedLeaveSeq);
  assert.equal(s.lease, "legacy");
  assert.equal(s.token, null);
  assert.equal(s.enter({ gen: 2n }), "");
  assert.equal(s.leave(), "");

  // cap arriving after DA1 in the same chunk must be ignored
  const sLate = new Session();
  sLate.probe();
  const rLate = sLate.feed(vectors.capSecurity.capAfterDa1SameChunk);
  assert.equal(rLate.da1, true);
  assert.equal(sLate.supported, false);
  assert.equal(sLate.token, null);
  assert.equal(sLate.capabilities, null);
});

test("interleaved input between cap and DA1 across every split boundary and 1-byte streaming", () => {
  const iv = vectors.probeInterleavedSplit;
  const raw = new TextEncoder().encode(iv.input);

  // Every 2-part split boundary (splits ESC \, cap body, interleaved input, and DA1)
  for (let cut = 1; cut < raw.length; cut++) {
    const s = new Session();
    s.probe();
    const r1 = s.feed(raw.subarray(0, cut));
    const r2 = s.feed(raw.subarray(cut));
    assert.equal(r1.da1 || r2.da1, true, `da1 cut=${cut}`);
    assert.equal(s.supported, iv.expectedSupported, `supported cut=${cut}`);
    assert.equal(s.token, iv.expectedToken, `token cut=${cut}`);
    assert.equal(r1.passthroughText + r2.passthroughText, iv.expectedPassthrough, `pt cut=${cut}`);
  }

  // 1-byte-at-a-time streaming
  const s1 = new Session();
  s1.probe();
  let da1Seen = false;
  let pt = "";
  for (let i = 0; i < raw.length; i++) {
    const r = s1.feed(raw.subarray(i, i + 1));
    if (r.da1) da1Seen = true;
    pt += r.passthroughText;
  }
  assert.equal(da1Seen, true);
  assert.equal(s1.supported, iv.expectedSupported);
  assert.equal(s1.token, iv.expectedToken);
  assert.equal(pt, iv.expectedPassthrough);
});

test("legacy unsupported terminal falls back with zero OSC 7588 bytes", () => {
  const s = new Session();
  s.probe();
  const res = s.feed(vectors.probeUnsupportedLegacy.input);
  assert.equal(res.da1, true);
  assert.equal(s.supported, false);
  assert.equal(s.enter({ gen: 1n }), "");
  assert.equal(s.leave(), "");
  assert.equal(s.frame("k7m2x9", vectors.probeUnsupportedLegacy.framePayload), vectors.probeUnsupportedLegacy.expectedFrameOutput);

  // Subsequent DA1 after legacy fallback passes through
  const after = s.feed("\x1b[?62;22c");
  assert.equal(after.da1, false);
  assert.equal(after.passthroughText, "\x1b[?62;22c");
});

test("unsupported version, wrong draft rev, and unknown future params/features", () => {
  for (const key of ["probeUnsupportedVersion", "probeWrongDraftRev"] as const) {
    const s = new Session();
    s.probe();
    s.feed(vectors[key].input);
    assert.equal(s.supported, false, key);
    assert.equal(s.enter(), "", key);
  }

  const s2 = new Session();
  s2.probe();
  const r2 = s2.feed(vectors.probeUnknownParamsAndFeatures.input);
  assert.equal(s2.supported, true);
  assert.deepEqual(s2.capabilities, vectors.probeUnknownParamsAndFeatures.expectedCapabilities);
  assert.equal(r2.messages[0].params.constructor, "1");
  assert.equal(r2.messages[0].params["__proto__"], "pollute");
});

test("viewport lifecycle, partial patches, vis=0 input reset, and deterministic canonical ordering", () => {
  const vl = vectors.viewportLifecycle;
  const s = new Session();
  s.probe();
  s.feed(vl.probeInput);
  s.enter({ gen: 1n });
  for (const ev of vl.events) s.feed(ev);
  assert.equal(s.viewports.size, vl.expectedViewportCount);
  assert.equal(s.inputSource, vl.expectedInputSource);
  assert.equal(s.canonicalViewport()?.id, vl.expectedCanonicalId);
  assert.deepEqual(s.viewports.get("p4q8n1"), vl.expectedMobile);

  for (const ev of vl.orderingEvents) s.feed(ev);
  assert.equal(s.canonicalViewport()?.id, vl.expectedAfterAddOrderCanonicalId);

  s.feed(vl.touchUpdateEvent);
  assert.equal(s.canonicalViewport()?.id, vl.expectedAfterTouchCanonicalId);

  s.feed(vl.focusTransferEvent);
  assert.equal(s.canonicalViewport()?.id, vl.expectedAfterFocusCanonicalId);

  for (const ev of vl.removeEvents) s.feed(ev);
  assert.equal(s.viewports.size, vl.expectedAfterRemoveCount);
  assert.equal(s.canonicalViewport()?.id, vl.expectedAfterRemoveCanonicalId);

  s.feed(vl.clearAllEvent);
  assert.equal(s.viewports.size, 0);
  assert.equal(s.inputSource, "0");
  assert.equal(s.canonicalViewport(), null);
});

test("pipelined enter + uint64 max gen reconciliation clears stale announced set", () => {
  const pe = vectors.pipelinedEnterSync;
  const s = new Session();
  s.probe();
  s.feed(pe.probeInput);
  s.enter({ gen: 1n });
  for (const ev of pe.initialEvents) s.feed(ev);
  assert.equal(s.synced, true);
  assert.equal(s.viewports.size, 2);

  s.enter({ gen: BigInt(pe.reenterGen) });
  assert.equal(s.synced, false);
  for (const ev of pe.staleEvents) s.feed(ev);
  assert.equal(s.synced, false);
  assert.equal(s.viewports.size, 2);

  for (const ev of pe.freshEvents) s.feed(ev);
  assert.equal(s.synced, true);
  assert.deepEqual([...s.viewports.keys()], pe.expectedSurvivingIds);
});

test("frame wrapping, VT-state-aware unwrapping, and encoder safety", () => {
  const fw = vectors.frameWrapping;
  const wire = wrapFrame(fw.id, fw.payload, { cols: fw.cols, rows: fw.rows });
  assert.equal(wire, fw.expectedWire);
  const unwrapped = unwrapFrame(wire);
  assert.ok(unwrapped);
  assert.equal(unwrapped.id, fw.id);
  assert.equal(unwrapped.cols, fw.cols);
  assert.equal(unwrapped.rows, fw.rows);
  assert.equal(unwrapped.payloadText, fw.payload);

  for (const vf of fw.validFrames) {
    const f = unwrapFrame(vf.wire);
    assert.ok(f, vf.name);
    assert.equal(f.id, vf.expectedId, vf.name);
    assert.equal(f.cols, vf.expectedCols, vf.name);
    assert.equal(f.rows, vf.expectedRows, vf.name);
    assert.equal(f.payloadText, vf.expectedPayload, vf.name);
  }
  for (const bad of fw.invalidFrames) assert.equal(unwrapFrame(bad), null, bad);

  assert.throws(() => wrapFrame("0", "bad"));
  assert.throws(() => wrapFrame("k7m2x9", "bad", { cols: 80 }));
  assert.throws(() => wrapFrame("k7m2x9", "hi\x1b]7588;end\x1b\\"));
  assert.throws(() => encode("enter", {}));
  assert.throws(() => encode("vp", { id: "k7m2x9", c: 4097, r: 24 }));
});

test("chunked byte-by-byte stream preserves UTF-8 and BEL/ST messages", () => {
  const s = new Session();
  const raw = new TextEncoder().encode(vectors.chunkedStream.stream);
  let passthrough = "";
  const msgs: Array<{ cmd: string; id?: string }> = [];
  for (const b of raw) {
    const r = s.feed(new Uint8Array([b]));
    passthrough += r.passthroughText;
    for (const m of r.messages) msgs.push({ cmd: m.cmd, id: m.params.id });
  }
  passthrough += new TextDecoder().decode(s.flush());
  assert.equal(passthrough, vectors.chunkedStream.expectedPassthrough);
  assert.deepEqual(msgs, vectors.chunkedStream.expectedMessages);
});

test("valid messages, malformed rejections, and 4096/4097 drop-mode recovery", () => {
  for (const vm of vectors.validMessages) {
    const s = new Session();
    const r = s.feed(vm.input);
    assert.equal(r.messages.length, 1, vm.name);
    assert.equal(r.messages[0].cmd, vm.expectedCmd, vm.name);
    if (vm.expectedId !== undefined) assert.equal(r.messages[0].params.id, vm.expectedId, vm.name);
  }

  for (const c of vectors.malformedIgnored) {
    const s = new Session();
    const r = s.feed(c.input);
    assert.equal(r.passthroughText, c.expectedPassthrough, c.name);
    assert.equal(r.messages.length, c.expectedMessageCount, c.name);
    if (c.expectedDa1 !== undefined) assert.equal(r.da1, c.expectedDa1, c.name);
  }

  // Exact 4096-byte control body accepted (split before ST backslash)
  const prefix = "future;x=";
  const body4096 = prefix + "a".repeat(MAX_BODY_BYTES - prefix.length);
  assert.equal(body4096.length, MAX_BODY_BYTES);
  const s4096 = new Session();
  const r4096a = s4096.feed(`\x1b]7588;${body4096}\x1b`);
  assert.equal(r4096a.messages.length, 0);
  const r4096b = s4096.feed("\\ok");
  assert.equal(r4096b.messages.length, 1);
  assert.equal(r4096b.messages[0].cmd, "future");
  assert.equal(r4096b.passthroughText, "ok");

  // 4097-byte control body rejected + multi-chunk drop recovery with split ST
  const body4097 = prefix + "a".repeat(MAX_BODY_BYTES + 1 - prefix.length);
  const sDrop = new Session();
  assert.equal(sDrop.feed(`\x1b]7588;${body4097}`).messages.length, 0);
  assert.equal(sDrop.feed("b".repeat(8192)).passthroughText, "");
  assert.equal(sDrop.feed("c".repeat(100) + "\x1b").passthroughText, "");
  const recovered = sDrop.feed("\\clean");
  assert.equal(recovered.messages.length, 0);
  assert.equal(recovered.passthroughText, "clean");
});
