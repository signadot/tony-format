// Kinded paths (docs/kpath.md): a path whose every step says the kind of node
// it steps into. `a.b` is a field, `[0]` and `[*]` a dense array's element,
// `{0}` and `{*}` a sparse array's, `(k)` and `(*)` a keyed array's, `..` any
// depth.

import { type Node, tagGet } from "./ir.ts";
import { uncomment } from "./equal.ts";
import { TonyError } from "./errors.ts";

export type Seg =
  | { kind: "field"; name: string }
  | { kind: "fieldAll" }
  | { kind: "index"; i: number }
  | { kind: "indexAll" }
  | { kind: "sparse"; i: number }
  | { kind: "sparseAll" }
  | { kind: "key"; key: string }
  | { kind: "keyAll" }
  | { kind: "descend" };

function bad(p: string, why: string): never {
  throw new TonyError(`kinded path ${JSON.stringify(p)}: ${why}`);
}

function index(p: string, s: string): number {
  if (!/^[0-9]+$/.test(s)) bad(p, `${JSON.stringify(s)} is not an index`);
  return Number(s);
}

export function parseKPath(p: string): Seg[] {
  const segs: Seg[] = [];
  let i = 0;
  // A field may open the path without a dot, and follows a descent without one.
  let fieldOK = true;
  const field = () => {
    if (p[i] === "*") {
      i++;
      segs.push({ kind: "fieldAll" });
      return;
    }
    if (p[i] === "'" || p[i] === '"') {
      const q = p[i];
      let s = "";
      i++;
      while (i < p.length && p[i] !== q) {
        if (p[i] === "\\" && i + 1 < p.length) i++;
        s += p[i++];
      }
      if (i >= p.length) bad(p, "unterminated quoted field");
      i++;
      segs.push({ kind: "field", name: s });
      return;
    }
    const start = i;
    while (i < p.length && !".[{(".includes(p[i])) i++;
    if (i === start) bad(p, `no field at ${start}`);
    segs.push({ kind: "field", name: p.slice(start, i) });
  };
  while (i < p.length) {
    const c = p[i];
    if (c === "." && p[i + 1] === ".") {
      i += 2;
      segs.push({ kind: "descend" });
      fieldOK = true;
      continue;
    }
    if (c === ".") {
      i++;
      field();
      fieldOK = false;
      continue;
    }
    if (c === "[" || c === "{" || c === "(") {
      const close = c === "[" ? "]" : c === "{" ? "}" : ")";
      const end = p.indexOf(close, i + 1);
      if (end < 0) bad(p, `unclosed ${c}`);
      const body = p.slice(i + 1, end);
      i = end + 1;
      if (c === "[") segs.push(body === "*" ? { kind: "indexAll" } : { kind: "index", i: index(p, body) });
      else if (c === "{") segs.push(body === "*" ? { kind: "sparseAll" } : { kind: "sparse", i: index(p, body) });
      else segs.push(body === "*" ? { kind: "keyAll" } : { kind: "key", key: body });
      fieldOK = false;
      continue;
    }
    if (!fieldOK) bad(p, `unexpected ${JSON.stringify(c)} at ${i}`);
    field();
    fieldOK = false;
  }
  return segs;
}

function isSparseKey(k: Node): boolean {
  return k.type === "Number";
}

function sparseValue(n: Node, i: number): number {
  return (n.fields ?? []).findIndex((k) => k.type === "Number" && k.int === BigInt(i));
}

// keyField: the field a keyed array (tagged !key) is keyed by; "" for the element
// itself, undefined for an array which is not keyed.
function keyField(n: Node): string | undefined {
  const l = tagGet(n.tag, "!key");
  if (!l) return undefined;
  return l.args[0] ?? "";
}

