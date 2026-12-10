import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { PROBE_SEQ, Session, encode, unwrapFrame, wrapFrame } from "./osc7588.ts";

const vectors = JSON.parse(readFileSync(new URL("../conformance/vectors.json", import.meta.url), "utf8"));

test("probe sequence and supported cap;r + DA1", () => {
  const s = new Session();
  assert.equal(s.probe(), vectors.probeSeq);
  assert.equal(PROBE_SEQ, vectors.probeSeq);
  const res = s.feed(vectors.probeSupported.input);
  assert.equal(res.da1, true);
  assert.equal(s.supported, vectors.probeSupported.expectedSupported);
  assert.deepEqual(s.capabilities, vectors.probeSupported.expectedCapabilities);
  assert.equal(s.enter({ alt: 1, gen: 1 }), vectors.probeSupported.expectedEnterSeq);
  assert.equal(s.lease, "active");
});

test("legacy unsupported terminal falls back with zero OSC 7588 bytes", () => {
  const s = new Session();
  s.probe();
  const res = s.feed(vectors.probeUnsupportedLegacy.input);
  assert.equal(res.da1, true);
  assert.equal(s.supported, false);
  assert.equal(s.enter({ alt: 1, gen: 1 }), "");
  assert.equal(s.suspend(), "");
  assert.equal(s.resume({ alt: 1, gen: 1 }), "");
  assert.equal(s.leave(), "");
  assert.equal(s.frame("k7m2x9", vectors.probeUnsupportedLegacy.framePayload), vectors.probeUnsupportedLegacy.expectedFrameOutput);
});

test("unsupported version and unknown future params/features", () => {
  const s1 = new Session();
  s1.probe();
  s1.feed(vectors.probeUnsupportedVersion.input);
  assert.equal(s1.supported, false);
  assert.equal(s1.enter(), "");

  const s2 = new Session();
  s2.probe();
  s2.feed(vectors.probeUnknownParamsAndFeatures.input);
  assert.equal(s2.supported, true);
  assert.deepEqual(s2.capabilities, vectors.probeUnknownParamsAndFeatures.expectedCapabilities);
});

test("viewport lifecycle and unknown id ignoring", () => {
  const s = new Session();
  s.probe();
  s.feed(vectors.viewportLifecycle.probeInput);
  s.enter({ alt: 1, gen: 1 });
  for (const ev of vectors.viewportLifecycle.events) s.feed(ev);
  assert.equal(s.viewports.size, vectors.viewportLifecycle.expectedViewportCount);
  assert.equal(s.activeViewport()?.id, vectors.viewportLifecycle.expectedActiveId);
  assert.deepEqual(s.viewports.get("p4q8n1"), vectors.viewportLifecycle.expectedMobile);

  for (const ev of vectors.viewportLifecycle.afterRemoveEvents) s.feed(ev);
  assert.equal(s.viewports.size, vectors.viewportLifecycle.expectedAfterRemoveCount);
  assert.equal(s.activeViewport()?.id, vectors.viewportLifecycle.expectedAfterRemoveActiveId);

  assert.equal(s.suspend(), encode("mode", "suspend"));
  assert.equal(s.lease, "suspended");
  assert.equal(s.resume({ alt: 1, gen: 2 }), encode("mode", "resume", { alt: 1, gen: 2 }));
  assert.equal(s.lease, "active");
  assert.equal(s.leave(), encode("mode", "leave"));
  assert.equal(s.lease, "legacy");
});

test("frame wrapping and unwrapping", () => {
  const fw = vectors.frameWrapping;
  const wire = wrapFrame(fw.id, fw.payload, { seq: fw.seq, full: fw.full });
  assert.equal(wire, fw.expectedWire);
  const unwrapped = unwrapFrame(wire);
  assert.ok(unwrapped);
  assert.equal(unwrapped.id, fw.id);
  assert.equal(unwrapped.seq, fw.seq);
  assert.equal(unwrapped.full, fw.full);
  assert.equal(unwrapped.payloadText, fw.payload);
  for (const bad of fw.invalidFrames) assert.equal(unwrapFrame(bad), null);
});

test("chunked byte-by-byte stream preserves normal input", () => {
  const s = new Session();
  const raw = new TextEncoder().encode(vectors.chunkedStream.stream);
  let passthrough = "";
  const msgs: Array<{ group: string; verb: string; id?: string }> = [];
  for (const b of raw) {
    const r = s.feed(new Uint8Array([b]));
    passthrough += r.passthroughText;
    for (const m of r.messages) msgs.push({ group: m.group, verb: m.verb, id: m.params.id });
  }
  passthrough += new TextDecoder().decode(s.flush());
  assert.equal(passthrough, vectors.chunkedStream.expectedPassthrough);
  assert.deepEqual(msgs, vectors.chunkedStream.expectedMessages);
});

test("malformed, BEL-terminated, and oversized OSC 7588 ignored cleanly", () => {
  for (const c of vectors.malformedIgnored) {
    const s = new Session();
    const r = s.feed(c.input);
    assert.equal(r.passthroughText, c.expectedPassthrough, c.name);
    assert.equal(r.messages.length, c.expectedMessageCount, c.name);
    if (c.expectedDa1 !== undefined) assert.equal(r.da1, c.expectedDa1, c.name);
  }
  const s = new Session();
  const huge = `\x1b]7588;vp;add;id=k7m2x9;c=80;r=24;x=${"a".repeat(4200)}\x1b\\clean`;
  const r = s.feed(huge);
  assert.equal(r.messages.length, 0);
  assert.equal(r.passthroughText, "clean");
});
