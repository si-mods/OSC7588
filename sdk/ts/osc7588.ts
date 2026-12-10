/** Zero-dependency OSC 7588 (MVS Draft v=0) TypeScript SDK. */

export const PROBE_SEQ = "\x1b]7588;cap;q\x1b\\\x1b[c", MAX_MSG_BYTES = 4096;
const enc = new TextEncoder(), dec = new TextDecoder(), HDR = enc.encode("\x1b]7588;");
const TOK = /^[a-z0-9_-]+$/, VPID = /^[A-Za-z0-9._-]{6,32}$/, VAL = /^[\x21-\x3a\x3c-\x7e]+$/;
export type Lease = "legacy" | "active" | "suspended";
export type Theme = "dark" | "light";
export interface Message { group: string; verb: string; params: Record<string, string>; }
export interface Capabilities { version: number; maxViewports: number; maxFrameBytes: number; features: string[]; }
export interface Viewport { id: string; cols: number; rows: number; px?: string; vis: boolean; focus: boolean; touch: boolean; theme?: Theme; img: boolean; }
export interface Frame { id: string; seq?: number; full: boolean; payload: Uint8Array; payloadText: string; }
export type Token = { kind: "passthrough"; data: Uint8Array } | { kind: "msg"; msg: Message } | { kind: "da1" };
export interface FeedResult { passthrough: Uint8Array; passthroughText: string; messages: Message[]; da1: boolean; }

const u64 = (s: string | undefined, lo = 0n, hi = 18446744073709551615n): number | null =>
  s && /^\d+$/.test(s) && BigInt(s) >= lo && BigInt(s) <= hi ? Number(s) : null;
const bit = (s: string | undefined): boolean => s === "0" || s === "1";
const vpId = (s: string | undefined): s is string => !!s && s !== "0" && VPID.test(s);
const pxOk = (s: string): boolean => { const i = s.indexOf("x"); return i > 0 && u64(s.slice(0, i), 1n, 4294967295n) !== null && u64(s.slice(i + 1), 1n, 4294967295n) !== null; };
const cat = (a: Uint8Array, b: Uint8Array): Uint8Array => { if (!a.length) return b; const o = new Uint8Array(a.length + b.length); o.set(a); o.set(b, a.length); return o; };

export function encode(group: string, verb: string, params: Record<string, string | number | boolean | undefined> = {}): string {
  const parts = [group, verb];
  for (const [k, v] of Object.entries(params)) if (v !== undefined && v !== "") parts.push(`${k}=${typeof v === "boolean" ? (v ? 1 : 0) : v}`);
  return `\x1b]7588;${parts.join(";")}\x1b\\`;
}

export function wrapFrame(id: string, payload: string, opts: { seq?: number; full?: boolean } = {}): string {
  return encode("f", "begin", { id, seq: opts.seq, full: opts.full ? 1 : undefined }) + payload + encode("f", "end", { id, seq: opts.seq });
}

function validCmd(g: string, v: string, p: Record<string, string>): boolean {
  const k = `${g};${v}`, th = (s?: string) => !s || s === "dark" || s === "light";
  const optU = (s: string | undefined, lo = 0n, hi = 18446744073709551615n) => s === undefined || u64(s, lo, hi) !== null;
  const optB = (s?: string) => s === undefined || bit(s);
  if (k === "cap;r") return u64(p.v) !== null && u64(p.max, 1n, 4294967295n) !== null && u64(p.max_frame, 1n, 4294967295n) !== null && (!p.feat || p.feat.split(",").every((t) => TOK.test(t)));
  if (k === "vp;add") return vpId(p.id) && u64(p.c, 1n, 1000n) !== null && u64(p.r, 1n, 1000n) !== null && (!p.px || pxOk(p.px)) && optB(p.vis) && optB(p.focus) && optB(p.touch) && th(p.theme) && optB(p.img);
  if (k === "vp;sync") return bit(p.alt) && optU(p.gen);
  if (k === "vp;resize") return vpId(p.id) && u64(p.c, 1n, 1000n) !== null && u64(p.r, 1n, 1000n) !== null && (!p.px || pxOk(p.px));
  if (k === "vp;state") return vpId(p.id) && optB(p.vis) && optB(p.focus) && th(p.theme);
  if (k === "vp;redraw" || k === "vp;rm") return vpId(p.id);
  if (k === "in;src") return p.id === "0" || vpId(p.id);
  if (k === "f;begin") return vpId(p.id) && optU(p.seq) && optB(p.full);
  if (k === "f;end") return vpId(p.id) && optU(p.seq);
  if (k === "mode;enter" || k === "mode;resume") return optB(p.alt) && optU(p.gen);
  return true;
}