// elemKey: an element's key as text, where it is a scalar.
export function elemKey(elem: Node, field: string): string | undefined {
  let k: Node | undefined = elem;
  if (field !== "") {
    try {
      k = getKPath(elem, field);
    } catch {
      return undefined;
    }
  }
  if (!k) return undefined;
  switch (k.type) {
    case "String":
      return k.string;
    case "Bool":
      return String(k.bool);
    case "Number":
      if (k.int !== undefined) return k.int.toString();
      if (k.float !== undefined) return String(k.float);
      return k.number;
  }
  return undefined;
}

function keyedElems(arr: Node, key: string): number[] {
  const f = keyField(arr);
  if (f === undefined) return [];
  const res: number[] = [];
  (arr.values ?? []).forEach((e, i) => {
    if (elemKey(e, f) === key) res.push(i);
  });
  return res;
}

// A located node: the node and the indices into values from the root to it.
export interface At {
  node: Node;
  path: number[];
}

// listKPath answers every node the path names, in document order.
export function listKPath(root: Node, p: string): At[] {
  const segs = parseKPath(p);
  const out: At[] = [];
  const walk = (n: Node, path: number[], s: number) => {
    const u = uncomment(n) ?? n;
    if (s === segs.length) {
      out.push({ node: n, path });
      return;
    }
    const seg = segs[s];
    const step = (i: number) => walk(u.values![i], [...path, i], s + 1);
    if (seg.kind === "descend") {
      const all = (m: Node, mp: number[]) => {
        walk(m, mp, s + 1);
        const mu = uncomment(m) ?? m;
        if (mu.type === "Object" || mu.type === "Array") mu.values!.forEach((v, i) => all(v, [...mp, i]));
      };
      all(n, path);
      return;
    }
    if (u.type === "Object") {
      const fs = u.fields!;
      switch (seg.kind) {
        case "sparse": {
          const i = sparseValue(u, seg.i);
          if (i >= 0) step(i);
          return;
        }
        case "sparseAll":
          fs.forEach((k, i) => isSparseKey(k) && step(i));
          return;
        case "fieldAll":
          fs.forEach((k, i) => !isSparseKey(k) && step(i));
          return;
        case "field":
          fs.forEach((k, i) => k.type === "String" && k.string === seg.name && step(i));
          return;
      }
      return;
    }
    if (u.type === "Array") {
      switch (seg.kind) {
        case "key":
          keyedElems(u, seg.key).forEach(step);
          return;
        case "keyAll":
        case "indexAll":
          u.values!.forEach((_, i) => step(i));
          return;
        case "index":
          if (seg.i < u.values!.length) step(seg.i);
          return;
      }
    }
  };
  walk(root, [], 0);
  return out;
}

// getKPath answers the one node the path names, undefined where there is none,
// and refuses a path naming many or a step into the wrong kind of node.
export function getKPath(root: Node, p: string): Node | undefined {
  let n: Node = root;
  for (const seg of parseKPath(p)) {
    n = uncomment(n) ?? n;
    switch (seg.kind) {
      case "fieldAll":
      case "indexAll":
      case "sparseAll":
      case "keyAll":
      case "descend":
        throw new TonyError(`${p} may name many nodes`);
      case "index":
        if (n.type !== "Array") throw new TonyError(`expected array, got ${n.type}`);
        if (seg.i >= n.values!.length) throw new TonyError(`index out of bounds ${seg.i} (len ${n.values!.length})`);
        n = n.values![seg.i];
        break;
      case "sparse": {
        if (n.type !== "Object") throw new TonyError(`expected a sparse array, got ${n.type}`);
        const i = sparseValue(n, seg.i);
        if (i < 0) return undefined;
        n = n.values![i];
        break;
      }
      case "key": {
        if (n.type !== "Array") throw new TonyError(`expected array for key, got ${n.type}`);
        const es = keyedElems(n, seg.key);
        if (es.length === 0) return undefined;
        n = n.values![es[0]];
        break;
      }
      case "field": {
        if (n.type !== "Object") throw new TonyError(`expected object, got ${n.type}`);
        const i = n.fields!.findIndex((k) => k.type === "String" && k.string === seg.name);
        if (i < 0) return undefined;
        n = n.values![i];
        break;
      }
    }
  }
  return n;
}
