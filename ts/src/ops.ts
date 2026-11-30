// The operation tags of patches and matches (docs/matchpatch.md), and how a
// node's tag divides into the labels before an operation, the operation, and
// the rest, which the operation's child carries.

import { type Node, clone, tagLabels, tagJoin, tagHas, tagCompose, stripPresentation, type TagLabel } from "./ir.ts";
import { uncomment } from "./equal.ts";
import { TonyError } from "./errors.ts";

export type OpKind = "match" | "patch" | "both";

// Every operation tag the format names. A tag naming none of these is data.
export const ops: Record<string, OpKind> = {
  and: "match",
  or: "match",
  not: "match",
  glob: "match",
  regexp: "match",
  tag: "match",
  irtype: "match",
  ir: "match",
  subtree: "match",
  "has-path": "match",
  at: "match",
  lt: "match",
  le: "match",
  gt: "match",
  ge: "match",
  field: "both",
  key: "both",
  all: "both",
  let: "both",
  pass: "both",
  raw: "both",
  "get-path": "both",
  "list-path": "both",
  comment: "both",
  if: "patch",
  dive: "patch",
  embed: "patch",
  quote: "patch",
  unquote: "patch",
  nullify: "patch",
  "json-patch": "patch",
  pipe: "patch",
  insert: "patch",
  delete: "patch",
  replace: "patch",
  rename: "patch",
  strdiff: "patch",
  arraydiff: "patch",
  addtag: "patch",
  rmtag: "patch",
  retag: "patch",
};

export function isOpName(name: string): boolean {
  return Object.prototype.hasOwnProperty.call(ops, name);
}

// isOpTag: a single label, '!' prefixed, names an operation.
export function isOpLabel(head: string): boolean {
  return head.startsWith("!") && isOpName(head.slice(1));
}

export interface Split {
  // the labels before the operation, as a tag, or ""
  pre: string;
  // the operation's name, without '!', or "" when the tag names none
  op: string;
  args: string[];
  // a copy of the node carrying the labels after the operation
  child?: Node;
}

// splitChild divides n's tag at the first label naming an operation.
export function splitChild(n: Node): Split {
  const labels = tagLabels(n.tag);
  const pre: TagLabel[] = [];
  for (let i = 0; i < labels.length; i++) {
    const l = labels[i];
    const name = l.head.slice(1);
    if (!isOpName(name)) {
      pre.push(l);
      continue;
    }
    const child = clone(n);
    const rest = tagJoin(labels.slice(i + 1));
    if (rest) child.tag = rest;
    else delete child.tag;
    return { pre: tagJoin(pre), op: name, args: l.args, child };
  }
  return { pre: tagJoin(pre), op: "", args: [] };
}

// chainHasOp: some label of tag names an operation.
export function chainHasOp(tag: string | undefined): boolean {
  return tagLabels(tag).some((l) => isOpLabel(l.head));
}

// ---- what patch and match share

export interface Ctx {
  comments: boolean;
  pipe?: (cmd: string, input: string) => string;
  // data: operation tags are data here, under !raw
  data: boolean;
  // root: the document as it was given, which !get-path(root) and
  // !list-path(root) walk from. A patch reads the document before it is
  // patched, as go-tony does.
  root?: Node;
}

// fieldName names an object key as the operations see it: a string as itself,
// an int in decimal, a merge key as "".
export function fieldName(k: Node): string {
  if (k.type === "String") return k.string!;
  if (k.type === "Number" && k.int !== undefined) return k.int.toString();
  return "";
}

// get answers the value of the string field name of an object, if it has one.
export function get(n: Node, name: string): Node | undefined {
  if (n.type !== "Object") return undefined;
  const i = n.fields!.findIndex((k) => k.type === "String" && k.string === name);
  return i < 0 ? undefined : n.values![i];
}

