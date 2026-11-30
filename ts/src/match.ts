// Matching a document against a pattern (docs/matchpatch.md).

import { type Node, clone, stringNode, arrayNode, objectNode, stripPresentation, tagArgs } from "./ir.ts";
import { uncomment } from "./equal.ts";
import { TonyError } from "./errors.ts";
import { type Ctx, ops, splitChild, rawEqual, get, fieldName, expandLet, commentOperand, asks, commentLines, headLines, lineLines, sameLines } from "./ops.ts";
import { listKPath, getKPath, parseKPath, type At } from "./kpath.ts";
import { keyOf } from "./keyed.ts";
import { compare } from "./compare.ts";
import { pathOperand, fetchPath } from "./getpath.ts";

// match answers whether doc matches pattern.
export function match(doc: Node, pattern: Node): boolean {
  return matchWith(doc, pattern, { comments: false, data: false, root: doc });
}

// field is the name of the field doc is the value of, which !field matches.
export function matchWith(doc: Node, m: Node, ctx: Ctx, field?: string): boolean {
  // !comment asks about the comment node wrapping a value, so it is kept.
  const wrapped = doc;
  // A Comment holding no value is a line comment, which !ir's comment field
  // hands over: it is matched as itself, as go-tony matches it.
  doc = doc.type === "Comment" && !doc.values?.length ? doc : (uncomment(doc) ?? { type: "Null" });
  m = uncomment(m) ?? { type: "Null" };
  const s = splitChild(m);
  if (s.op === "comment") {
    const c = commentOperand(s.child!, s.args);
    if (asks(c.head) && !sameLines(headLines(wrapped), commentLines(c.head))) return false;
    if (asks(c.line) && !sameLines(lineLines(wrapped), commentLines(c.line))) return false;
    return c.value ? matchWith(wrapped, c.value, ctx, field) : true;
  }
  if (s.op !== "") return matchOp(s.op, s.args, s.child!, doc, ctx, field);
  if (doc.type !== m.type && m.type !== "Null") return false;
  switch (m.type) {
    case "Object":
      return matchObj(doc, m, ctx);
    case "Array": {
      const dv = doc.values!,
        mv = m.values!;
      if (dv.length !== mv.length) return false;
      return dv.every((d, i) => matchWith(d, mv[i], ctx));
    }
    case "String":
      return doc.string === m.string;
    case "Bool":
      return doc.bool === m.bool;
    case "Null":
      return true;
    case "Number":
      return numberEqual(doc, m);
  }
  return false;
}

export function numberEqual(a: Node, b: Node): boolean {
  if ((a.int === undefined) !== (b.int === undefined)) return false;
  if ((a.float === undefined) !== (b.float === undefined)) return false;
  if (a.int !== undefined) return a.int === b.int;
  if (a.float !== undefined) return a.float === b.float;
  return a.number === b.number;
}

function matchObj(doc: Node, m: Node, ctx: Ctx): boolean {
  const want = new Map<string, Node>();
  m.fields!.forEach((k, i) => want.set(fieldName(k), m.values![i]));
  let count = 0;
  const fs = doc.fields!;
  for (let i = 0; i < fs.length; i++) {
    const name = fieldName(fs[i]);
    const p = want.get(name);
    if (!p) continue;
    if (!matchWith(doc.values![i], p, ctx, name)) return false;
    count++;
  }
  return count === want.size;
}

// ---- glob, as Go's path/filepath.Match: '/' separates, '*' and '?' stay within
// a separator, [...] is a class ([^...] negated), '\' escapes.

