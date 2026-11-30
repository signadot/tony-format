// Trimming a document to what a pattern names.

import { type Node, clone, arrayNode, objectNode, setTag } from "./ir.ts";
import { uncomment } from "./equal.ts";
import { TonyError } from "./errors.ts";
import { type Ctx, splitChild, fieldName } from "./ops.ts";
import { matchWith, fromMap } from "./match.ts";
import { listKPath, type At } from "./kpath.ts";

// trim answers the part of doc pattern names: the fields it names, the elements
// it matches, and where an operation names the whole, the whole when it matches.
export function trim(pattern: Node, doc: Node): Node | undefined {
  return trimIn(pattern, doc, doc);
}

// trimIn trims doc, a node of the document root, which !get-path(root) reads.
function trimIn(pattern: Node, doc: Node, root: Node): Node | undefined {
  const ctx: Ctx = { comments: false, data: false, root };
  const s = splitChild(pattern);
  if (s.op !== "") {
    if (s.op === "at") {
      if (s.args.length === 1) return trimAt(s.args[0], s.child!, doc, root);
    } else if (s.op === "all") {
      return trimAll(s.child!, doc, root);
    }
    return matchWith(doc, pattern, ctx) ? clone(doc) : undefined;
  }
  switch (pattern.type) {
    case "Object": {
      if (doc.type !== "Object") return setTag(objectNode([], []), doc.tag);
      const want = new Map<string, Node>();
      pattern.fields!.forEach((k, i) => want.set(fieldName(k), pattern.values![i]));
      const kept = new Map<string, Node>();
      doc.fields!.forEach((k, i) => {
        const name = fieldName(k);
        const p = want.get(name);
        if (!p) return;
        const t = trimIn(p, doc.values![i], root);
        if (t) kept.set(name, t);
      });
      return setTag(fromMap(kept), doc.tag);
    }
    case "Array": {
      const res: Node[] = [];
      const dv = doc.values ?? [];
      const used = dv.map(() => false);
      for (const p of pattern.values!) {
        for (let i = 0; i < dv.length; i++) {
          if (used[i]) continue;
          let ok = false;
          try {
            ok = matchWith(dv[i], p, ctx);
          } catch (e) {
            if (e instanceof TonyError) continue;
            throw e;
          }
          if (!ok) continue;
          const t = trimIn(p, dv[i], root);
          if (t) res.push(t);
          used[i] = true;
          break;
        }
      }
      return setTag(arrayNode(res), doc.tag);
    }
    default:
      return clone(doc);
  }
}

function trimAll(child: Node, doc: Node, root: Node): Node | undefined {
  switch (doc.type) {
    case "Object": {
      const kept = new Map<string, Node>();
      for (let i = 0; i < doc.fields!.length; i++) {
        const k = doc.fields![i];
        if (k.type === "Null") continue;
        const t = trimIn(child, doc.values![i], root);
        if (!t) return undefined;
        kept.set(fieldName(k), t);
      }
      return setTag(fromMap(kept), doc.tag);
    }
    case "Array": {
      const res: Node[] = [];
      for (const v of doc.values!) {
        const t = trimIn(child, v, root);
        if (!t) return undefined;
        res.push(t);
      }
      return setTag(arrayNode(res), doc.tag);
    }
  }
  return trimIn(child, doc, root);
}

// trimAt keeps, of doc, the nodes the path names trimmed by child, and the
// spine of containers leading to them.
function trimAt(p: string, child: Node, doc: Node, root: Node): Node | undefined {
  let nodes: At[];
  try {
    nodes = listKPath(doc, p);
  } catch (e) {
    if (e instanceof TonyError) return undefined;
    throw e;
  }
  if (nodes.length === 0) return undefined;
  // A tree of kept positions: the trimmed node at a path's end, the containers
  // on the way.
  interface Spine {
    at?: Node;
    kids: Map<number, Spine>;
  }
  const top: Spine = { kids: new Map() };
  for (const a of nodes) {
    const t = trimIn(child, a.node, root);
    if (!t) return undefined;
    if (a.path.length === 0) return t;
    let s = top;
    for (const i of a.path) {
      let k = s.kids.get(i);
      if (!k) {
        k = { kids: new Map() };
        s.kids.set(i, k);
      }
      s = k;
    }
    if (!s.at) s.at = t;
  }
  const graft = (n: Node, s: Spine): Node | undefined => {
    if (s.at) return s.at;
    if (s.kids.size === 0) return undefined;
    n = uncomment(n) ?? n;
    const idx = [...s.kids.keys()].sort((a, b) => a - b);
    if (n.type === "Object") {
      const kept = new Map<string, Node>();
      for (const i of idx) {
        const k = n.fields![i];
        if (k.type === "Null") continue;
        const v = graft(n.values![i], s.kids.get(i)!);
        if (v) kept.set(fieldName(k), v);
      }
      if (kept.size === 0) return undefined;
      return setTag(fromMap(kept), n.tag);
    }
    if (n.type === "Array") {
      const res: Node[] = [];
      for (const i of idx) {
        const v = graft(n.values![i], s.kids.get(i)!);
        if (v) res.push(v);
      }
      if (res.length === 0) return undefined;
      return setTag(arrayNode(res), n.tag);
    }
    return undefined;
  };
  return graft(doc, top);
}

