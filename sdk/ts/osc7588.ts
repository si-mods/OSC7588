/** Zero-dependency OSC 7588 (MVS Draft 0.2, v=0:rev=2) TypeScript SDK. */

export const PROBE_SEQ = "\x1b]7588;?;v=0:rev=2\x1b\\\x1b[c", MAX_BODY_BYTES = 4096, DEFAULT_MAX_FRAME_BYTES = 4194304;
const enc = new TextEncoder(), dec = new TextDecoder(), HDR = enc.encode("\x1b]7588;"), EMPTY = new Uint8Array(0);
const RE_CMD = /^(\?|[a-z0-9_-]+)$/, RE_KEY = /^[a-z0-9_-]+$/, RE_VAL = /^[\x21-\x39\x3c-\x7e]+$/;
const RE_VPID = /^[A-Za-z0-9._-]{6,32}$/, RE_TOK = /^[A-Za-z0-9_-]{8,32}$/, RE_UINT = /^(0|[1-9][0-9]*)$/;
const U32_MAX = 4294967295n, U64_MAX = 18446744073709551615n, VT_GROUND = 0, VT_OTHER_OSC = 1, VT_ST_STRING = 2, VT_SOS = 3;

export type Lease = "legacy" | "active";
export type Theme = "dark" | "light";
export interface Message { cmd: string; params: Record<string, string>; }
export interface Capabilities { version: number; revision: number; token: string; maxFrameBytes: number; features: string[]; }
export interface Viewport { id: string; cols: number; rows: number; px?: string; vis: boolean; focus: boolean; theme?: Theme; img: boolean; }
export interface Frame { id: string; cols?: number; rows?: number; payload: Uint8Array; payloadText: string; }
export type Token = { kind: "passthrough"; data: Uint8Array } | { kind: "msg"; msg: Message } | { kind: "da1" };
export interface FeedResult { passthrough: Uint8Array; passthroughText: string; messages: Message[]; da1: boolean; }

const uintIn = (s: string, lo: bigint, hi: bigint): boolean => RE_UINT.test(s) && BigInt(s) >= lo && BigInt(s) <= hi;
const splitUints = (s: string, sep: string, min: number, max: number, lo: bigint, hi: bigint): boolean => {
  const p = s.split(sep); return p.length >= min && p.length <= max && p.every((x) => uintIn(x, lo, hi));
};

function validParam(cmd: string, k: string, v: string): boolean {
  if (k === "v") return cmd === "?" ? splitUints(v, ",", 1, 8, 0n, U32_MAX) : uintIn(v, 0n, U32_MAX);
  if (k === "rev") return uintIn(v, 0n, U32_MAX);
  if (k === "tok") return RE_TOK.test(v);
  if (k === "max_frame") return uintIn(v, 1n, U32_MAX);
  if (k === "feat") return v.split(",").every((t) => RE_KEY.test(t));
  if (k === "gen") return uintIn(v, 0n, U64_MAX);
  if (k === "id") return ((cmd === "in" || cmd === "begin") && v === "0") || RE_VPID.test(v);
  if (k === "c" || k === "r") return uintIn(v, 1n, 4096n);
  if (k === "px") return splitUints(v, "x", 2, 2, 1n, U32_MAX);
  if (k === "vis" || k === "focus" || k === "img" || k === "redraw") return v === "0" || v === "1";
  return k !== "theme" || v === "dark" || v === "light";
}

function validCmd(cmd: string, p: Record<string, string>): boolean {
  if (cmd === "cap") return "v" in p && "tok" in p && (p.v !== "0" || "rev" in p);
  if (cmd === "enter" || cmd === "leave") return "tok" in p;
  if (cmd === "vp" || cmd === "begin") return "id" in p && (("c" in p) === ("r" in p));
  return cmd !== "in" || "id" in p;
}

function concatChunks(chunks: Uint8Array[]): Uint8Array {
  if (chunks.length <= 1) return chunks[0] ?? EMPTY;
  const out = new Uint8Array(chunks.reduce((n, c) => n + c.length, 0));
  for (let i = 0, off = 0; i < chunks.length; off += chunks[i++].length) out.set(chunks[i], off);
  return out;
}

