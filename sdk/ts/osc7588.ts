/** Zero-dependency OSC 7588 (MVS Draft 0.2, v=0:rev=2) TypeScript SDK. */

export const PROBE_SEQ = "\x1b]7588;?;v=0:rev=2\x1b\\\x1b[c";
export const MAX_BODY_BYTES = 4096;
export const DEFAULT_MAX_FRAME_BYTES = 4194304;

const enc = new TextEncoder(), dec = new TextDecoder();
const HDR = enc.encode("\x1b]7588;"), EMPTY = new Uint8Array(0);
const RE_CMD = /^(\?|[a-z0-9_-]+)$/, RE_KEY = /^[a-z0-9_-]+$/, RE_VAL = /^[\x21-\x39\x3c-\x7e]+$/;
const RE_VPID = /^[A-Za-z0-9._-]{6,32}$/, RE_TOK = /^[A-Za-z0-9_-]{8,32}$/, RE_UINT = /^(0|[1-9][0-9]*)$/;
const U32_MAX = 4294967295n, U64_MAX = 18446744073709551615n;

export type Lease = "legacy" | "active";
export type Theme = "dark" | "light";
export interface Message { cmd: string; params: Record<string, string>; }
export interface Capabilities { version: number; revision: number; token: string; maxFrameBytes: number; features: string[]; }
export interface Viewport { id: string; cols: number; rows: number; px?: string; vis: boolean; focus: boolean; theme?: Theme; img: boolean; }
export interface Frame { id: string; cols?: number; rows?: number; payload: Uint8Array; payloadText: string; }
export type Token = { kind: "passthrough"; data: Uint8Array } | { kind: "msg"; msg: Message } | { kind: "da1" };
export interface FeedResult { passthrough: Uint8Array; passthroughText: string; messages: Message[]; da1: boolean; }

function parseUint(s: string | undefined, lo: bigint, hi: bigint): bigint | null {
  if (!s || !RE_UINT.test(s)) return null;
  const n = BigInt(s);
  return n >= lo && n <= hi ? n : null;
}

function validParam(cmd: string, k: string, v: string): boolean {
  switch (k) {
    case "v":
      if (cmd === "?") {
        const parts = v.split(",");
        return parts.length >= 1 && parts.length <= 8 && parts.every((x) => parseUint(x, 0n, U32_MAX) !== null);
      }
      return parseUint(v, 0n, U32_MAX) !== null;
    case "rev": return parseUint(v, 0n, U32_MAX) !== null;
    case "tok": return RE_TOK.test(v);
    case "max_frame": return parseUint(v, 1n, U32_MAX) !== null;
    case "feat": return v.split(",").every((t) => RE_KEY.test(t));
    case "gen": return parseUint(v, 0n, U64_MAX) !== null;
    case "id": return ((cmd === "in" || cmd === "begin") && v === "0") || RE_VPID.test(v);
    case "c": case "r": return parseUint(v, 1n, 4096n) !== null;
    case "px": {
      const x = v.indexOf("x");
      return x > 0 && parseUint(v.slice(0, x), 1n, U32_MAX) !== null && parseUint(v.slice(x + 1), 1n, U32_MAX) !== null;
    }
    case "vis": case "focus": case "img": case "redraw": return v === "0" || v === "1";
    case "theme": return v === "dark" || v === "light";
    default: return true;
  }
}

function validCmdParams(cmd: string, p: Record<string, string>): boolean {
  if (cmd === "cap") return "v" in p && "tok" in p && (p.v !== "0" || "rev" in p);
  if (cmd === "enter" || cmd === "leave") return "tok" in p;
  if (cmd === "vp" || cmd === "begin") return "id" in p && (("c" in p) === ("r" in p));
  if (cmd === "in") return "id" in p;
  return true;
}

function concatChunks(chunks: Uint8Array[]): Uint8Array {
  if (chunks.length === 0) return EMPTY;
  if (chunks.length === 1) return chunks[0];
  let total = 0;
  for (const c of chunks) total += c.length;
  const out = new Uint8Array(total);
  let off = 0;
  for (const c of chunks) { out.set(c, off); off += c.length; }
  return out;
}

