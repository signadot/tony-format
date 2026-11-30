// !lt, !le, !gt and !ge (go-tony/mergeop/compare.go): the ordered comparisons
// of a number or an RFC 3339 time. The node matched is the left side and the
// operand the right: a number or time literal, or a !get-path naming one. The
// tag argument is an optional scale on a number: doc OP scale * operand.
//
// Numbers compare by value and exactly, each side a rational: an integer as
// itself, a float as the exact value it holds, the scale from its decimal
// text. Times compare as instants, to the nanosecond. A node of another kind
// than the operand does not match; an operand which cannot be compared against
// is an error.

import { type Node } from "./ir.ts";
import { uncomment } from "./equal.ts";
import { TonyError } from "./errors.ts";
import { splitChild } from "./ops.ts";
import { pathOperand, fetchPath, operandType } from "./getpath.ts";

// A rational n/d, d > 0.
interface Rat {
  n: bigint;
  d: bigint;
}

type Ordered = { time: false; num: Rat } | { time: true; at: bigint };

const holds: Record<string, (c: number) => boolean> = {
  lt: (c) => c < 0,
  le: (c) => c <= 0,
  gt: (c) => c > 0,
  ge: (c) => c >= 0,
};

export function isCompare(op: string): boolean {
  return Object.prototype.hasOwnProperty.call(holds, op);
}

// compare answers whether doc OP operand holds. root is the document, which a
// !get-path(root) operand walks from.
export function compare(op: string, args: string[], child: Node, doc: Node, root: Node | undefined): boolean {
  let scale: Rat | undefined;
  if (args.length === 1) {
    scale = parseRat(args[0]);
    if (!scale) throw new TonyError(`${op}(${args[0]}): the scale is not a number`);
  } else if (args.length > 1) {
    throw new TonyError(`${op} op takes at most 1 arg (a scale), got [${args.join(" ")}]`);
  }
  const c = uncomment(child);
  if (!c) throw new TonyError(`${op} op expects a number or a get-path as its operand, got nothing`);
  const s = splitChild(c);
  let operand: Ordered;
  if (s.op === "") {
    const lit = orderedOf(c);
    if (typeof lit === "string") throw new TonyError(`${op} op expects a number, a time or a get-path as its operand: ${lit}`);
    if (lit.time && scale) throw new TonyError(`${op}(${args[0]}): a time has no scale`);
    operand = lit;
  } else if (s.op === "get-path") {
    let val: Node;
    let path: string;
    try {
      const g = pathOperand("get-path", s.child!, s.args);
      path = g.path;
      val = fetchPath(g, doc, root);
    } catch (e) {
      throw new TonyError(`${op}: ${(e as Error).message}`);
    }
    const got = orderedOf(uncomment(val));
    if (typeof got === "string") throw new TonyError(`${op}: get-path ${path} names ${got}`);
    if (got.time && scale) throw new TonyError(`${op}: get-path ${path} names a time, which has no scale`);
    operand = got;
  } else {
    throw new TonyError(`${op} op expects a number or a get-path as its operand, got !${s.op}`);
  }
  if (scale && !operand.time) operand = { time: false, num: { n: operand.num.n * scale.n, d: operand.num.d * scale.d } };
  const left = orderedOf(doc);
  if (typeof left === "string" || left.time !== operand.time) return false;
  if (left.time) return holds[op](sign(left.at - (operand as { at: bigint }).at));
  const r = (operand as { num: Rat }).num;
  return holds[op](sign(left.num.n * r.d - r.n * left.num.d));
}

function sign(x: bigint): number {
  return x < 0n ? -1 : x > 0n ? 1 : 0;
}

// orderedOf answers a node's value as a number or an instant, or why it is
// neither.
function orderedOf(n: Node | undefined): Ordered | string {
  if (n && n.type === "String") {
    const at = parseTime(n.string!);
    if (at === undefined) return `a string which is not an RFC 3339 time: ${JSON.stringify(n.string)}`;
    return { time: true, at };
  }
  const r = n && n.type === "Number" ? numberRat(n) : undefined;
  if (r) return { time: false, num: r };
  return `${operandType(n)}, not a number or a time`;
}

