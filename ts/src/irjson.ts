// The IR's JSON form (docs/ir.md), read and written with ints held exactly.

import type { Node, Type } from "./ir.ts";

const types = new Set<string>(["Null", "Bool", "Number", "String", "Array", "Object", "Comment"]);

// toJSON writes n as docs/ir.md's JSON: empty lists, an empty tag and absent
// members are left out; a String always has "string" and a Bool "bool".
export function toJSON(n: Node | undefined, indent = ""): string {
  if (n === undefined) return "null";
  const parts: string[] = [];
  parts.push(`"type":${JSON.stringify(n.type)}`);
  if (n.fields && n.fields.length) parts.push(`"fields":[${n.fields.map((f) => toJSON(f)).join(",")}]`);
  if (n.values && n.values.length) parts.push(`"values":[${n.values.map((v) => toJSON(v)).join(",")}]`);
  if (n.tag) parts.push(`"tag":${JSON.stringify(n.tag)}`);
  if (n.lines && n.lines.length) parts.push(`"lines":${JSON.stringify(n.lines)}`);
  if (n.comment) parts.push(`"comment":${toJSON(n.comment)}`);
  if (n.number) parts.push(`"number":${JSON.stringify(n.number)}`);
  if (n.float !== undefined) parts.push(`"float":${floatJSON(n.float)}`);
  if (n.int !== undefined) parts.push(`"int":${n.int.toString()}`);
  if (n.type === "String") parts.push(`"string":${JSON.stringify(n.string ?? "")}`);
  if (n.type === "Bool") parts.push(`"bool":${n.bool ? "true" : "false"}`);
  void indent;
  return `{${parts.join(",")}}`;
}

function floatJSON(f: number): string {
  if (Object.is(f, -0)) return "-0";
  return JSON.stringify(f);
}

// ---- reading ----

type JValue = null | boolean | string | JNumber | JValue[] | { [k: string]: JValue };

interface JNumber {
  num: string;
}

class JSONReader {
  i = 0;
  s: string;
  constructor(s: string) {
    this.s = s;
  }
  ws() {
    while (this.i < this.s.length && " \t\r\n".includes(this.s[this.i])) this.i++;
  }
  fail(msg: string): never {
    throw new Error(`json: ${msg} at offset ${this.i}`);
  }
  value(): JValue {
    this.ws();
    const c = this.s[this.i];
    if (c === "{") {
      this.i++;
      const o: { [k: string]: JValue } = {};
      this.ws();
      if (this.s[this.i] === "}") {
        this.i++;
        return o;
      }
      for (;;) {
        this.ws();
        if (this.s[this.i] !== '"') this.fail("want a key");
        const k = this.str();
        this.ws();
        if (this.s[this.i] !== ":") this.fail("want ':'");
        this.i++;
        o[k] = this.value();
        this.ws();
        if (this.s[this.i] === ",") {
          this.i++;
          continue;
        }
        if (this.s[this.i] === "}") {
          this.i++;
          return o;
        }
        this.fail("want ',' or '}'");
      }
    }
    if (c === "[") {
      this.i++;
      const a: JValue[] = [];
      this.ws();
      if (this.s[this.i] === "]") {
        this.i++;
        return a;
      }
      for (;;) {
        a.push(this.value());
        this.ws();
        if (this.s[this.i] === ",") {
          this.i++;
          continue;
        }
        if (this.s[this.i] === "]") {
          this.i++;
          return a;
        }
        this.fail("want ',' or ']'");
      }
    }
    if (c === '"') return this.str();
    if (this.s.startsWith("true", this.i)) {
      this.i += 4;
      return true;
    }
    if (this.s.startsWith("false", this.i)) {
      this.i += 5;
      return false;
    }
    if (this.s.startsWith("null", this.i)) {
      this.i += 4;
      return null;
    }
    const m = /^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][-+]?[0-9]+)?/.exec(this.s.slice(this.i));
    if (!m) this.fail("unexpected character");
    this.i += m[0].length;
    return { num: m[0] };
  }
  str(): string {
    const start = this.i;
    this.i++;
    while (this.i < this.s.length) {
      const c = this.s[this.i];
      if (c === "\\") {
        this.i += 2;
        continue;
      }
      if (c === '"') {
        this.i++;
        return JSON.parse(this.s.slice(start, this.i)) as string;
      }
      this.i++;
    }
    this.fail("unterminated string");
  }
}

function isNum(v: JValue): v is JNumber {
  return typeof v === "object" && v !== null && !Array.isArray(v) && typeof (v as JNumber).num === "string" && Object.keys(v).length === 1;
}

function toNode(v: JValue): Node {
  if (typeof v !== "object" || v === null || Array.isArray(v) || isNum(v)) {
    throw new Error("json: an IR node is an object");
  }
  const t = v.type;
  if (typeof t !== "string" || !types.has(t)) throw new Error(`json: bad type ${JSON.stringify(t)}`);
  const n: Node = { type: t as Type };
  for (const [k, x] of Object.entries(v)) {
    switch (k) {
      case "type":
        break;
      case "fields":
      case "values":
        if (!Array.isArray(x)) throw new Error(`json: ${k} is a list`);
        n[k] = x.map(toNode);
        break;
      case "tag":
      case "string":
      case "number":
        if (typeof x !== "string") throw new Error(`json: ${k} is a string`);
        n[k] = x;
        break;
      case "bool":
        if (typeof x !== "boolean") throw new Error("json: bool is a bool");
        n.bool = x;
        break;
      case "int":
        if (!isNum(x) || !/^-?[0-9]+$/.test(x.num)) throw new Error("json: int is an integer");
        n.int = BigInt(x.num);
        break;
      case "float":
        if (!isNum(x)) throw new Error("json: float is a number");
        n.float = Number(x.num);
        break;
      case "lines":
        if (!Array.isArray(x) || !x.every((l) => typeof l === "string")) throw new Error("json: lines are strings");
        n.lines = x as string[];
        break;
      case "comment":
        n.comment = toNode(x);
        break;
      default:
        throw new Error(`json: unknown member ${k}`);
    }
  }
  if (n.type === "Object" && (n.fields?.length ?? 0) !== (n.values?.length ?? 0)) {
    throw new Error("json: an object has one value per field");
  }
  // A field is a string, an int or a merge key (Null), and an object's are all
  // strings and merge keys or all ints; a merge key takes a string, as the
  // parser holds it to.
  if (n.type === "Object") {
    let kind: string | undefined;
    for (const f of n.fields ?? []) {
      const k = f.type === "Null" ? "String" : f.type;
      if (k !== "String" && k !== "Number") throw new Error(`json: invalid field type ${f.type}`);
      if (kind === undefined) kind = k;
      else if (kind !== k) throw new Error(`json: mixed field types ${kind} and ${f.type}`);
    }
    (n.fields ?? []).forEach((f, i) => {
      let v: Node | undefined = n.values![i];
      while (v && v.type === "Comment") v = v.values?.[0];
      if (f.type === "Null" && (!v || v.type !== "String")) {
        throw new Error(`json: a merge key takes a string, got ${v ? v.type : "a comment"}`);
      }
    });
  }
  if (n.type === "String" && n.string === undefined) n.string = "";
  if (n.type === "Bool" && n.bool === undefined) n.bool = false;
  return n;
}

// fromJSON reads docs/ir.md's JSON form.
export function fromJSON(s: string): Node {
  const r = new JSONReader(s);
  const v = r.value();
  r.ws();
  if (r.i !== s.length) r.fail("trailing data");
  return toNode(v);
}