export function parseBody(raw: Uint8Array): Message | null {
  if (!raw.length || raw.length > MAX_BODY_BYTES || raw.some((b) => b < 0x21 || b > 0x7e)) return null;
  const s = dec.decode(raw), semi = s.indexOf(";");
  const cmd = semi === -1 ? s : s.slice(0, semi), rest = semi === -1 ? "" : s.slice(semi + 1);
  if (!RE_CMD.test(cmd) || (semi !== -1 && !rest)) return null;
  const params: Record<string, string> = Object.create(null);
  if (rest) for (const item of rest.split(":")) {
    const eq = item.indexOf("=");
    if (eq <= 0 || eq === item.length - 1) return null;
    const k = item.slice(0, eq), v = item.slice(eq + 1);
    if (!RE_KEY.test(k) || !RE_VAL.test(v) || k in params || !validParam(cmd, k, v)) return null;
    params[k] = v;
  }
  return validCmd(cmd, params) ? { cmd, params } : null;
}

export function encode(cmd: string, params: Record<string, string | number | bigint | boolean | undefined> = {}): string {
  const kvs: string[] = [];
  for (const [k, raw] of Object.entries(params)) {
    if (raw === undefined || raw === "") continue;
    const v = typeof raw === "boolean" ? (raw ? "1" : "0") : String(raw);
    if (!RE_KEY.test(k) || !RE_VAL.test(v)) throw new Error(`OSC 7588: invalid parameter ${k}=${v}`);
    kvs.push(`${k}=${v}`);
  }
  const body = kvs.length ? `${cmd};${kvs.join(":")}` : cmd;
  if (!parseBody(enc.encode(body))) throw new Error(`OSC 7588: invalid message ${body}`);
  return `\x1b]7588;${body}\x1b\\`;
}

export function wrapFrame(id: string, payload: string, opts: { cols?: number; rows?: number } = {}): string {
  if (!RE_VPID.test(id)) throw new Error(`OSC 7588: invalid viewport id ${id}`);
  if (payload.includes("\x1b]7588;")) throw new Error("OSC 7588: frame payload contains OSC 7588 introducer");
  return encode("begin", { id, c: opts.cols, r: opts.rows }) + payload + encode("end");
}

function findCtrl(buf: Uint8Array, start: number, allowBel: boolean): number {
  for (let i = start; i < buf.length; i++) if (buf[i] === 0x18 || buf[i] === 0x1a || buf[i] === 0x1b || (allowBel && buf[i] === 0x07)) return i;
  return -1;
}

export class Scanner {
  private buf: Uint8Array = EMPTY;
  private drop = false;
  private vtState = VT_GROUND;
  detectDa1: boolean;
  private readonly vtStrings: boolean;

  constructor(opts: { detectDa1?: boolean; vtStrings?: boolean } = {}) {
    this.detectDa1 = opts.detectDa1 ?? true;
    this.vtStrings = opts.vtStrings ?? false;
  }

  scan(chunk: Uint8Array | string): Token[] { const out: Token[] = []; this.scanEach(chunk, (t) => out.push(t)); return out; }

  private scanOsc(buf: Uint8Array, pos: number, onTok: (t: Token) => void): [number, boolean] {
    const start = this.drop ? pos : pos + HDR.length, i = findCtrl(buf, start, true);
    if (i === -1) { if (this.drop || buf.length - start > MAX_BODY_BYTES) { this.drop = true; return [buf.length, false]; } return [pos, false]; }
    const rel = i - start;
    if (buf[i] === 0x1b && i + 1 === buf.length) { if (this.drop || rel > MAX_BODY_BYTES) { this.drop = true; return [i, false]; } return [pos, false]; }
    const isSt = buf[i] === 0x1b && buf[i + 1] === 0x5c;
    if (!this.drop && (buf[i] === 0x07 || isSt) && rel <= MAX_BODY_BYTES) { const m = parseBody(buf.subarray(start, i)); if (m) onTok({ kind: "msg", msg: m }); }
    this.drop = false;
    return [isSt ? i + 2 : (buf[i] === 0x1b ? i : i + 1), true];
  }