// rawEqual: the same value exactly, tags compared without presentation, comments
// ignored, an object's fields as a set.
export function rawEqual(a: Node | undefined, b: Node | undefined): boolean {
  a = uncomment(a);
  b = uncomment(b);
  if (!a || !b) return a === b;
  if (a.type !== b.type) return false;
  if (stripPresentation(a.tag) !== stripPresentation(b.tag)) return false;
  switch (a.type) {
    case "Object": {
      if (a.fields!.length !== b.fields!.length) return false;
      const bm = new Map<string, Node>();
      b.fields!.forEach((k, i) => bm.set(fieldName(k), b.values![i]));
      return a.fields!.every((k, i) => {
        const bv = bm.get(fieldName(k));
        return bv !== undefined && rawEqual(a.values![i], bv);
      });
    }
    case "Array":
      return a.values!.length === b.values!.length && a.values!.every((v, i) => rawEqual(v, b.values![i]));
    case "String":
      return a.string === b.string;
    case "Bool":
      return a.bool === b.bool;
    case "Null":
      return true;
    case "Number":
      if ((a.int === undefined) !== (b.int === undefined)) return false;
      if ((a.float === undefined) !== (b.float === undefined)) return false;
      if (a.int !== undefined) return a.int === b.int;
      if (a.float !== undefined) return Object.is(a.float, b.float) || a.float === b.float;
      return a.number === b.number;
  }
  return false;
}

// ---- !let

// refName: the name a whole-node reference .[name] names, or "".
function refName(n: Node): string {
  const u = uncomment(n);
  if (!u || u.type !== "String") return "";
  const v = u.string!.replace(/\n+$/, "");
  const m = /^\.\[\s*([A-Za-z_][A-Za-z0-9_]*)\s*\]$/.exec(v);
  if (m) return m[1];
  if (v.startsWith(".[") && v.endsWith("]")) {
    throw new TonyError(`${JSON.stringify(v)}: an expression in a reference is not implemented, only a name`);
  }
  return "";
}

function letBound(n: Node): Set<string> {
  const res = new Set<string>();
  const b = get(n, "let");
  if (!b || b.type !== "Array") return res;
  for (const item of b.values!) {
    const u = uncomment(item);
    if (u && u.type === "Object") u.fields!.forEach((k) => res.add(fieldName(k)));
  }
  return res;
}

function isLet(n: Node): boolean {
  return n.type === "Object" && tagHas(n.tag, "!let");
}

// refs: the names n refers to which nothing inside n binds.
function refs(n: Node, bound: Set<string> = new Set(), out: string[] = []): string[] {
  const name = refName(n);
  if (name) {
    if (!bound.has(name) && !out.includes(name)) out.push(name);
    return out;
  }
  const u = uncomment(n);
  if (!u) return out;
  if (isLet(u)) {
    const inner = new Set([...bound, ...letBound(u)]);
    u.fields!.forEach((k, i) => refs(u.values![i], fieldName(k) === "in" ? inner : bound, out));
    return out;
  }
  u.values?.forEach((v) => refs(v, bound, out));
  return out;
}

