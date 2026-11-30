// !json-patch (go-tony/mergeop/jsonpatch.go): an RFC 6902 patch applied to the
// document's JSON. go-tony writes the node and the operand as JSON, applies the
// operations with github.com/evanphx/json-patch v0.5.2, and reads the JSON it
// answers as Tony. This follows that library rather than the RFC where the two
// part: a replace of an object key the document lacks adds it, a negative array
// index counts from the end in add and remove, an index may have leading zeros,
// and test compares scalars by their JSON text and an object or array member by
// member. Tags and comments do not survive JSON, so the answer has none.
//
// Where the library panics -- an add into a null document, a test with no value
// of a key the document lacks -- this refuses with an error.

import { type Node } from "./ir.ts";
import { TonyError } from "./errors.ts";
import { parse } from "./parse.ts";

// A JSON value as go-tony's encoding/json writes it: a number is kept as the
// text Go writes for it, and an object's members in a Map.
type JV = null | boolean | string | GoNum | JV[] | Map<string, JV>;

class GoNum {
  readonly text: string;
  constructor(text: string) {
    this.text = text;
  }
}

function fail(msg: string): never {
  throw new TonyError(msg);
}

// toJV is expand.ToAny: an object's merge keys are dropped and an int key is
// the empty string, a number neither int nor float is its text as a string.
function toJV(n: Node): JV {
  switch (n.type) {
    case "Object": {
      const m = new Map<string, JV>();
      n.fields!.forEach((k, i) => {
        if (k.type === "Null") return;
        m.set(k.type === "String" ? k.string! : "", toJV(n.values![i]));
      });
      return m;
    }
    case "Array":
      return n.values!.map(toJV);
    case "String":
      return n.string!;
    case "Number":
      if (n.int !== undefined) return new GoNum(n.int.toString());
      if (n.float !== undefined) return new GoNum(goFloat(n.float));
      return n.number ?? "";
    case "Bool":
      return !!n.bool;
    case "Null":
      return null;
    case "Comment":
      return n.values?.length ? toJV(n.values[0]) : null;
  }
}

// goFloat writes a float as encoding/json does.
function goFloat(f: number): string {
  if (!Number.isFinite(f)) fail(`json: unsupported value: ${f}`);
  if (Object.is(f, -0)) return "-0";
  return String(f);
}

// canon writes a value as encoding/json does, an object's keys in byte order.
function canon(v: JV): string {
  if (v === null) return "null";
  if (typeof v === "boolean") return v ? "true" : "false";
  if (typeof v === "string") return JSON.stringify(v);
  if (v instanceof GoNum) return v.text;
  if (Array.isArray(v)) return "[" + v.map(canon).join(",") + "]";
  return "{" + [...v.keys()].sort(byteOrder).map((k) => JSON.stringify(k) + ":" + canon(v.get(k)!)).join(",") + "}";
}

function byteOrder(a: string, b: string): number {
  const x = Array.from(a),
    y = Array.from(b);
  for (let i = 0; i < x.length && i < y.length; i++) {
    const c = x[i].codePointAt(0)! - y[i].codePointAt(0)!;
    if (c) return c;
  }
  return x.length - y.length;
}

function goKind(v: JV): string {
  if (v === null) return "null";
  if (typeof v === "boolean") return "bool";
  if (typeof v === "string") return "string";
  if (v instanceof GoNum) return "number";
  return Array.isArray(v) ? "array" : "object";
}

// Lazy is the library's lazyNode: raw JSON, read as an object or an array when
// an operation reaches into it. raw undefined is a nil RawMessage.
class Lazy {
  which: "raw" | "doc" | "ary" = "raw";
  doc = new Map<string, Lazy | null>();
  ary: (Lazy | null)[] = [];
  // nilMap: the document was null, and read as an object it has no map to add to.
  nilMap = false;
  raw: JV | undefined;
  constructor(raw: JV | undefined) {
    this.raw = raw;
  }
}

// A member written null reads as a nil node, as encoding/json reads a null into
// a pointer.
const member = (v: JV): Lazy | null => (v === null ? null : new Lazy(v));