export function parseBody(raw: Uint8Array): Message | null {
  const parts = dec.decode(raw).split(";");
  if (parts.length < 2 || !TOK.test(parts[0]) || !TOK.test(parts[1])) return null;
  const params: Record<string, string> = {};
  for (let i = 2; i < parts.length; i++) {
    const eq = parts[i].indexOf("=");
    if (eq <= 0 || eq === parts[i].length - 1) return null;
    const k = parts[i].slice(0, eq), v = parts[i].slice(eq + 1);
    if (!TOK.test(k) || !VAL.test(v) || k in params) return null;
    params[k] = v;
  }
  return validCmd(parts[0], parts[1], params) ? { group: parts[0], verb: parts[1], params } : null;
}

export class Scanner {
  private buf = new Uint8Array(0);
  private drop = false;

  scan(chunk: Uint8Array | string): Token[] {
    const b = typeof chunk === "string" ? enc.encode(chunk) : chunk;
    if (b.length) this.buf = cat(this.buf, b);
    const out: Token[] = [];
    const emit = (n: number) => { out.push({ kind: "passthrough", data: this.buf.slice(0, n) }); this.buf = this.buf.subarray(n); };
    while (this.buf.length > 0) {
      if (this.drop) {
        const idx = this.scanAbort(0);
        if (idx === -1) break;
        this.buf = this.buf.subarray(idx); this.drop = false; continue;
      }
      if (this.buf[0] !== 0x1b) { const esc = this.buf.indexOf(0x1b); emit(esc === -1 ? this.buf.length : esc); continue; }
      if (this.buf.length === 1) break;
      if (this.buf[1] === 0x5d) {
        const lim = Math.min(this.buf.length, HDR.length);
        if (!HDR.subarray(0, lim).every((x, i) => this.buf[i] === x)) { emit(2); continue; }
        if (this.buf.length < HDR.length) break;
        const idx = this.scanAbort(HDR.length);
        if (idx === -1) { if (this.buf.length > MAX_MSG_BYTES) { this.drop = true; this.buf = new Uint8Array(0); } break; }
        const st = idx >= HDR.length + 2 && this.buf[idx - 2] === 0x1b && this.buf[idx - 1] === 0x5c;
        const msg = st && idx <= MAX_MSG_BYTES ? parseBody(this.buf.subarray(HDR.length, idx - 2)) : null;
        this.buf = this.buf.subarray(idx);
        if (msg) out.push({ kind: "msg", msg });
        continue;
      }
      if (this.buf[1] === 0x5b) {
        let i = this.buf.length > 2 && this.buf[2] === 0x3f ? 3 : 2, done = false;
        for (; i < this.buf.length && i < 64; i++) {
          const c = this.buf[i];
          if (c === 0x63) { out.push({ kind: "da1" }); this.buf = this.buf.subarray(i + 1); done = true; break; }
          if ((c < 0x30 || c > 0x39) && c !== 0x3b) { emit(c === 0x1b ? i : i + 1); done = true; break; }
        }
        if (done) continue;
        if (this.buf.length < 64) break;
      }
      emit(this.buf[1] === 0x1b ? 1 : 2);
    }
    return out;
  }

  private scanAbort(start: number): number {
    for (let i = start; i < this.buf.length; i++) {
      const b = this.buf[i];
      if (b === 0x07 || b === 0x18 || b === 0x1a || b === 0x9c || b === 0x9d) return i + 1;
      if (b === 0x1b) return i + 1 === this.buf.length ? -1 : (this.buf[i + 1] === 0x5c ? i + 2 : i);
    }
    return -1;
  }
  flush(): Uint8Array {
    const osc = this.buf.length >= HDR.length && HDR.every((b, i) => this.buf[i] === b);
    const out = osc || this.drop ? new Uint8Array(0) : this.buf;
    this.buf = new Uint8Array(0); this.drop = false; return out;
  }
}

export function unwrapFrame(input: Uint8Array | string): Frame | null {
  let open: { id: string; seq?: number; full: boolean } | null = null, chunks = new Uint8Array(0);
  for (const t of new Scanner().scan(input)) {
    if (t.kind === "msg" && t.msg.group === "f" && t.msg.verb === "begin" && !open)
      open = { id: t.msg.params.id, seq: t.msg.params.seq ? Number(t.msg.params.seq) : undefined, full: t.msg.params.full === "1" };
    else if (t.kind === "passthrough" && open) chunks = cat(chunks, t.data);
    else if (t.kind === "msg" && t.msg.group === "f" && t.msg.verb === "end" && open) {
      const seq = t.msg.params.seq ? Number(t.msg.params.seq) : undefined;
      return t.msg.params.id === open.id && seq === open.seq ? { ...open, payload: chunks, payloadText: dec.decode(chunks) } : null;
    } else return null;
  }
  return null;
}

