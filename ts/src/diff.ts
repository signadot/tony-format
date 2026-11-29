// Diffing two documents (docs/diffpatch.md): a patch which, applied to a, gives
// b's data. Objects diff field by field, arrays by a longest common subsequence
// as an !arraydiff, strings sharing most of their text as a !strdiff, tags as
// !addtag, !rmtag and !retag, and anything else as a !replace.

import { type Node, clone, nullNode, stringNode, intNode, objectNode, stripPresentation, tagCompose, setTag, SparseArrayTag, tagHas } from "./ir.ts";
import { stripComments, sortFields, valueJSON } from "./equal.ts";
import { chainHasOp, fieldName } from "./ops.ts";
import { byteOrder } from "./match.ts";

export interface DiffOptions {
  comments?: boolean;
}

// diff answers a patch taking a to b, or undefined when they are the same data.
export function diff(a: Node, b: Node, opts: DiffOptions = {}): Node | undefined {
  if (opts.comments) throw new Error("diff keeping comments is not implemented");
  return diffNode(stripComments(clone(a)), stripComments(clone(b)));
}

// key is a node's data as text: equal keys are the same data.
function key(n: Node): string {
  return valueJSON(sortFields(clone(n)));
}

const dataTag = (n: Node) => stripPresentation(n.tag);
const sparse = (n: Node) => tagHas(n.tag, SparseArrayTag);
// arg writes a tag as an operation's argument: without its '!'.
const arg = (tag: string) => tag.slice(1);

function replace(a: Node, b: Node): Node {
  return objectNode([stringNode("from"), stringNode("to")], [clone(a), clone(b)], "!replace");
}

function diffNode(a: Node, b: Node): Node | undefined {
  if (key(a) === key(b)) return undefined;
  if (a.type !== b.type || sparse(a) !== sparse(b)) return replace(a, b);
  const ta = dataTag(a);
  const tb = dataTag(b);
  if (ta === tb) return diffSameTag(a, b) ?? replace(a, b);
  // The tags differ: the diff of the values, then the change of tag.
  const op = ta === "" ? `!addtag(${arg(tb)})` : tb === "" ? `!rmtag(${arg(ta)})` : `!retag(${arg(a.tag!)},${arg(tb)})`;
  if (key(setTag(clone(a), "")) === key(setTag(clone(b), ""))) return nullNode(op);
  const inner = diffSameTag(a, setTag(clone(b), a.tag));
  if (inner === undefined) return replace(a, b);
  if (inner.tag?.startsWith("!arraydiff") || inner.tag?.startsWith("!strdiff")) {
    inner.tag = inner.tag + "." + op.slice(1);
    return inner;
  }
  // A field merge: the tag change runs over it.
  inner.tag = tagCompose(op, [], inner.tag || undefined);
  return inner;
}

// diffSameTag diffs two nodes of one type whose tags are not to be changed, or
// answers undefined when there is nothing but a !replace to say.
function diffSameTag(a: Node, b: Node): Node | undefined {
  switch (a.type) {
    case "Object":
      return diffObject(a, b);
    case "Array":
      return diffArray(a, b);
    case "String":
      return diffString(a, b);
  }
  return undefined;
}

function diffObject(a: Node, b: Node): Node | undefined {
  // Merge keys merge rather than replace, so a diff of fields cannot say
  // where one went.
  if (a.fields!.some((k) => k.type === "Null") || b.fields!.some((k) => k.type === "Null")) return undefined;
  const am = new Map<string, Node>();
  a.fields!.forEach((k, i) => am.set(fieldName(k), a.values![i]));
  const bm = new Map<string, Node>();
  b.fields!.forEach((k, i) => bm.set(fieldName(k), b.values![i]));
  const out = new Map<string, Node>();
  for (const [k, av] of am) {
    const bv = bm.get(k);
    if (bv === undefined) {
      const del = clone(av);
      setTag(del, av.tag ? `!delete(${arg(av.tag)})` : "!delete");
      out.set(k, del);
      continue;
    }
    const d = diffNode(av, bv);
    if (d) out.set(k, d);
  }
  for (const [k, bv] of bm) {
    if (am.has(k)) continue;
    out.set(k, insert(bv));
  }
  const isSparse = sparse(a);
  const keys = [...out.keys()].sort(isSparse ? (x, y) => Number(BigInt(x) - BigInt(y)) : byteOrder);
  return objectNode(
    keys.map((k) => (isSparse ? intNode(BigInt(k)) : stringNode(k))),
    keys.map((k) => out.get(k)!),
    isSparse ? SparseArrayTag : undefined,
  );
}

