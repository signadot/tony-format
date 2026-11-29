// Diffing two documents (docs/diffpatch.md): a patch which, applied to a, gives
// b's data. Objects diff field by field, arrays by a longest common subsequence
// as an !arraydiff, strings sharing most of their text as a !strdiff, tags as
// !addtag, !rmtag and !retag, and anything else as a !replace.
//
// Asked about comments, the patch gives b's comments too, applied keeping
// them: a changed comment is a !comment stating the node's, around the diff of
// its value.

import { type Node, clone, nullNode, stringNode, intNode, arrayNode, objectNode, stripPresentation, tagCompose, setTag, SparseArrayTag, tagHas } from "./ir.ts";
import { stripComments, sortFields, valueJSON } from "./equal.ts";
import { chainHasOp, fieldName, splitChild, headLines, lineLines, sameLines } from "./ops.ts";
import { byteOrder } from "./match.ts";

export interface DiffOptions {
  comments?: boolean;
}

// diff answers a patch taking a to b, or undefined when they are the same data
// (the same document, asked about comments).
export function diff(a: Node, b: Node, opts: DiffOptions = {}): Node | undefined {
  if (opts.comments) return new Differ(true).node(clone(a), clone(b));
  return new Differ(false).node(stripComments(clone(a)), stripComments(clone(b)));
}

const dataTag = (n: Node) => stripPresentation(n.tag);
const sparse = (n: Node) => tagHas(n.tag, SparseArrayTag);
// arg writes a tag as an operation's argument: without its '!'.
const arg = (tag: string) => tag.slice(1);

// inner is the value a head comment node wraps, or n.
function inner(n: Node): Node {
  return n.type === "Comment" && n.values?.length === 1 ? n.values[0] : n;
}

// own leaves out n's own comments, keeping its children's.
function own(n: Node): Node {
  const c = clone(inner(n));
  delete c.comment;
  return c;
}

// replace writes a !replace. Its from is compared as data, so it is written
// without comments. A value whose line comment has more than one line is the
// document's, whose trailing comments cannot be written inside another
// value; its comments are then stated by a !comment around the !replace.
function replace(a: Node, b: Node): Node {
  const r = (to: Node) => objectNode([stringNode("from"), stringNode("to")], [stripComments(clone(a)), to], "!replace");
  const lc = lineLines(inner(b));
  if (lc.length <= 1) return r(clone(b));
  return objectNode([stringNode("head"), stringNode("line"), stringNode("value")], [lines(headLines(b)), lines(lc), r(own(b))], "!comment");
}

function lines(ls: string[]): Node {
  return arrayNode(ls.map(stringNode));
}

class Differ {
  comments: boolean;
  constructor(comments: boolean) {
    this.comments = comments;
  }

  // key is a node as text: equal keys are the same data, or with comments the
  // same document.
  key(n: Node): string {
    return valueJSON(sortFields(clone(n)));
  }

  node(a: Node, b: Node): Node | undefined {
    if (this.key(a) === this.key(b)) return undefined;
    if (!this.comments) return this.value(a, b) ?? replace(a, b);
    const ia = inner(a),
      ib = inner(b);
    let v = this.key(own(a)) === this.key(own(b)) ? undefined : this.value(own(a), own(b));
    if (v === undefined && this.key(own(a)) !== this.key(own(b))) return replace(a, b);
    // v is undefined only where the values are the same, and then the comments
    // differ.
    const head = !sameLines(headLines(a), headLines(b));
    const line = !sameLines(lineLines(ia), lineLines(ib));
    // An operation answers what it writes, so the comments a keeps are stated
    // again over one.
    const restate = v !== undefined && splitChild(v).op !== "" && (headLines(a).length > 0 || lineLines(ia).length > 0);
    if (!head && !line && !restate) return v;
    const fields: Node[] = [];
    const values: Node[] = [];
    if (head || restate) {
      fields.push(stringNode("head"));
      values.push(lines(headLines(b)));
    }
    if (line || restate) {
      fields.push(stringNode("line"));
      values.push(lines(lineLines(ib)));
    }
    if (v !== undefined) {
      fields.push(stringNode("value"));
      values.push(v);
    }
    return objectNode(fields, values, "!comment");
  }