  scanEach(chunk: Uint8Array | string, onTok: (t: Token) => void): void {
    const b = typeof chunk === "string" ? enc.encode(chunk) : chunk;
    const buf = !this.buf.length ? b : (!b.length ? this.buf : concatChunks([this.buf, b])), len = buf.length;
    let pos = 0;
    const emit = (end: number) => { if (end > pos) onTok({ kind: "passthrough", data: buf.slice(pos, end) }); pos = end; };

    while (pos < len) {
      if (this.vtState === VT_SOS) {
        const i = buf.indexOf(0x1b, pos);
        if (i === -1) { emit(len); break; }
        if (i + 1 === len) { emit(i); break; }
        if (buf[i + 1] === 0x5c) { emit(i + 2); this.vtState = VT_GROUND; continue; }
        emit(buf[i + 1] === 0x1b ? i + 1 : i + 2); continue;
      }
      if (this.vtState !== VT_GROUND) {
        const i = findCtrl(buf, pos, this.vtState === VT_OTHER_OSC);
        if (i === -1) { emit(len); break; }
        if (buf[i] === 0x1b && i + 1 === len) { emit(i); break; }
        if (buf[i] === 0x1b && buf[i + 1] !== 0x5c) { emit(i); this.vtState = VT_GROUND; continue; }
        emit(buf[i] === 0x1b ? i + 2 : i + 1); this.vtState = VT_GROUND; continue;
      }
      if (this.drop) { let cont: boolean; [pos, cont] = this.scanOsc(buf, pos, onTok); if (!cont) break; continue; }
      if (buf[pos] !== 0x1b) { const esc = buf.indexOf(0x1b, pos); emit(esc === -1 ? len : esc); continue; }
      if (len - pos < 2) break;
      const b1 = buf[pos + 1];
      if (b1 === 0x5d) {
        const lim = Math.min(len - pos, HDR.length);
        if (!HDR.subarray(0, lim).every((x, j) => buf[pos + j] === x)) { emit(pos + 2); if (this.vtStrings) this.vtState = VT_OTHER_OSC; continue; }
        if (len - pos < HDR.length) break;
        let cont: boolean; [pos, cont] = this.scanOsc(buf, pos, onTok); if (!cont) break; continue;
      }
      if (this.vtStrings && (b1 === 0x50 || b1 === 0x5f || b1 === 0x5e || b1 === 0x58)) { emit(pos + 2); this.vtState = b1 === 0x58 ? VT_SOS : VT_ST_STRING; continue; }
      if (this.detectDa1 && b1 === 0x5b) {
        if (len - pos < 3) break;
        if (buf[pos + 2] === 0x3f) {
          let i = pos + 3;
          while (i < len && i - pos < 64 && ((buf[i] >= 0x30 && buf[i] <= 0x39) || buf[i] === 0x3b)) i++;
          if (i < len) {
            if (buf[i] === 0x63) { pos = i + 1; onTok({ kind: "da1" }); continue; }
            emit(buf[i] === 0x1b ? i : i + 1); continue;
          }
          if (len - pos < 64) break;
        }
        emit(pos + 2); continue;
      }
      emit(b1 === 0x1b ? pos + 1 : pos + 2);
    }
    this.buf = pos < len ? buf.slice(pos) : EMPTY;
  }

  flush(): Uint8Array {
    const out = (this.drop || (this.buf.length >= HDR.length && HDR.every((b, i) => this.buf[i] === b))) ? EMPTY : this.buf;
    this.buf = EMPTY; this.drop = false; this.vtState = VT_GROUND;
    return out;
  }
}

export function unwrapFrame(input: Uint8Array | string): Frame | null {
  const sc = new Scanner({ detectDa1: false, vtStrings: true }), chunks: Uint8Array[] = [];
  let open: { id: string; cols?: number; rows?: number } | null = null, done = false, bad = false;
  sc.scanEach(input, (t) => {
    if (bad) return;
    if (t.kind === "passthrough" && open && !done) chunks.push(t.data);
    else if (t.kind === "msg" && t.msg.cmd === "begin" && !open && !done && t.msg.params.id !== "0") {
      open = { id: t.msg.params.id, cols: t.msg.params.c ? Number(t.msg.params.c) : undefined, rows: t.msg.params.r ? Number(t.msg.params.r) : undefined };
    } else if (t.kind === "msg" && t.msg.cmd === "end" && open && !done && (t.msg.params.id === undefined || t.msg.params.id === open.id)) done = true;
    else bad = true;
  });
  if (bad || !open || !done || sc.flush().length > 0) return null;
  const payload = concatChunks(chunks);
  return { ...open, payload, payloadText: dec.decode(payload) };
}

export class Session {
  private scanner = new Scanner({ detectDa1: true, vtStrings: false });
  private textDec = new TextDecoder();
  private touchSeq = new Map<string, number>();
  private nextTouch = 0;
  private reconciling = false;
  private announced = new Set<string>();
  supported: boolean | null = null;
  capabilities: Capabilities | null = null;
  token: string | null = null;
  lease: Lease = "legacy";
  synced = false;
  pendingGen: bigint | null = null;
  viewports = new Map<string, Viewport>();
  inputSource = "0";

  private delVp(id: string): void { this.viewports.delete(id); this.touchSeq.delete(id); if (this.inputSource === id) this.inputSource = "0"; }
  private clearVps(): void { this.viewports.clear(); this.touchSeq.clear(); this.inputSource = "0"; }

  probe(): string {
    this.supported = null; this.capabilities = null; this.token = null; this.lease = "legacy"; this.inputSource = "0";
    this.synced = false; this.pendingGen = null; this.reconciling = false; this.announced.clear();
    this.scanner.detectDa1 = true;
    return PROBE_SEQ;
  }