// insert writes a field's new value as a patch giving it: as itself, or, where
// it holds a tag which would read as an operation, as data under !raw.
function insert(v: Node): Node {
  const n = clone(v);
  const hasOp = (m: Node): boolean => chainHasOp(m.tag) || (m.values ?? []).some(hasOp) || (m.fields ?? []).some(hasOp);
  if (hasOp(v)) return setTag(n, tagCompose("!insert.raw", [], v.tag || undefined));
  return setTag(n, tagCompose("!insert", [], v.tag || undefined));
}

// diffArray writes an !arraydiff. Its keys are positions in the sequence a and
// b share: a kept element takes one, and so does each deleted, inserted or
// changed one.
function diffArray(a: Node, b: Node): Node | undefined {
  const av = a.values!,
    bv = b.values!;
  const ak = av.map(key),
    bk = bv.map(key);
  // A longest common subsequence, by the usual table, over what the common
  // prefix and suffix leave.
  let lo = 0;
  while (lo < av.length && lo < bv.length && ak[lo] === bk[lo]) lo++;
  let ah = av.length,
    bh = bv.length;
  while (ah > lo && bh > lo && ak[ah - 1] === bk[bh - 1]) {
    ah--;
    bh--;
  }
  const n = ah - lo,
    m = bh - lo;
  const t: Uint32Array[] = [];
  for (let i = 0; i <= n; i++) t.push(new Uint32Array(m + 1));
  for (let i = n - 1; i >= 0; i--) {
    for (let j = m - 1; j >= 0; j--) {
      t[i][j] = ak[lo + i] === bk[lo + j] ? t[i + 1][j + 1] + 1 : Math.max(t[i + 1][j], t[i][j + 1]);
    }
  }
  const ops: [number, Node][] = [];
  let pos = lo;
  let i = 0,
    j = 0;
  // A run of deleted and inserted elements between kept ones: the first of
  // each pair changes in place, the rest are deleted, then inserted.
  let dels: Node[] = [];
  let ins: Node[] = [];
  const flush = () => {
    const k = Math.min(dels.length, ins.length);
    for (let x = 0; x < k; x++) ops.push([pos++, diffElem(dels[x], ins[x])]);
    for (let x = k; x < dels.length; x++) ops.push([pos++, deleteElem(dels[x])]);
    for (let x = k; x < ins.length; x++) ops.push([pos++, insertElem(ins[x])]);
    dels = [];
    ins = [];
  };
  while (i < n || j < m) {
    if (i < n && j < m && ak[lo + i] === bk[lo + j]) {
      flush();
      pos++;
      i++;
      j++;
    } else if (j >= m || (i < n && t[i + 1][j] >= t[i][j + 1])) {
      dels.push(av[lo + i++]);
    } else {
      ins.push(bv[lo + j++]);
    }
  }
  flush();
  return objectNode(
    ops.map(([k]) => intNode(BigInt(k))),
    ops.map(([, v]) => v),
    "!arraydiff.sparsearray",
  );
}

function deleteElem(v: Node): Node {
  const t = dataTag(v);
  return setTag(clone(v), t ? `!delete(${arg(t)})` : "!delete");
}

function insertElem(v: Node): Node {
  const t = dataTag(v);
  return setTag(clone(v), t ? `!insert(${arg(t)})` : "!insert");
}

// diffElem changes one element into another: by its own diff where that is not
// a !replace of the whole, which an !arraydiff writes with from and to.
function diffElem(a: Node, b: Node): Node {
  return diffNode(a, b) ?? replace(a, b);
}

// diffString writes a !strdiff when the two share at least half their text at
// the ends, a !replace otherwise. A folded string's parts are b's to keep,
// which only a !replace does.
function diffString(a: Node, b: Node): Node | undefined {
  if (b.lines) return undefined;
  const x = Array.from(a.string!),
    y = Array.from(b.string!);
  let p = 0;
  while (p < x.length && p < y.length && x[p] === y[p]) p++;
  let s = 0;
  while (s < x.length - p && s < y.length - p && x[x.length - 1 - s] === y[y.length - 1 - s]) s++;
  if (2 * (p + s) < Math.max(x.length, y.length)) return undefined;
  const from = x.slice(p, x.length - s).join(""),
    to = y.slice(p, y.length - s).join("");
  let op: Node;
  if (from === "") op = setTag(stringNode(to), "!insert");
  else if (to === "") op = setTag(stringNode(from), "!delete");
  else op = objectNode([stringNode("from"), stringNode("to")], [stringNode(from), stringNode(to)], "!replace");
  return objectNode([intNode(BigInt(p))], [op], "!strdiff(false).sparsearray");
}