  // value diffs two values, which are not the same, without their own
  // comments; undefined says only a !replace says it.
  value(a: Node, b: Node): Node | undefined {
    if (a.type !== b.type || sparse(a) !== sparse(b)) return undefined;
    const ta = dataTag(a);
    const tb = dataTag(b);
    if (ta === tb) return this.sameTag(a, b);
    // The tags differ: the diff of the values, then the change of tag.
    const op = ta === "" ? `!addtag(${arg(tb)})` : tb === "" ? `!rmtag(${arg(ta)})` : `!retag(${arg(a.tag!)},${arg(tb)})`;
    if (this.key(setTag(clone(a), "")) === this.key(setTag(clone(b), ""))) return nullNode(op);
    const d = this.sameTag(a, setTag(clone(b), a.tag));
    if (d === undefined) return undefined;
    if (d.tag?.startsWith("!arraydiff") || d.tag?.startsWith("!strdiff")) {
      d.tag = d.tag + "." + op.slice(1);
      return d;
    }
    // A field merge: the tag change runs over it.
    d.tag = tagCompose(op, [], d.tag || undefined);
    return d;
  }

  sameTag(a: Node, b: Node): Node | undefined {
    switch (a.type) {
      case "Object":
        return this.object(a, b);
      case "Array":
        return this.array(a, b);
      case "String":
        return this.string(a, b);
    }
    return undefined;
  }

  object(a: Node, b: Node): Node | undefined {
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
        out.set(k, deleteOf(av, inner(av).tag));
        continue;
      }
      const d = this.node(av, bv);
      if (d) out.set(k, d);
    }
    for (const [k, bv] of bm) {
      if (!am.has(k)) out.set(k, insertField(bv));
    }
    const isSparse = sparse(a);
    const keys = [...out.keys()].sort(isSparse ? (x, y) => Number(BigInt(x) - BigInt(y)) : byteOrder);
    return objectNode(
      keys.map((k) => (isSparse ? intNode(BigInt(k)) : stringNode(k))),
      keys.map((k) => out.get(k)!),
      isSparse ? SparseArrayTag : undefined,
    );
  }

  // array writes an !arraydiff. Its keys are positions in the sequence a and b
  // share: a kept element takes one, and so does each deleted, inserted or
  // changed one.
  array(a: Node, b: Node): Node {
    const av = a.values!,
      bv = b.values!;
    const ak = av.map((n) => this.key(n)),
      bk = bv.map((n) => this.key(n));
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
      for (let x = 0; x < k; x++) ops.push([pos++, this.node(dels[x], ins[x]) ?? replace(dels[x], ins[x])]);
      for (let x = k; x < dels.length; x++) ops.push([pos++, deleteOf(dels[x], dataTag(inner(dels[x])))]);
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

  // string writes a !strdiff when the two share at least half their text at the
  // ends, a !replace otherwise. A folded string's parts are b's to keep, which
  // only a !replace does.
  string(a: Node, b: Node): Node | undefined {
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
}

// deleteOf writes the deletion of v, checking the tag it has.
function deleteOf(v: Node, tag: string | undefined): Node {
  const d = clone(inner(v));
  delete d.comment;
  return setTag(d, tag ? `!delete(${arg(tag)})` : "!delete");
}

// inHead puts an operation giving a value in the head comment the value has,
// where the patch keeps it.
function inHead(v: Node, op: Node): Node {
  const h = headLines(v);
  return h.length ? { type: "Comment", lines: h.slice(), values: [op] } : op;
}

// insertField writes a field's new value as a patch giving it: as itself, or,
// where it holds a tag which would read as an operation, as data under !raw.
function insertField(v: Node): Node {
  const iv = inner(v);
  const n = clone(iv);
  const hasOp = (m: Node): boolean => chainHasOp(m.tag) || (m.values ?? []).some(hasOp) || (m.fields ?? []).some(hasOp);
  const head = hasOp(iv) ? "!insert.raw" : "!insert";
  return inHead(v, setTag(n, tagCompose(head, [], iv.tag || undefined)));
}

// insertElem writes an element !arraydiff inserts, which it holds as data.
function insertElem(v: Node): Node {
  const iv = inner(v);
  const t = dataTag(iv);
  return inHead(v, setTag(clone(iv), t ? `!insert(${arg(t)})` : "!insert"));
}
