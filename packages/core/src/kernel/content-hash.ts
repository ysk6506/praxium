/**
 * The hash of a value that is stored or shared with another program: SHA-256 over the canonical binary encoding
 * (version 1) of the value, which is the encoding of the backend (`backend/internal/kernel/hash.go`, ADR-0006,
 * TD-0004). Equal values hash equal here and there, because the encoding says what every byte is: UTF-8 text with its
 * length in bytes, integers as 8 bytes, and map entries in the byte order of their keys, never the order of a
 * JavaScript string (UTF-16 code units). No Node crypto is used, so it also runs in a browser.
 *
 *   null 0x00 | false 0x01 | true 0x02 | integer 0x03 + 8 bytes (two's complement, big-endian)
 *   string 0x04 + byte length (8 bytes) + UTF-8 | list 0x05 + count (8 bytes) + items
 *   map 0x06 + count (8 bytes) + entries (key as a string, then the value) in ascending byte order of the key
 *
 * Numbers must be integers of 53 bits or fewer (a larger one is a `bigint` within the range of int64): a float has
 * no canonical form. `undefined`, text with a lone surrogate and a value of another kind are refused.
 */
import { InvalidValueError } from "./errors";

const TAG_NULL = 0x00;
const TAG_FALSE = 0x01;
const TAG_TRUE = 0x02;
const TAG_INTEGER = 0x03;
const TAG_STRING = 0x04;
const TAG_LIST = 0x05;
const TAG_MAP = 0x06;

const INT64_MIN = -(1n << 63n);
const INT64_MAX = (1n << 63n) - 1n;
const LONE_SURROGATE = /[\ud800-\udbff](?![\udc00-\udfff])|(?<![\ud800-\udbff])[\udc00-\udfff]/u;

class Bytes {
  private chunks: number[] = [];

  byte(b: number): void {
    this.chunks.push(b);
  }

  uint64(n: bigint): void {
    for (let shift = 56n; shift >= 0n; shift -= 8n) this.chunks.push(Number((n >> shift) & 0xffn));
  }

  raw(data: Uint8Array): void {
    for (const b of data) this.chunks.push(b);
  }

  done(): Uint8Array {
    return Uint8Array.from(this.chunks);
  }
}

function utf8(text: string): Uint8Array {
  if (LONE_SURROGATE.test(text)) throw new InvalidValueError("string is not valid UTF-8");
  return new TextEncoder().encode(text);
}

function putString(out: Bytes, text: string): void {
  const data = utf8(text);
  out.byte(TAG_STRING);
  out.uint64(BigInt(data.length));
  out.raw(data);
}

function putInteger(out: Bytes, n: bigint): void {
  if (n < INT64_MIN || n > INT64_MAX) {
    throw new InvalidValueError(`integer ${n} is outside the range of int64`);
  }
  out.byte(TAG_INTEGER);
  out.uint64(BigInt.asUintN(64, n));
}

function compareBytes(a: Uint8Array, b: Uint8Array): number {
  const n = Math.min(a.length, b.length);
  for (let i = 0; i < n; i++) {
    if (a[i] !== b[i]) return (a[i] as number) - (b[i] as number);
  }
  return a.length - b.length;
}

function putMap(out: Bytes, value: Record<string, unknown>): void {
  const entries = Object.keys(value).map((key) => ({ key, bytes: utf8(key) }));
  entries.sort((a, b) => compareBytes(a.bytes, b.bytes));
  out.byte(TAG_MAP);
  out.uint64(BigInt(entries.length));
  for (const { key } of entries) {
    putString(out, key);
    put(out, value[key]);
  }
}

function putList(out: Bytes, items: ArrayLike<unknown>): void {
  out.byte(TAG_LIST);
  out.uint64(BigInt(items.length));
  for (let i = 0; i < items.length; i++) put(out, items[i]);
}

function putObject(out: Bytes, value: object | null): void {
  if (value === null) {
    out.byte(TAG_NULL);
    return;
  }
  if (Array.isArray(value) || value instanceof Uint8Array) {
    putList(out, value);
    return;
  }
  const proto = Object.getPrototypeOf(value);
  if (proto !== Object.prototype && proto !== null) {
    throw new InvalidValueError("no canonical encoding for this kind of object");
  }
  putMap(out, value as Record<string, unknown>);
}