  enter(opts: { gen?: bigint | number } = {}): string {
    if (this.supported !== true || !this.token || !this.capabilities) return "";
    const gen = opts.gen !== undefined ? BigInt(opts.gen) : null;
    this.lease = "active"; this.inputSource = "0"; this.synced = false;
    this.pendingGen = gen; this.reconciling = true; this.announced.clear(); this.scanner.detectDa1 = false;
    return encode("enter", {
      tok: this.token, v: this.capabilities.version,
      rev: this.capabilities.version === 0 ? this.capabilities.revision : undefined, gen: gen ?? undefined,
    });
  }

  leave(): string {
    if (this.supported !== true || this.lease === "legacy" || !this.token) return "";
    const tok = this.token;
    this.lease = "legacy"; this.token = null; this.clearVps(); this.synced = false; this.pendingGen = null; this.reconciling = false; this.announced.clear();
    return encode("leave", { tok });
  }

  frame(id: string, payload: string, opts: { cols?: number; rows?: number } = {}): string {
    return this.supported === true ? wrapFrame(id, payload, opts) : payload;
  }

  canonicalViewport(): Viewport | null {
    let best: Viewport | null = null, bestSeq = -1;
    for (const vp of this.viewports.values()) if (vp.vis) {
      if (vp.focus) return vp;
      const seq = this.touchSeq.get(vp.id) ?? 0;
      if (seq > bestSeq) { bestSeq = seq; best = vp; }
    }
    return best;
  }

  feed(chunk: Uint8Array | string): FeedResult {
    const ptChunks: Uint8Array[] = [], messages: Message[] = [];
    let da1 = false;
    this.scanner.scanEach(chunk, (tok) => {
      if (tok.kind === "passthrough") ptChunks.push(tok.data);
      else if (tok.kind === "da1") { da1 = true; this.scanner.detectDa1 = false; if (this.supported === null) this.supported = false; }
      else { messages.push(tok.msg); this.apply(tok.msg); }
    });
    const passthrough = concatChunks(ptChunks);
    return { passthrough, passthroughText: this.textDec.decode(passthrough, { stream: true }), messages, da1 };
  }

  flush(): Uint8Array { return this.scanner.flush(); }

  private apply(m: Message): void {
    const p = m.params;
    if (m.cmd === "cap") {
      if (this.supported !== null || this.lease !== "legacy") return;
      const version = Number(p.v), revision = p.rev ? Number(p.rev) : 0;
      this.capabilities = { version, revision, token: p.tok, maxFrameBytes: p.max_frame ? Number(p.max_frame) : DEFAULT_MAX_FRAME_BYTES, features: p.feat ? p.feat.split(",") : [] };
      this.supported = version === 0 && revision === 2;
      this.token = this.supported ? p.tok : null;
    } else if (m.cmd === "vp") {
      const prev = this.viewports.get(p.id);
      if (!prev && (!p.c || !p.r)) return;
      const prevVis = prev?.vis ?? true;
      const vp: Viewport = prev ?? { id: p.id, cols: Number(p.c), rows: Number(p.r), vis: true, focus: false, img: false };
      if (p.c && p.r) { vp.cols = Number(p.c); vp.rows = Number(p.r); }
      if (p.px !== undefined) vp.px = p.px;
      if (p.vis !== undefined) vp.vis = p.vis === "1";
      if (p.theme !== undefined) vp.theme = p.theme as Theme;
      if (p.img !== undefined) vp.img = p.img === "1";
      if (p.focus !== undefined) { if (p.focus === "1") for (const o of this.viewports.values()) o.focus = false; vp.focus = p.focus === "1"; }
      if (!prev) this.viewports.set(p.id, vp);
      this.touchSeq.set(p.id, ++this.nextTouch);
      if (this.reconciling) this.announced.add(p.id);
      if (prevVis && !vp.vis && this.inputSource === p.id) this.inputSource = "0";
    } else if (m.cmd === "rm") {
      if (p.id === undefined) this.clearVps(); else this.delVp(p.id);
    } else if (m.cmd === "sync") {
      if (this.reconciling) {
        const gen = p.gen !== undefined ? BigInt(p.gen) : null;
        if (this.pendingGen !== null && gen !== this.pendingGen) { this.announced.clear(); return; }
        for (const id of [...this.viewports.keys()]) if (!this.announced.has(id)) this.delVp(id);
        this.reconciling = false; this.pendingGen = null; this.announced.clear();
      }
      this.synced = true;
    } else if (m.cmd === "in") this.inputSource = p.id;
  }
}