function unmarshalDoc(n: Lazy, v: JV): void {
  if (v === null) {
    n.doc = new Map();
    n.nilMap = true;
  } else if (v instanceof Map) {
    n.doc = new Map([...v].map(([k, m]) => [k, member(m)]));
    n.nilMap = false;
  } else {
    fail(`json: cannot unmarshal ${goKind(v)} into Go value of type jsonpatch.partialDoc`);
  }
  n.which = "doc";
}

function unmarshalAry(n: Lazy, v: JV): void {
  if (v === null) n.ary = [];
  else if (Array.isArray(v)) n.ary = v.map(member);
  else fail(`json: cannot unmarshal ${goKind(v)} into Go value of type jsonpatch.partialArray`);
  n.which = "ary";
}

function intoDoc(n: Lazy): void {
  if (n.which === "doc") return;
  if (n.raw === undefined) fail("invalid state detected");
  unmarshalDoc(n, n.raw);
}

function intoAry(n: Lazy): void {
  if (n.which === "ary") return;
  if (n.raw === undefined) fail("invalid state detected");
  unmarshalAry(n, n.raw);
}

function attempt(f: () => void): boolean {
  try {
    f();
    return true;
  } catch (e) {
    if (e instanceof TonyError) return false;
    throw e;
  }
}

const tryDoc = (n: Lazy) => n.raw !== undefined && attempt(() => unmarshalDoc(n, n.raw!));
const tryAry = (n: Lazy) => n.raw !== undefined && attempt(() => unmarshalAry(n, n.raw!));

function marshal(n: Lazy | null): string {
  if (n === null) return "null";
  switch (n.which) {
    case "raw":
      return n.raw === undefined ? "null" : canon(n.raw);
    case "doc":
      if (n.nilMap && n.doc.size === 0) return "null";
      return "{" + [...n.doc.keys()].sort(byteOrder).map((k) => JSON.stringify(k) + ":" + marshal(n.doc.get(k)!)).join(",") + "}";
    case "ary":
      return "[" + n.ary.map(marshal).join(",") + "]";
  }
}

// jv answers what a node marshals to, as a value.
function jv(n: Lazy | null): JV {
  if (n === null) return null;
  switch (n.which) {
    case "raw":
      return n.raw === undefined ? null : n.raw;
    case "doc":
      if (n.nilMap && n.doc.size === 0) return null;
      return new Map([...n.doc].map(([k, m]) => [k, jv(m)]));
    case "ary":
      return n.ary.map(jv);
  }
}

function equal(n: Lazy, o: Lazy): boolean {
  if (n.which === "raw" && !tryDoc(n) && !tryAry(n)) {
    if (o.which !== "raw") return false;
    const a = n.raw === undefined ? undefined : canon(n.raw);
    const b = o.raw === undefined ? undefined : canon(o.raw);
    return a === b;
  }
  if (n.which === "doc") {
    if (o.which === "raw" && !tryDoc(o)) return false;
    if (o.which !== "doc") return false;
    if (n.doc.size !== o.doc.size) return false;
    for (const [k, v] of n.doc) {
      if (!o.doc.has(k)) return false;
      const ov = o.doc.get(k)!;
      if ((v === null) !== (ov === null)) return false;
      if (v === null || ov === null) continue;
      if (!equal(v, ov)) return false;
    }
    return true;
  }
  if (o.which !== "ary" && !tryAry(o)) return false;
  if (n.ary.length !== o.ary.length) return false;
  return n.ary.every((v, i) => {
    const ov = o.ary[i];
    if (v === null) fail("json-patch: a null element cannot be compared");
    return ov !== null && equal(v, ov);
  });
}

// atoi is strconv.Atoi.
function atoi(key: string): number {
  if (!/^[+-]?[0-9]+$/.test(key)) fail(`strconv.Atoi: parsing ${JSON.stringify(key)}: invalid syntax`);
  const i = Number(key);
  if (!Number.isSafeInteger(i)) fail(`strconv.Atoi: parsing ${JSON.stringify(key)}: value out of range`);
  return i;
}