function numberRat(n: Node): Rat | undefined {
  if (n.int !== undefined) return { n: n.int, d: 1n };
  if (n.float !== undefined) return floatRat(n.float);
  if (n.number !== undefined) return decimalRat(n.number);
  return undefined;
}

// floatRat answers the exact value a float64 holds; NaN and the infinities hold
// none.
function floatRat(f: number): Rat | undefined {
  if (!Number.isFinite(f)) return undefined;
  const v = new DataView(new ArrayBuffer(8));
  v.setFloat64(0, f);
  const bits = v.getBigUint64(0);
  const neg = bits >> 63n === 1n;
  const exp = Number((bits >> 52n) & 0x7ffn);
  let mant = bits & 0xfffffffffffffn;
  let e: number;
  if (exp === 0) {
    e = -1074;
  } else {
    mant |= 1n << 52n;
    e = exp - 1075;
  }
  if (neg) mant = -mant;
  return e >= 0 ? { n: mant << BigInt(e), d: 1n } : { n: mant, d: 1n << BigInt(-e) };
}

// decimalRat reads decimal text, with an optional fraction and exponent.
function decimalRat(s: string): Rat | undefined {
  const m = /^([+-]?)([0-9]*)(?:\.([0-9]*))?(?:[eE]([+-]?[0-9]+))?$/.exec(s);
  if (!m || (m[2] === "" && (m[3] ?? "") === "")) return undefined;
  const frac = m[3] ?? "";
  let n = BigInt((m[2] || "0") + frac);
  let d = 10n ** BigInt(frac.length);
  const e = m[4] ? Number(m[4]) : 0;
  if (e >= 0) n *= 10n ** BigInt(e);
  else d *= 10n ** BigInt(-e);
  return { n: m[1] === "-" ? -n : n, d };
}

// parseRat reads a scale: decimal text, or a fraction a/b of integers.
function parseRat(s: string): Rat | undefined {
  const f = /^([+-]?[0-9]+)\/([0-9]+)$/.exec(s);
  if (f) {
    const d = BigInt(f[2]);
    return d === 0n ? undefined : { n: BigInt(f[1]), d };
  }
  return decimalRat(s);
}

// parseTime reads an RFC 3339 time as go-tony's time.Parse(time.RFC3339, ...)
// does, answering the instant in nanoseconds since the epoch. The fraction of a
// second may follow ',' as well as '.', and digits past the ninth are dropped.
function parseTime(s: string): bigint | undefined {
  const m = /^([0-9]{4})-([0-9]{2})-([0-9]{2})T([0-9]{2}):([0-9]{2}):([0-9]{2})(?:[.,]([0-9]+))?(?:Z|([+-])([0-9]{2}):([0-9]{2}))$/.exec(s);
  if (!m) return undefined;
  const [y, mo, d, h, mi, se] = m.slice(1, 7).map(Number);
  if (mo < 1 || mo > 12 || d < 1 || d > daysIn(y, mo) || h > 23 || mi > 59 || se > 59) return undefined;
  let off = 0;
  if (m[8]) {
    const oh = Number(m[9]),
      om = Number(m[10]);
    if (oh > 24 || om > 60) return undefined;
    off = (oh * 60 + om) * 60 * (m[8] === "-" ? -1 : 1);
  }
  const nanos = BigInt(((m[7] ?? "") + "000000000").slice(0, 9));
  const secs = BigInt(daysFromCivil(y, mo, d)) * 86400n + BigInt(h * 3600 + mi * 60 + se - off);
  return secs * 1000000000n + nanos;
}

function daysIn(y: number, m: number): number {
  if (m === 2) return (y % 4 === 0 && y % 100 !== 0) || y % 400 === 0 ? 29 : 28;
  return [4, 6, 9, 11].includes(m) ? 30 : 31;
}

// daysFromCivil counts days from 1970-01-01 to y-m-d in the proleptic Gregorian
// calendar.
function daysFromCivil(y: number, m: number, d: number): number {
  y -= m <= 2 ? 1 : 0;
  const era = Math.floor(y / 400);
  const yoe = y - era * 400;
  const doy = Math.floor((153 * (m + (m > 2 ? -3 : 9)) + 2) / 5) + d - 1;
  const doe = yoe * 365 + Math.floor(yoe / 4) - Math.floor(yoe / 100) + doy;
  return era * 146097 + doe - 719468;
}