function putNumber(out: Bytes, value: number): void {
  if (!Number.isSafeInteger(value)) {
    throw new InvalidValueError("a number must be an integer of 53 bits or fewer");
  }
  putInteger(out, BigInt(value));
}

function put(out: Bytes, value: unknown): void {
  switch (typeof value) {
    case "boolean":
      out.byte(value ? TAG_TRUE : TAG_FALSE);
      return;
    case "string":
      putString(out, value);
      return;
    case "bigint":
      putInteger(out, value);
      return;
    case "number":
      putNumber(out, value);
      return;
    case "object":
      putObject(out, value);
      return;
    default:
      throw new InvalidValueError(`no canonical encoding for a value of type ${typeof value}`);
  }
}

/** The canonical encoding (version 1) of a value. */
export function encodeCanonical(value: unknown): Uint8Array {
  const out = new Bytes();
  put(out, value);
  return out.done();
}

const K = Uint32Array.from([
  0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
  0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
  0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
  0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
  0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
  0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
  0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
  0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2,
]);

function rotr(x: number, n: number): number {
  return (x >>> n) | (x << (32 - n));
}

function compress(h: Uint32Array, block: DataView, w: Uint32Array): void {
  for (let i = 0; i < 16; i++) w[i] = block.getUint32(i * 4);
  for (let i = 16; i < 64; i++) {
    const w15 = w[i - 15] as number;
    const w2 = w[i - 2] as number;
    const s0 = rotr(w15, 7) ^ rotr(w15, 18) ^ (w15 >>> 3);
    const s1 = rotr(w2, 17) ^ rotr(w2, 19) ^ (w2 >>> 10);
    w[i] = ((w[i - 16] as number) + s0 + (w[i - 7] as number) + s1) | 0;
  }
  let [a, b, c, d, e, f, g, hh] = h as unknown as number[] as [
    number,
    number,
    number,
    number,
    number,
    number,
    number,
    number,
  ];
  for (let i = 0; i < 64; i++) {
    const t1 =
      (hh +
        (rotr(e, 6) ^ rotr(e, 11) ^ rotr(e, 25)) +
        ((e & f) ^ (~e & g)) +
        (K[i] as number) +
        (w[i] as number)) |
      0;
    const t2 = ((rotr(a, 2) ^ rotr(a, 13) ^ rotr(a, 22)) + ((a & b) ^ (a & c) ^ (b & c))) | 0;
    hh = g;
    g = f;
    f = e;
    e = (d + t1) | 0;
    d = c;
    c = b;
    b = a;
    a = (t1 + t2) | 0;
  }
  const next = [a, b, c, d, e, f, g, hh];
  for (let i = 0; i < 8; i++) h[i] = ((h[i] as number) + (next[i] as number)) | 0;
}

/** The SHA-256 of bytes, as 64 lowercase hex characters. */
export function sha256Hex(data: Uint8Array): string {
  const h = Uint32Array.from([
    0x6a09e667, 0xbb67ae85, 0x3c6ef372, 0xa54ff53a, 0x510e527f, 0x9b05688c, 0x1f83d9ab, 0x5be0cd19,
  ]);
  const padded = new Uint8Array(Math.ceil((data.length + 9) / 64) * 64);
  padded.set(data);
  padded[data.length] = 0x80;
  const view = new DataView(padded.buffer);
  view.setUint32(padded.length - 8, Math.floor((data.length * 8) / 2 ** 32));
  view.setUint32(padded.length - 4, (data.length * 8) >>> 0);
  const w = new Uint32Array(64);
  for (let offset = 0; offset < padded.length; offset += 64) {
    compress(h, new DataView(padded.buffer, offset, 64), w);
  }
  return Array.from(h, (word) => (word >>> 0).toString(16).padStart(8, "0")).join("");
}

/** The hash of a value that is stored or shared with another program: SHA-256 of its canonical encoding. */
export function contentHash(value: unknown): string {
  return sha256Hex(encodeCanonical(value));
}