const invalidIndex = (i: number) => fail(`Unable to access invalid index: ${i}: invalid index referenced`);

// The library's containers: an object (doc) or an array (ary) node.
function get(c: Lazy, key: string): Lazy | null {
  if (c.which === "doc") return c.doc.get(key) ?? null;
  const i = atoi(key);
  if (i >= c.ary.length) invalidIndex(i);
  if (i < 0) fail(`json-patch: index ${i} is out of range`);
  return c.ary[i];
}

function set(c: Lazy, key: string, val: Lazy | null): void {
  if (c.which === "doc") {
    if (c.nilMap) fail("json-patch: the document is null, and has no member to set");
    c.doc.set(key, val);
    return;
  }
  const i = atoi(key);
  if (i < 0 || i >= c.ary.length) fail(`json-patch: index ${i} is out of range`);
  c.ary[i] = val;
}

function add(c: Lazy, key: string, val: Lazy | null): void {
  if (c.which === "doc") return set(c, key, val);
  if (key === "-") {
    c.ary.push(val);
    return;
  }
  let i: number;
  try {
    i = atoi(key);
  } catch (e) {
    fail(`value was not a proper array index: '${key}': ${(e as Error).message}`);
  }
  const size = c.ary.length + 1;
  if (i >= size) invalidIndex(i);
  if (i < 0) {
    if (i < -size) invalidIndex(i);
    i += size;
  }
  c.ary.splice(i, 0, val);
}

function remove(c: Lazy, key: string): void {
  if (c.which === "doc") {
    if (!c.doc.has(key)) fail(`Unable to remove nonexistent key: ${key}: missing value`);
    c.doc.delete(key);
    return;
  }
  let i = atoi(key);
  const n = c.ary.length;
  if (i >= n) invalidIndex(i);
  if (i < 0) {
    if (i < -n) invalidIndex(i);
    i += n;
  }
  c.ary.splice(i, 1);
}

// tryGet is get, answering undefined where the container refuses the key.
function tryGet(c: Lazy, key: string): Lazy | null | undefined {
  try {
    return get(c, key);
  } catch (e) {
    if (e instanceof TonyError) return undefined;
    throw e;
  }
}

const decodeKey = (k: string) => k.replace(/~1/g, "/").replace(/~0/g, "~");

// findObject answers the container a path's last segment is in, and that
// segment, or undefined where the path does not reach one.
function findObject(root: Lazy, path: string): [Lazy, string] | undefined {
  const split = path.split("/");
  if (split.length < 2) return undefined;
  let doc = root;
  for (const part of split.slice(1, -1)) {
    // A step the container refuses reaches nothing, as the library has it.
    const step = tryGet(doc, decodeKey(part));
    if (step === undefined || step === null) return undefined;
    const next: Lazy = step;
    if (next.raw === undefined) fail("json-patch: a member written null cannot be walked into");
    const ok = Array.isArray(next.raw) ? attempt(() => intoAry(next)) : attempt(() => intoDoc(next));
    if (!ok) return undefined;
    doc = next;
  }
  return [doc, decodeKey(split[split.length - 1])];
}

// An operation: its members, a member written null held as undefined.
type Op = Map<string, JV | undefined>;

function str(op: Op, name: string, what: string): string {
  const v = op.get(name);
  if (v === undefined) fail(`${what}: missing value`);
  if (typeof v !== "string") fail(`json: cannot unmarshal ${goKind(v)} into Go value of type string`);
  return v;
}

const kind = (op: Op) => {
  const v = op.get("op");
  return typeof v === "string" ? v : "unknown";
};

const value = (op: Op): Lazy | null => (op.has("value") ? new Lazy(op.get("value")) : null);