export function encode(cmd: string, params: Record<string, string | number | bigint | boolean | undefined> = {}): string {
  if (!RE_CMD.test(cmd)) throw new Error(`OSC 7588: invalid command ${cmd}`);
  const checked: Record<string, string> = Object.create(null);
  const kvs: string[] = [];
  for (const [k, raw] of Object.entries(params)) {
    if (raw === undefined || raw === "") continue;
    const v = typeof raw === "boolean" ? (raw ? "1" : "0") : String(raw);
    if (!RE_KEY.test(k) || !RE_VAL.test(v) || k in checked || !validParam(cmd, k, v)) {
      throw new Error(`OSC 7588: invalid parameter ${k}=${v}`);
    }
    checked[k] = v;
    kvs.push(`${k}=${v}`);
  }
  if (!validCmdParams(cmd, checked)) throw new Error(`OSC 7588: invalid parameters for ${cmd}`);
  const body = kvs.length ? `${cmd};${kvs.join(":")}` : cmd;
  if (body.length > MAX_BODY_BYTES) throw new Error("OSC 7588: control body exceeds 4096 bytes");
  return `\x1b]7588;${body}\x1b\\`;
}

export function wrapFrame(id: string, payload: string, opts: { cols?: number; rows?: number } = {}): string {
  if (!RE_VPID.test(id)) throw new Error(`OSC 7588: invalid viewport id ${id}`);
  if ((opts.cols === undefined) !== (opts.rows === undefined)) throw new Error("OSC 7588: cols and rows must be paired");
  if (payload.includes("\x1b]7588;")) throw new Error("OSC 7588: frame payload contains OSC 7588 introducer");
  return encode("begin", { id, c: opts.cols, r: opts.rows }) + payload + encode("end");
}

export function parseBody(raw: Uint8Array): Message | null {
  if (raw.length === 0 || raw.length > MAX_BODY_BYTES) return null;
  for (let i = 0; i < raw.length; i++) if (raw[i] < 0x21 || raw[i] > 0x7e) return null;
  const s = dec.decode(raw), semi = s.indexOf(";");
  const cmd = semi === -1 ? s : s.slice(0, semi), rest = semi === -1 ? "" : s.slice(semi + 1);
  if (!RE_CMD.test(cmd) || (semi !== -1 && rest.length === 0)) return null;
  const params: Record<string, string> = Object.create(null);
  if (rest.length > 0) {
    for (const item of rest.split(":")) {
      const eq = item.indexOf("=");
      if (eq <= 0 || eq === item.length - 1) return null;
      const k = item.slice(0, eq), v = item.slice(eq + 1);
      if (!RE_KEY.test(k) || !RE_VAL.test(v) || k in params || !validParam(cmd, k, v)) return null;
      params[k] = v;
    }
  }
  return validCmdParams(cmd, params) ? { cmd, params } : null;
}