// expandLet answers the body of a !let with its references replaced by what
// they are bound to.
export function expandLet(child: Node): Node {
  if (child.type !== "Object") throw new TonyError("let must be an object");
  const lets = get(child, "let");
  if (!lets) throw new TonyError("let must have 'let' field");
  if (lets.type !== "Array") throw new TonyError("let field must be an array");
  const body = get(child, "in");
  if (!body) throw new TonyError("let must have 'in' field");
  const env = new Map<string, Node>();
  const order: string[] = [];
  lets.values!.forEach((item, i) => {
    const u = uncomment(item);
    if (!u || u.type !== "Object") throw new TonyError(`let binding ${i} is ${u ? u.type : "nothing"}, and a binding is an object naming what it binds`);
    if (u.fields!.length === 0) throw new TonyError(`let binding ${i} binds nothing`);
    u.fields!.forEach((k, j) => {
      const nm = fieldName(k);
      if (!env.has(nm)) order.push(nm);
      env.set(nm, u.values![j]);
    });
  });
  // Every name a binding refers to is bound, and no binding reaches itself.
  const state = new Map<string, number>();
  const walk = (nm: string, path: string[]) => {
    if (state.get(nm) === 2) return;
    if (state.get(nm) === 1) throw new TonyError(`let bindings form a cycle: ${[...path.slice(path.indexOf(nm)), nm].join(" -> ")}`);
    state.set(nm, 1);
    for (const r of refs(env.get(nm)!)) {
      if (!env.has(r)) throw new TonyError(`let does not bind .[${r}], named by binding ${JSON.stringify(nm)}`);
      walk(r, [...path, nm]);
    }
    state.set(nm, 2);
  };
  order.forEach((nm) => walk(nm, []));
  const expand = (n: Node, scope: Map<string, Node>): Node => {
    const name = refName(n);
    if (name) {
      const v = scope.get(name);
      if (!v) return clone(n);
      const res = expand(clone(v), env);
      const tag = uncomment(n)!.tag;
      if (tag) res.tag = tagCompose(tag, [], res.tag);
      return res;
    }
    if (isLet(n)) {
      const shadow = letBound(n);
      const inner = new Map([...scope].filter(([k]) => !shadow.has(k)));
      const res = clone(n);
      res.values = n.values!.map((v, i) => expand(v, fieldName(n.fields![i]) === "in" ? inner : scope));
      return res;
    }
    if (n.type === "Object" || n.type === "Array" || n.type === "Comment") {
      const res = clone(n);
      res.values = n.values!.map((v) => expand(v, scope));
      return res;
    }
    if (n.type === "String" && /\$\[/.test(n.string!.replace(/\$\$\[/g, ""))) {
      throw new TonyError(`${JSON.stringify(n.string)}: interpolating $[...] in a string is not implemented`);
    }
    return clone(n);
  };
  const res = expand(body, env);
  const left = refs(res);
  if (left.length) throw new TonyError(`let does not bind ${left.map((r) => `.[${r}]`).join(", ")}`);
  return res;
}

// ---- !comment: a node's comments as data (docs/matchpatch.md)

export interface CommentOperand {
  head?: Node;
  line?: Node;
  value?: Node;
}

export function commentOperand(child: Node, args: string[]): CommentOperand {
  if (args.length) throw new TonyError(`!comment takes no args; the operand names the positions, got ${args.join(",")}`);
  if (child.type !== "Object") throw new TonyError(`!comment's operand is an object naming "head", "line" or both`);
  for (const k of child.fields!) {
    const f = fieldName(k);
    if (f !== "head" && f !== "line" && f !== "value") throw new TonyError(`!comment's operand names "head", "line" or "value", got ${JSON.stringify(f)}`);
  }
  return { head: get(child, "head"), line: get(child, "line"), value: get(child, "value") };
}

// asks: the operand names a position and does not leave it alone with !pass.
export function asks(op: Node | undefined): op is Node {
  return op !== undefined && !tagHas(op.tag, "!pass");
}

// commentLines reads a position's operand: a list of lines, or null for none.
export function commentLines(op: Node): string[] {
  if (op.type === "Null") return [];
  if (op.type !== "Array") throw new TonyError(`!comment's operand is a list of lines or null, got ${op.type}`);
  return op.values!.map((v, i) => {
    if (v.type !== "String") throw new TonyError(`comment line ${i} is a ${v.type}, and a comment line is a string`);
    return v.string!;
  });
}

// headLines and lineLines answer the comments n holds, n being the comment
// node wrapping a value or the value itself.
export function headLines(n: Node): string[] {
  return n.type === "Comment" && n.values?.length === 1 ? (n.lines ?? []) : [];
}

export function lineLines(n: Node): string[] {
  const t = n.type === "Comment" && n.values?.length === 1 ? n.values[0] : n;
  return t.comment?.lines ?? [];
}

export function setHead(n: Node, lines: string[]): Node {
  const inner = n.type === "Comment" && n.values?.length === 1 ? n.values[0] : n;
  if (lines.length === 0) return inner;
  return { type: "Comment", lines, values: [inner] };
}

export function setLine(n: Node, lines: string[]): Node {
  const t = n.type === "Comment" && n.values?.length === 1 ? n.values[0] : n;
  if (lines.length === 0) delete t.comment;
  else t.comment = { type: "Comment", lines };
  return n;
}

export function sameLines(a: string[], b: string[]): boolean {
  return a.length === b.length && a.every((l, i) => l === b[i]);
}