export class Session {
  private scanner = new Scanner();
  supported: boolean | null = null;
  capabilities: Capabilities | null = null;
  lease: Lease = "legacy";
  viewports = new Map<string, Viewport>();
  inputSource = "0";

  probe(): string { this.supported = null; return PROBE_SEQ; }
  enter(opts: { alt?: 0 | 1; gen?: number } = {}): string { return this.supported === true ? (this.lease = "active", encode("mode", "enter", { alt: opts.alt ?? 1, gen: opts.gen })) : ""; }
  suspend(): string { return this.supported === true && this.lease === "active" ? (this.lease = "suspended", encode("mode", "suspend")) : ""; }
  resume(opts: { alt?: 0 | 1; gen?: number } = {}): string { return this.supported === true ? (this.lease = "active", encode("mode", "resume", opts)) : ""; }
  leave(): string {
    if (this.supported !== true || this.lease === "legacy") return "";
    this.lease = "legacy"; this.viewports.clear(); this.inputSource = "0"; return encode("mode", "leave");
  }
  frame(id: string, payload: string, opts: { seq?: number; full?: boolean } = {}): string { return this.supported === true ? wrapFrame(id, payload, opts) : payload; }
  activeViewport(): Viewport | null {
    if (this.inputSource !== "0" && this.viewports.has(this.inputSource)) return this.viewports.get(this.inputSource)!;
    for (const vp of this.viewports.values()) if (vp.focus) return vp;
    for (const vp of this.viewports.values()) if (vp.vis) return vp;
    return null;
  }
  feed(chunk: Uint8Array | string): FeedResult {
    let pt = new Uint8Array(0), da1 = false; const messages: Message[] = [];
    for (const tok of this.scanner.scan(chunk)) {
      if (tok.kind === "passthrough") pt = cat(pt, tok.data);
      else if (tok.kind === "da1") { da1 = true; if (this.supported === null) this.supported = false; }
      else { messages.push(tok.msg); this.apply(tok.msg); }
    }
    return { passthrough: pt, passthroughText: dec.decode(pt), messages, da1 };
  }
  flush(): Uint8Array { return this.scanner.flush(); }

  private apply(m: Message): void {
    const p = m.params, k = `${m.group};${m.verb}`, clearFocus = () => { for (const v of this.viewports.values()) v.focus = false; };
    if (k === "cap;r") {
      this.capabilities = { version: Number(p.v), maxViewports: Number(p.max), maxFrameBytes: Number(p.max_frame), features: p.feat ? p.feat.split(",") : [] };
      this.supported = this.capabilities.version === 0;
    } else if (k === "vp;add") {
      const prev = this.viewports.get(p.id), focus = p.focus !== undefined ? p.focus === "1" : (prev?.focus ?? false);
      if (focus) clearFocus();
      this.viewports.set(p.id, {
        id: p.id, cols: Number(p.c), rows: Number(p.r), px: p.px ?? prev?.px, vis: p.vis !== undefined ? p.vis === "1" : (prev?.vis ?? true),
        focus, touch: p.touch !== undefined ? p.touch === "1" : (prev?.touch ?? false), theme: (p.theme as Theme | undefined) ?? prev?.theme,
        img: p.img !== undefined ? p.img === "1" : (prev?.img ?? false),
      });
    } else if (k === "vp;resize") { const vp = this.viewports.get(p.id); if (vp) { vp.cols = Number(p.c); vp.rows = Number(p.r); if (p.px) vp.px = p.px; } }
    else if (k === "vp;state") {
      const vp = this.viewports.get(p.id); if (!vp) return;
      if (p.vis !== undefined) vp.vis = p.vis === "1";
      if (p.focus !== undefined) { if (p.focus === "1") clearFocus(); vp.focus = p.focus === "1"; }
      if (p.theme !== undefined) vp.theme = p.theme as Theme;
    } else if (k === "vp;rm") { this.viewports.delete(p.id); if (this.inputSource === p.id) this.inputSource = "0"; }
    else if (k === "vp;reset") { this.viewports.clear(); this.inputSource = "0"; }
    else if (k === "in;src") this.inputSource = p.id;
  }
}