const VT_GROUND = 0, VT_OTHER_OSC = 1, VT_ST_STRING = 2;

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

  scan(chunk: Uint8Array | string): Token[] {
    const out: Token[] = [];
    this.scanEach(chunk, (t) => out.push(t));
    return out;
  }

  scanEach(chunk: Uint8Array | string, onTok: (t: Token) => void): void {
    const b = typeof chunk === "string" ? enc.encode(chunk) : chunk;
    const buf = this.buf.length === 0 ? b : (b.length === 0 ? this.buf : concatChunks([this.buf, b]));
    const len = buf.length;
    let pos = 0;
    const emit = (end: number) => { if (end > pos) onTok({ kind: "passthrough", data: buf.slice(pos, end) }); pos = end; };

    while (pos < len) {
      if (this.vtState !== VT_GROUND) {
        let i = pos;
        for (; i < len; i++) {
          const c = buf[i];
          if (c === 0x18 || c === 0x1a || c === 0x1b || (this.vtState === VT_OTHER_OSC && c === 0x07)) break;
        }
        if (i === len) { emit(len); break; }
        if (buf[i] === 0x1b) {
          if (i + 1 === len) { emit(i); break; }
          if (buf[i + 1] === 0x5c) { emit(i + 2); this.vtState = VT_GROUND; continue; }
          emit(buf[i + 1] === 0x1b ? i + 1 : i + 2);
          continue;
        }
        emit(i + 1); this.vtState = VT_GROUND; continue;
      }
      if (this.drop) {
        let i = pos;
        for (; i < len; i++) { const c = buf[i]; if (c === 0x07 || c === 0x18 || c === 0x1a || c === 0x1b) break; }
        if (i === len) { pos = len; break; }
        if (buf[i] === 0x1b) {
          if (i + 1 === len) { pos = i; break; }
          pos = buf[i + 1] === 0x5c ? i + 2 : i;
          this.drop = false; continue;
        }
        pos = i + 1; this.drop = false; continue;
      }
      if (buf[pos] !== 0x1b) {
        const esc = buf.indexOf(0x1b, pos);
        emit(esc === -1 ? len : esc); continue;
      }
      if (len - pos < 2) break;
      const b1 = buf[pos + 1];
      if (b1 === 0x5d) {
        const avail = len - pos, lim = Math.min(avail, HDR.length);
        let match = true;
        for (let j = 0; j < lim; j++) if (buf[pos + j] !== HDR[j]) { match = false; break; }
        if (!match) { emit(pos + 2); if (this.vtStrings) this.vtState = VT_OTHER_OSC; continue; }
        if (avail < HDR.length) break;
        const bodyStart = pos + HDR.length;
        let i = bodyStart;
        for (; i < len; i++) { const c = buf[i]; if (c === 0x07 || c === 0x18 || c === 0x1a || c === 0x1b) break; }
        if (i === len) {
          if (len - bodyStart > MAX_BODY_BYTES) { this.drop = true; pos = len; }
          break;
        }
        const bodyLen = i - bodyStart;
        if (buf[i] === 0x1b && i + 1 === len) {
          if (bodyLen > MAX_BODY_BYTES) { this.drop = true; pos = i; }
          break;
        }
        const isBel = buf[i] === 0x07, isSt = buf[i] === 0x1b && buf[i + 1] === 0x5c;
        const msg = (isBel || isSt) && bodyLen <= MAX_BODY_BYTES ? parseBody(buf.subarray(bodyStart, i)) : null;
        pos = isSt ? i + 2 : (buf[i] === 0x1b ? i : i + 1);
        if (msg) onTok({ kind: "msg", msg });
        continue;
      }
      if (this.vtStrings && (b1 === 0x50 || b1 === 0x5f || b1 === 0x5e || b1 === 0x58)) {
        emit(pos + 2); this.vtState = VT_ST_STRING; continue;
      }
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
    const osc = this.buf.length >= HDR.length && HDR.every((b, i) => this.buf[i] === b);
    const out = osc || this.drop ? EMPTY : this.buf;
    this.buf = EMPTY; this.drop = false; this.vtState = VT_GROUND;
    return out;
  }
}