function applyOp(root: Lazy, op: Op): void {
  const k = kind(op);
  const where = (path: string, what: string) => findObject(root, path) ?? fail(what);
  switch (k) {
    case "add": {
      const path = op.has("path") && op.get("path") !== undefined ? str(op, "path", "") : fail("add operation failed to decode path: missing value");
      const [c, key] = where(path, `add operation does not apply: doc is missing path: ${JSON.stringify(path)}: missing value`);
      wrap(`error in add for path: '${path}'`, () => add(c, key, value(op)));
      return;
    }
    case "remove": {
      const path = op.has("path") && op.get("path") !== undefined ? str(op, "path", "") : fail("remove operation failed to decode path: missing value");
      const [c, key] = where(path, `remove operation does not apply: doc is missing path: ${JSON.stringify(path)}: missing value`);
      wrap(`error in remove for path: '${path}'`, () => remove(c, key));
      return;
    }
    case "replace": {
      const path = str(op, "path", "replace operation failed to decode path: operation missing path field");
      const [c, key] = where(path, `replace operation does not apply: doc is missing path: ${path}: missing value`);
      if (!attempt(() => get(c, key))) fail(`replace operation does not apply: doc is missing key: ${path}: missing value`);
      wrap(`error in remove for path: '${path}'`, () => set(c, key, value(op)));
      return;
    }
    case "move": {
      const from = str(op, "from", "move operation failed to decode from: operation, missing from field");
      const [fc, fkey] = where(from, `move operation does not apply: doc is missing from path: ${from}: missing value`);
      const val = wrap(`error in move for path: '${fkey}'`, () => get(fc, fkey));
      wrap(`error in move for path: '${fkey}'`, () => remove(fc, fkey));
      const path = str(op, "path", "move operation failed to decode path: operation missing path field");
      const [c, key] = where(path, `move operation does not apply: doc is missing destination path: ${path}: missing value`);
      wrap(`error in move for path: '${path}'`, () => add(c, key, val));
      return;
    }
    case "test": {
      const path = str(op, "path", "test operation failed to decode path: operation missing path field");
      const [c, key] = where(path, `test operation does not apply: is missing path: ${path}: missing value`);
      const val = wrap(`error in test for path: '${path}'`, () => get(c, key));
      const want = value(op);
      const failed = () => fail(`testing value ${path} failed: test failed`);
      if (val === null) {
        if (want === null) fail(`json-patch: test of ${path} has no value to compare with`);
        if (want.raw === undefined) return;
        failed();
      }
      if (want === null || !equal(val!, want)) failed();
      return;
    }
    case "copy": {
      const from = str(op, "from", "copy operation failed to decode from: operation, missing from field");
      const [fc, fkey] = where(from, `copy operation does not apply: doc is missing from path: ${from}: missing value`);
      const val = wrap(`error in copy for from: '${from}'`, () => get(fc, fkey));
      const path = op.has("path") && op.get("path") !== undefined ? str(op, "path", "") : fail("copy operation failed to decode path: missing value");
      const [c, key] = where(path, `copy operation does not apply: doc is missing destination path: ${path}: missing value`);
      const dup = val === null ? null : new Lazy(jv(val));
      wrap("error while adding value during copy", () => add(c, key, dup));
      return;
    }
  }
  fail(`Unexpected kind: ${k}`);
}

function wrap<T>(msg: string, f: () => T): T {
  try {
    return f();
  } catch (e) {
    if (e instanceof TonyError) fail(`${msg}: ${e.message}`);
    throw e;
  }
}

// jsonPatch applies the operations child holds to doc.
export function jsonPatch(doc: Node, child: Node, args: string[]): Node | undefined {
  if (args.length) fail(`json-patch op has no args, got [${args.join(" ")}]`);
  const ops = toJV(child);
  let list: Op[] = [];
  if (ops !== null) {
    if (!Array.isArray(ops)) fail(`json: cannot unmarshal ${goKind(ops)} into Go value of type jsonpatch.Patch`);
    list = ops.map((o) => {
      if (o === null) return new Map();
      if (!(o instanceof Map)) fail(`json: cannot unmarshal ${goKind(o)} into Go value of type jsonpatch.Operation`);
      return new Map([...o].map(([k, v]) => [k, v === null ? undefined : v]));
    });
  }
  const top = toJV(doc);
  const root = new Lazy(top);
  if (Array.isArray(top)) unmarshalAry(root, top);
  else unmarshalDoc(root, top);
  for (const op of list) applyOp(root, op);
  return parse(marshal(root));
}