export function globMatch(pattern: string, s: string): boolean {
  const pat = Array.from(pattern);
  const str = Array.from(s);
  const bad = (): never => {
    throw new TonyError(`!glob ${JSON.stringify(pattern)}: syntax error in pattern`);
  };
  // class parses [ ... ] at pat[pi] (pi is at '['), answering whether c is in it
  // and where the class ends.
  const cls = (pi: number, c: string | undefined): [boolean, number] => {
    let i = pi + 1;
    let neg = false;
    if (pat[i] === "^") {
      neg = true;
      i++;
    }
    let ok = false;
    let first = true;
    for (;;) {
      if (i >= pat.length) bad();
      if (pat[i] === "]" && !first) {
        i++;
        break;
      }
      first = false;
      let lo = pat[i];
      if (lo === "\\") {
        i++;
        if (i >= pat.length) bad();
        lo = pat[i];
      } else if (lo === "-" || lo === "]") bad();
      i++;
      let hi = lo;
      if (pat[i] === "-") {
        i++;
        if (i >= pat.length) bad();
        hi = pat[i];
        if (hi === "\\") {
          i++;
          if (i >= pat.length) bad();
          hi = pat[i];
        } else if (hi === "]" || hi === "-") bad();
        i++;
      }
      if (c !== undefined && lo <= c && c <= hi) ok = true;
    }
    return [ok !== neg && c !== undefined, i];
  };
  // Check the whole pattern is well formed, as Go does even when it fails early.
  for (let i = 0; i < pat.length; i++) {
    if (pat[i] === "\\") {
      if (i + 1 >= pat.length) bad();
      i++;
    } else if (pat[i] === "[") {
      i = cls(i, undefined)[1] - 1;
    }
  }
  const go = (pi: number, si: number): boolean => {
    while (pi < pat.length) {
      const p = pat[pi];
      if (p === "*") {
        for (let k = si; k <= str.length; k++) {
          if (go(pi + 1, k)) return true;
          if (k < str.length && str[k] === "/") return false;
        }
        return false;
      }
      if (si >= str.length) return false;
      const c = str[si];
      if (p === "?") {
        if (c === "/") return false;
        pi++;
      } else if (p === "[") {
        if (c === "/") return false;
        const [ok, end] = cls(pi, c);
        if (!ok) return false;
        pi = end;
      } else {
        let lit = p;
        if (p === "\\") lit = pat[++pi];
        if (lit !== c) return false;
        pi++;
      }
      si++;
    }
    return si === str.length;
  };
  return go(0, 0);
}

// ---- regexp: a Go (RE2) expression, read as a JavaScript one. What the two
// share reads the same; Go's (?P<name>...) and a leading flag group are
// rewritten, and what JavaScript lacks is refused.