export function unwrapFrame(input: Uint8Array | string): Frame | null {
  const sc = new Scanner({ detectDa1: false, vtStrings: true });
  let open: { id: string; cols?: number; rows?: number } | null = null, done = false, bad = false;
  const chunks: Uint8Array[] = [];
  sc.scanEach(input, (t) => {
    if (bad) return;
    if (t.kind === "passthrough") {
      if (open && !done) chunks.push(t.data); else bad = true;
    } else if (t.kind === "msg") {
      const m = t.msg;
      if (m.cmd === "begin" && !open && !done && m.params.id !== "0") {
        open = {
          id: m.params.id,
          cols: m.params.c !== undefined ? Number(m.params.c) : undefined,
          rows: m.params.r !== undefined ? Number(m.params.r) : undefined,
        };
      } else if (m.cmd === "end" && open && !done && (m.params.id === undefined || m.params.id === open.id)) {
        done = true;
      } else bad = true;
    } else bad = true;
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

  probe(): string {
    this.supported = null; this.capabilities = null; this.token = null;
    this.synced = false; this.pendingGen = null; this.reconciling = false; this.announced.clear();
    this.scanner.detectDa1 = true;
    return PROBE_SEQ;
  }

  enter(opts: { gen?: bigint | number } = {}): string {
    if (this.supported !== true || !this.token || !this.capabilities) return "";
    const gen = opts.gen !== undefined ? BigInt(opts.gen) : null;
    this.lease = "active"; this.inputSource = "0"; this.synced = false;
    this.pendingGen = gen; this.reconciling = true; this.announced.clear();
    this.scanner.detectDa1 = false;
    return encode("enter", {
      tok: this.token, v: this.capabilities.version,
      rev: this.capabilities.version === 0 ? this.capabilities.revision : undefined,
      gen: gen ?? undefined,
    });
  }

  leave(): string {
    if (this.supported !== true || this.lease === "legacy" || !this.token) return "";
    const tok = this.token;
    this.lease = "legacy"; this.viewports.clear(); this.touchSeq.clear();
    this.inputSource = "0"; this.synced = false; this.pendingGen = null;
    this.reconciling = false; this.announced.clear();
    return encode("leave", { tok });
  }

  frame(id: string, payload: string, opts: { cols?: number; rows?: number } = {}): string {
    return this.supported === true ? wrapFrame(id, payload, opts) : payload;
  }

  canonicalViewport(): Viewport | null {
    let bestVis: Viewport | null = null, bestSeq = -1;
    for (const vp of this.viewports.values()) {
      if (!vp.vis) continue;
      if (vp.focus) return vp;
      const seq = this.touchSeq.get(vp.id) ?? 0;
      if (seq > bestSeq) { bestSeq = seq; bestVis = vp; }
    }
    return bestVis;
  }

  feed(chunk: Uint8Array | string): FeedResult {
    const ptChunks: Uint8Array[] = [], messages: Message[] = [];
    let da1 = false;
    this.scanner.scanEach(chunk, (tok) => {
      if (tok.kind === "passthrough") ptChunks.push(tok.data);
      else if (tok.kind === "da1") {
        da1 = true; this.scanner.detectDa1 = false;
        if (this.supported === null) this.supported = false;
      } else { messages.push(tok.msg); this.apply(tok.msg); }
    });
    const passthrough = concatChunks(ptChunks);
    return { passthrough, passthroughText: this.textDec.decode(passthrough, { stream: true }), messages, da1 };
  }

  flush(): Uint8Array { return this.scanner.flush(); }

  private apply(m: Message): void {
    const p = m.params;
    if (m.cmd === "cap") {
      const version = Number(p.v), revision = p.rev !== undefined ? Number(p.rev) : 0;
      const maxFrameBytes = p.max_frame !== undefined ? Number(p.max_frame) : DEFAULT_MAX_FRAME_BYTES;
      const features = p.feat ? p.feat.split(",") : [];
      this.capabilities = { version, revision, token: p.tok, maxFrameBytes, features };
      this.supported = version === 0 && revision === 2;
      this.token = this.supported ? p.tok : null;
    } else if (m.cmd === "vp") {
      const prev = this.viewports.get(p.id);
      if (!prev && (p.c === undefined || p.r === undefined)) return;
      const prevVis = prev?.vis ?? true;
      const vp: Viewport = prev ?? { id: p.id, cols: Number(p.c), rows: Number(p.r), vis: true, focus: false, img: false };
      if (p.c !== undefined && p.r !== undefined) { vp.cols = Number(p.c); vp.rows = Number(p.r); }
      if (p.px !== undefined) vp.px = p.px;
      if (p.vis !== undefined) vp.vis = p.vis === "1";
      if (p.theme !== undefined) vp.theme = p.theme as Theme;
      if (p.img !== undefined) vp.img = p.img === "1";
      if (p.focus !== undefined) {
        const f = p.focus === "1";
        if (f) for (const o of this.viewports.values()) o.focus = false;
        vp.focus = f;
      }
      if (!prev) this.viewports.set(p.id, vp);
      this.touchSeq.set(p.id, ++this.nextTouch);
      if (this.reconciling) this.announced.add(p.id);
      if (prevVis && !vp.vis && this.inputSource === p.id) this.inputSource = "0";
    } else if (m.cmd === "rm") {
      if (p.id === undefined) {
        this.viewports.clear(); this.touchSeq.clear(); this.inputSource = "0";
      } else {
        this.viewports.delete(p.id); this.touchSeq.delete(p.id);
        if (this.inputSource === p.id) this.inputSource = "0";
      }
    } else if (m.cmd === "sync") {
      if (this.reconciling) {
        const gen = p.gen !== undefined ? BigInt(p.gen) : null;
        if (this.pendingGen !== null && gen !== this.pendingGen) {
          this.announced.clear();
          return;
        }
        for (const id of [...this.viewports.keys()]) {
          if (!this.announced.has(id)) {
            this.viewports.delete(id); this.touchSeq.delete(id);
            if (this.inputSource === id) this.inputSource = "0";
          }
        }
        this.reconciling = false; this.pendingGen = null; this.announced.clear();
      }
      this.synced = true;
    } else if (m.cmd === "in") {
      this.inputSource = p.id;
    }
  }
}