export function goRegExp(src: string): RegExp {
  let s = src;
  let flags = "u";
  const lead = /^\(\?([imsU]+)\)/.exec(s);
  if (lead) {
    if (lead[1].includes("U")) throw new TonyError(`!regexp ${JSON.stringify(src)}: the U flag is not supported`);
    flags += lead[1];
    s = s.slice(lead[0].length);
  }
  s = s.replace(/\(\?P</g, "(?<");
  if (/\\[AzpPQE]|\[\[:/.test(s)) throw new TonyError(`!regexp ${JSON.stringify(src)}: a construct this implementation does not read`);
  try {
    return new RegExp(s, flags);
  } catch (e) {
    throw new TonyError(`!regexp ${JSON.stringify(src)}: ${(e as Error).message}`);
  }
}

// ---- the operations

function matchOp(op: string, args: string[], child: Node, doc: Node, ctx: Ctx, field: string | undefined): boolean {
  const noArgs = () => {
    if (args.length) throw new TonyError(`!${op} has no args, got ${args.join(",")}`);
  };
  const f = (d: Node, m: Node) => matchWith(d, m, ctx);
  switch (op) {
    case "pass":
      return true;
    case "not":
      noArgs();
      return !matchWith(doc, child, ctx, field);
    case "and":
      noArgs();
      if (child.type === "Array") return child.values!.every((c) => matchWith(doc, c, ctx, field));
      return matchWith(doc, child, ctx, field);
    case "or":
      noArgs();
      switch (child.type) {
        case "Object": {
          if (doc.type !== "Object") return false;
          const have = new Map<string, Node>();
          doc.fields!.forEach((k, i) => have.set(fieldName(k), doc.values![i]));
          return child.fields!.some((k, i) => {
            const d = have.get(fieldName(k));
            return d !== undefined && matchWith(d, child.values![i], ctx, fieldName(k));
          });
        }
        case "Array":
          return child.values!.some((c) => matchWith(doc, c, ctx, field));
        default:
          if (doc.type === "Null") return false;
          return matchWith(doc, child, ctx, field);
      }
    case "glob":
      noArgs();
      if (child.type !== "String") throw new TonyError("cannot glob non-string");
      return doc.type === "String" && globMatch(child.string!, doc.string!);
    case "regexp": {
      noArgs();
      if (child.type !== "String") throw new TonyError(`!regexp needs a string pattern, got ${child.type}`);
      const re = goRegExp(child.string!);
      return doc.type === "String" && re.test(doc.string!);
    }
    case "irtype":
      noArgs();
      return doc.type === child.type;
    case "tag": {
      noArgs();
      const tag = stripPresentation(doc.tag);
      let name = "";
      let targs: string[] = [];
      if (tag) {
        const l = tagArgs(tag);
        name = l.head.slice(1);
        targs = l.args;
      }
      const t = objectNode([stringNode("args"), stringNode("name")], [arrayNode(targs.map(stringNode)), stringNode(name)]);
      return f(t, child);
    }
    case "subtree": {
      noArgs();
      const dive = (d: Node, fld: string | undefined): boolean => {
        if (matchWith(d, child, ctx, fld)) return true;
        if (d.type === "Object") return d.values!.some((v, i) => dive(v, fieldName(d.fields![i])));
        if (d.type === "Array") return d.values!.some((v) => dive(v, undefined));
        return false;
      };
      return dive(doc, field);
    }
    case "has-path": {
      noArgs();
      if (child.type !== "String") throw new TonyError(`!has-path expects a string path, got ${child.type}`);
      parseKPath(child.string!);
      try {
        return getKPath(doc, child.string!) !== undefined;
      } catch {
        return false;
      }
    }
    case "at": {
      if (args.length !== 1) throw new TonyError(`!at expects 1 arg (kpath), got ${args.length}`);
      const nodes = listKPath(doc, args[0]);
      if (nodes.length === 0) return false;
      return nodes.every((a) => matchWith(a.node, child, ctx, lastField(doc, a)));
    }
    case "field":
      if (args.length) throw new TonyError("match field with patch field form !field(from,to)");
      return f(stringNode(field ?? ""), child);
    case "key":
      return matchKeyed(args, child, doc, ctx);
    case "all":
      noArgs();
      if (doc.type === "Object") return doc.values!.every((v, i) => matchWith(v, child, ctx, fieldName(doc.fields![i])));
      if (doc.type === "Array") return doc.values!.every((v) => matchWith(v, child, ctx));
      return matchWith(doc, child, ctx, field);
    case "let":
      noArgs();
      return matchWith(doc, expandLet(child), ctx, field);
    case "raw":
      noArgs();
      return rawEqual(doc, child);
    case "lt":
    case "le":
    case "gt":
    case "ge":
      return compare(op, args, child, doc, ctx.root);
    case "ir":
      return matchIR(args, child, doc, ctx);
    case "get-path":
    case "list-path":
      // The value is matched as a pattern, as go-tony matches it.
      return matchWith(doc, fetchPath(pathOperand(op, child, args), doc, ctx.root), ctx, field);
  }
  if (ops[op] === "patch") throw new TonyError(`cannot match with !${op} operation`);
  throw new Error(`!${op} is not implemented in a match`);
}

// The fields of an IR node, in the order go-tony's ir.Node declares them: what
// an !ir pattern may ask about.
const irFields = ["type", "fields", "values", "tag", "lines", "comment", "string", "bool", "number", "float", "int"];

// matchIR matches the pattern's fields against doc's own IR fields
// (go-tony/mergeop/ir.go). A field doc does not have fails the match.
function matchIR(args: string[], child: Node, doc: Node, ctx: Ctx): boolean {
  if (args.length) throw new TonyError(`ir op has no args, got [${args.join(" ")}]`);
  const c = uncomment(child);
  if (!c || c.type !== "Object") throw new TonyError(`ir op expects an object over the fields of an IR node, got ${c ? c.type : "nothing"}`);
  const asks = c.fields!.map((k, i) => {
    if (k.type !== "String") throw new TonyError(`ir op: a key names a field of an IR node, and ${k.type} does not`);
    if (!irFields.includes(k.string!)) {
      throw new TonyError(`ir op: ${JSON.stringify(k.string)} is not a field of an IR node; they are ${irFields.join(", ")}`);
    }
    return { field: k.string!, pattern: c.values![i] };
  });
  for (const a of asks) {
    const val = irFieldOf(doc, a.field);
    if (!val || !matchWith(val, a.pattern, ctx)) return false;
  }
  return true;
}

// irFieldOf answers one field of n's IR as a node to match against, or
// undefined where n does not have it. A field holding its zero value is absent,
// as in IR JSON; a container has fields and values even when they are empty.
function irFieldOf(n: Node, field: string): Node | undefined {
  const list = (ns: Node[]) => arrayNode(ns.map(clone));
  switch (field) {
    case "type":
      return stringNode(n.type);
    case "fields":
      if (n.type !== "Object" && !n.fields?.length) return undefined;
      return list(n.fields ?? []);
    case "values":
      if (n.type !== "Object" && n.type !== "Array" && !n.values?.length) return undefined;
      return list(n.values ?? []);
    case "tag":
      return n.tag ? stringNode(n.tag) : undefined;
    case "lines":
      return n.lines?.length ? arrayNode(n.lines.map(stringNode)) : undefined;
    case "comment":
      return n.comment;
    case "string":
      return n.string ? stringNode(n.string) : undefined;
    case "bool":
      return n.bool ? { type: "Bool", bool: true } : undefined;
    case "number":
      return n.number ? stringNode(n.number) : undefined;
    case "float":
      return n.float !== undefined ? { type: "Number", float: n.float } : undefined;
    case "int":
      return n.int !== undefined ? { type: "Number", int: n.int } : undefined;
  }
  return undefined;
}

// lastField names the field a located node is the value of, if it is one.
function lastField(root: Node, a: At): string | undefined {
  if (a.path.length === 0) return undefined;
  let n = root;
  for (let i = 0; i < a.path.length - 1; i++) n = (uncomment(n) ?? n).values![a.path[i]];
  n = uncomment(n) ?? n;
  if (n.type !== "Object") return undefined;
  return fieldName(n.fields![a.path[a.path.length - 1]]);
}

function matchKeyed(args: string[], child: Node, doc: Node, ctx: Ctx): boolean {
  if (args.length > 1) throw new TonyError(`!key expects 1 arg, got ${args.length}`);
  const key = args[0] ?? "";
  if (doc.type !== "Array") return false;
  if (child.type !== "Array") throw new TonyError(`!key(${key}) needs a list, got ${child.type}`);
  const want = new Map<string, Node>();
  child.values!.forEach((item, i) => {
    const k = keyOf(item, key);
    if (k === undefined) throw new TonyError(`!key(${key}): pattern element ${i} has no ${JSON.stringify(key)} to match by`);
    want.set(k, item);
  });
  let matched = 0;
  for (const d of doc.values!) {
    const k = keyOf(d, key);
    if (k === undefined) continue;
    const p = want.get(k);
    if (!p) continue;
    if (!matchWith(d, p, ctx)) continue;
    matched++;
    if (matched === child.values!.length) break;
  }
  return matched === child.values!.length;
}

export function fromMap(m: Map<string, Node>): Node {
  const keys = [...m.keys()].sort(byteOrder);
  return objectNode(
    keys.map((k) => stringNode(k)),
    keys.map((k) => m.get(k)!),
  );
}

// byteOrder compares as Go compares strings: by UTF-8 bytes, which for strings
// is code point order.
export function byteOrder(a: string, b: string): number {
  const x = Array.from(a),
    y = Array.from(b);
  for (let i = 0; i < x.length && i < y.length; i++) {
    const c = x[i].codePointAt(0)! - y[i].codePointAt(0)!;
    if (c) return c;
  }
  return x.length - y.length;
}

