// Patching a document (docs/matchpatch.md, docs/diffpatch.md). A patch is a
// document: an object merges into an object field by field, an array patches an
// array by position, a scalar replaces, and a tag naming an operation runs the
// operation on the node it is at.

import {
  type Node,
  clone,
  nullNode,
  stringNode,
  intNode,
  arrayNode,
  objectNode,
  stripPresentation,
  tagArgs,
  tagLabels,
  tagCompose,
  tagHas,
  tagRemove,
  setTag,
  SparseArrayTag,
} from "./ir.ts";
import { stripComments, uncomment } from "./equal.ts";
import { TonyError } from "./errors.ts";
import {
  type Ctx,
  type Split,
  ops,
  splitChild,
  chainHasOp,
  rawEqual,
  get,
  fieldName,
  expandLet,
  commentOperand,
  asks,
  commentLines,
  setHead,
  setLine,
} from "./ops.ts";
import { matchWith, byteOrder } from "./match.ts";
import { keyOf } from "./keyed.ts";
import { encode } from "./encode.ts";
import { parse } from "./parse.ts";
import { pathOperand, fetchPath } from "./getpath.ts";
import { jsonPatch } from "./jsonpatch.ts";

export interface PatchOptions {
  // keep comments: the patch's where it has them, else the document's
  comments?: boolean;
  // !pipe's host: run cmd with input on its standard input and answer its
  // output. Without one, !pipe is refused.
  pipe?: (cmd: string, input: string) => string;
}

// patch answers doc patched by p, or undefined where the patch deletes the
// whole document. Neither argument is changed.
export function patch(doc: Node, p: Node, opts: PatchOptions = {}): Node | undefined {
  const ctx: Ctx = { comments: !!opts.comments, pipe: opts.pipe, data: false, root: doc };
  return answer(clone(doc), p, ctx);
}

// answer patches a copy of p into doc, which it may change, and leaves out the
// comments unless they are kept.
function answer(doc: Node, p: Node, ctx: Ctx, field?: string): Node | undefined {
  const res = doPatch(doc, clone(p), ctx, field);
  if (res && !ctx.comments) return stripComments(res);
  return res;
}

const absent = (): Node => nullNode();

function doPatch(doc: Node, p: Node, ctx: Ctx, field?: string): Node | undefined {
  const keep = ctx.comments;
  const commentOp = !ctx.data && splitChild(p).op === "comment";
  let docComment: Node | undefined;
  let patchComment: Node | undefined;
  if (!commentOp && doc.type === "Comment") {
    docComment = doc;
    doc = doc.values?.[0] ?? absent();
  }
  if (!commentOp && p.type === "Comment") {
    patchComment = p;
    p = p.values?.[0] ?? absent();
  }
  if (docComment || patchComment) {
    const res = doPatch(doc, p, ctx, field);
    if (!res || !keep) return res;
    let wrap = patchComment;
    if (!wrap) {
      // An operation writes what it writes; the document's comment does not come
      // back over it.
      if (!ctx.data && splitChild(p).op !== "") return res;
      wrap = docComment;
    }
    if (res.type === "Comment") return res;
    return { type: "Comment", lines: wrap!.lines?.slice() ?? [], values: [res] };
  }
  if (!ctx.data) {
    const s = splitChild(p);
    if (s.op !== "") {
      const res = patchOp(s, doc, ctx, field);
      if (res && s.pre !== "" && s.op !== "comment") setTag(res, restoreTag(s.pre, res.tag));
      return res;
    }
  }
  switch (p.type) {
    case "Object": {
      const on = otherKind(doc, p) ? absent() : doc;
      return withLineComment(objPatch(on, p, ctx), doc, p, keep);
    }
    case "Array": {
      const res: Node[] = [];
      const pv = p.values!;
      const extra = (from: number) => {
        for (let i = from; i < pv.length; i++) {
          const elt = pv[i];
          const r = answer(absent(), elt, ctx);
          if (!r) continue;
          const inner = uncomment(elt) ?? elt;
          if (splitChild(inner).op === "") setTag(uncomment(r) ?? r, inner.tag);
          res.push(r);
        }
      };
      if (doc.type !== "Array") {
        extra(0);
        return withLineComment(setTag(arrayNode(res), p.tag), doc, p, keep);
      }
      const dv = doc.values!;
      const n = Math.min(pv.length, dv.length);
      for (let i = 0; i < n; i++) {
        const r = answer(dv[i], pv[i], ctx);
        if (r) res.push(r);
      }
      extra(n);
      return withLineComment(setTag(arrayNode(res), mergedTag(doc, p)), doc, p, keep);
    }
    default:
      return clone(p);
  }
}

function withLineComment(res: Node, doc: Node, p: Node, keep: boolean): Node {
  if (!keep) return res;
  if (p.comment) res.comment = clone(p.comment);
  else if (doc.comment && !res.comment) res.comment = clone(doc.comment);
  return res;
}

// restoreTag puts back, in front of what an operation answered, the labels
// written before the operation that its answer does not carry.
function restoreTag(pre: string, tag: string | undefined): string {
  let t = tag ?? "";
  const labels = tagLabels(pre);
  for (let i = labels.length - 1; i >= 0; i--) {
    if (tagHas(t, labels[i].head)) continue;
    t = tagCompose(labels[i].head, labels[i].args, t || undefined);
  }
  return t;
}

function mergedTag(doc: Node, p: Node): string {
  const pt = stripPresentation(p.tag);
  if (!doc.tag) return pt;
  return tagCompose(doc.tag, [], pt || undefined);
}

const sparse = (n: Node) => tagHas(n.tag, SparseArrayTag);

// otherKind: a sparse array and an object which is not one are different
// things, and a patch of one kind applies to the other as to nothing.
function otherKind(doc: Node, p: Node): boolean {
  if (doc.type !== "Object" || p.type !== "Object") return false;
  if (sparse(p)) return !sparse(doc);
  return sparse(doc) && p.fields!.length > 0;
}

// objPatch merges the patch object p into doc. A document which is not an
// object merges as one with no fields, keeping its tag.
function objPatch(doc: Node, p: Node, ctx: Ctx): Node {
  const dfs = doc.type === "Object" ? doc.fields! : [];
  const dvs = doc.type === "Object" ? doc.values! : [];
  const want = new Map<string, Node>();
  // A merge key's place is after the field before it.
  const merges: { val: Node; after?: string }[] = [];
  const docMerges: { val: Node; after?: string }[] = [];
  let last: string | undefined;
  p.fields!.forEach((k, i) => {
    if (k.type === "Null") {
      merges.push({ val: p.values![i], after: last });
      return;
    }
    last = fieldName(k);
    want.set(last, p.values![i]);
  });
  const dst = new Map<string, Node>();
  last = undefined;
  dfs.forEach((k, i) => {
    if (k.type === "Null") {
      docMerges.push({ val: dvs[i], after: last });
      return;
    }
    const name = fieldName(k);
    last = name;
    const pv = want.get(name);
    if (!pv) {
      dst.set(name, dvs[i]);
      return;
    }
    want.delete(name);
    const r = answer(dvs[i], pv, ctx, name);
    if (r) dst.set(name, r);
  });
  for (const [name, pv] of want) {
    if (dst.has(name)) continue;
    const r = answer(absent(), pv, ctx, name);
    if (r) dst.set(name, r);
  }
  const tag = mergedTag(doc, p);
  if (merges.length === 0 && docMerges.length === 0) {
    if (sparse(p) || (doc.type === "Object" && sparse(doc))) return sparseResult(dst, tag);
    const keys = [...dst.keys()].sort(byteOrder);
    return setTag(
      objectNode(
        keys.map((k) => stringNode(k)),
        keys.map((k) => dst.get(k)!),
      ),
      tag,
    );
  }
  const fields: Node[] = [];
  const values: Node[] = [];
  let mi = 0;
  let dmi = 0;
  const before = (m: { after?: string }, k: string) => m.after === undefined || byteOrder(m.after, k) < 0;
  for (const k of [...dst.keys()].sort(byteOrder)) {
    for (; dmi < docMerges.length && before(docMerges[dmi], k); dmi++) {
      fields.push(nullNode());
      values.push(docMerges[dmi].val);
    }
    for (; mi < merges.length && before(merges[mi], k); mi++) {
      fields.push(nullNode());
      values.push(merges[mi].val);
    }
    fields.push(stringNode(k));
    values.push(dst.get(k)!);
  }
  for (; dmi < docMerges.length; dmi++) {
    fields.push(nullNode());
    values.push(docMerges[dmi].val);
  }
  for (; mi < merges.length; mi++) {
    fields.push(nullNode());
    values.push(merges[mi].val);
  }
  return setTag(objectNode(fields, values), tag);
}

function sparseResult(dst: Map<string, Node>, tag: string): Node {
  const entries: [bigint, Node][] = [];
  for (const [k, v] of dst) {
    if (!/^[0-9]+$/.test(k) || BigInt(k) > 4294967295n) throw new TonyError(`a sparse array cannot hold the key ${JSON.stringify(k)}`);
    entries.push([BigInt(k), v]);
  }
  entries.sort((a, b) => (a[0] < b[0] ? -1 : a[0] > b[0] ? 1 : 0));
  const rest = tagRemove(tag, SparseArrayTag);
  return objectNode(
    entries.map(([k]) => intNode(k)),
    entries.map(([, v]) => v),
    rest ? tagCompose(rest, [], SparseArrayTag) : SparseArrayTag,
  );
}

// ---- operations

function patchOp(s: Split, doc: Node, ctx: Ctx, field: string | undefined): Node | undefined {
  const { op, args } = s;
  const child = s.child!;
  const pf = (d: Node, p: Node, c: Ctx = ctx) => doPatch(d, p, c, field);
  const nargs = (...ok: number[]) => {
    if (!ok.includes(args.length)) throw new TonyError(`!${op} takes ${ok.join(" or ")} args, got ${args.length}`);
  };
  switch (op) {
    case "insert": {
      nargs(0, 1);
      const res = pf(absent(), child);
      if (!res) return undefined;
      if (args.length) res.tag = "!" + args[0];
      return res;
    }
    case "delete":
      nargs(0, 1);
      if (args.length && doc.tag !== "!" + args[0]) throw new TonyError(`!delete(${args[0]}): the document is tagged ${doc.tag ?? "nothing"}`);
      return undefined;
    case "replace": {
      nargs(0);
      if (child.type !== "Object") throw new TonyError("!replace expects an object");
      const from = get(child, "from");
      const to = get(child, "to");
      if (!from) throw new TonyError("!replace expects from:");
      if (!to) throw new TonyError("!replace expects to:");
      if (!rawEqual(doc, from)) throw new TonyError(`!replace: the document is not what from: says\n${show(doc)}`);
      return clone(to);
    }
    case "pass":
      return doc;
    case "raw":
      nargs(0);
      return pf(doc, child, { ...ctx, data: true });
    case "let":
      nargs(0);
      return pf(doc, expandLet(child));
    case "all":
      nargs(0);
      if (doc.type === "Object") {
        const fs: Node[] = [];
        const vs: Node[] = [];
        doc.fields!.forEach((k, i) => {
          const r = doPatch(doc.values![i], clone(child), ctx, fieldName(k));
          if (!r) return;
          fs.push(clone(k));
          vs.push(r);
        });
        return setTag(objectNode(fs, vs), doc.tag);
      }
      if (doc.type === "Array") {
        const vs: Node[] = [];
        for (const v of doc.values!) {
          const r = doPatch(v, clone(child), ctx);
          if (r) vs.push(r);
        }
        return setTag(arrayNode(vs), doc.tag);
      }
      return pf(doc, child);
    case "if": {
      nargs(0);
      if (child.type !== "Object") throw new TonyError("!if must be an object");
      const cond = get(child, "if");
      if (!cond) throw new TonyError("!if must have if:");
      const then = get(child, "then");
      const els = get(child, "else");
      if (!then && !els) throw new TonyError("!if must have then: or else: or both");
      const branch = matchWith(doc, cond, ctx, field) ? then : els;
      return branch ? pf(doc, branch) : doc;
    }
    case "field": {
      nargs(0, 2);
      if (args.length === 0) throw new TonyError("!field in a patch names from and to: !field(from,to)");
      const out = renameFields(doc, op, [[args[0], args[1]]]);
      return child.tag ? pf(out, child) : out;
    }
    case "rename": {
      nargs(0);
      if (child.type !== "Array") throw new TonyError("!rename must be applied to an array");
      const rs: [string, string][] = child.values!.map((v) => {
        const from = get(v, "from");
        const to = get(v, "to");
        if (!from || from.type !== "String") throw new TonyError("a renaming needs a string from:");
        if (!to || to.type !== "String") throw new TonyError("a renaming needs a string to:");
        return [from.string!, to.string!];
      });
      return renameFields(doc, op, rs);
    }
    case "dive":
      nargs(0);
      return dive(doc, child, ctx);
    case "embed": {
      nargs(1);
      const key = args[0];
      const embed = (n: Node): Node => {
        if (n.type === "Object" || n.type === "Array") {
          const res = clone(n);
          res.values = n.values!.map(embed);
          return res;
        }
        return n.type === "String" && n.string === key ? clone(doc) : n;
      };
      return embed(clone(child));
    }
    case "pipe": {
      nargs(0);
      if (child.type !== "String" || child.string!.trim() === "") throw new TonyError("!pipe needs a command");
      if (!ctx.pipe) throw new TonyError("!pipe has no host to run its command");
      const input = doc.type === "String" ? doc.string! : encode(stripComments(clone(doc)));
      let out: string;
      try {
        out = ctx.pipe(child.string!, input);
      } catch (e) {
        throw new TonyError(`!pipe ${JSON.stringify(child.string)}: ${(e as Error).message}`);
      }
      if (doc.type === "String") return stringNode(out);
      return parse(out) ?? nullNode();
    }
    case "key":
      return keyedPatch(args, child, doc, ctx);
    case "strdiff": {
      nargs(1);
      if (args[0] !== "true" && args[0] !== "false") throw new TonyError("!strdiff requires a boolean (multiline) argument");
      if (child.type !== "Object") throw new TonyError("!strdiff needs an object");
      if (doc.type !== "String") throw new TonyError(`!strdiff only applies to strings, got ${doc.type}`);
      const res = strPatch(doc, child, args[0] === "true");
      return retagFromDiff(doc, res, child, ctx);
    }
    case "arraydiff": {
      nargs(0);
      if (child.type !== "Object") throw new TonyError("!arraydiff needs an object");
      if (doc.type !== "Array") throw new TonyError(`!arraydiff only applies to arrays, got ${doc.type}`);
      return retagFromDiff(doc, arrayPatch(doc, child, ctx), child, ctx);
    }
    case "comment": {
      const c = commentOperand(child, args);
      let res = doc;
      if (c.value) {
        const next = pf(res, c.value);
        if (!next) return undefined;
        res = next;
      }
      if (asks(c.line)) res = setLine(res, commentLines(c.line));
      if (asks(c.head)) res = setHead(res, commentLines(c.head));
      return res;
    }
    case "addtag": {
      nargs(1);
      const res = underTagDiff(doc, child, ctx);
      return res ? setTag(res, "!" + args[0]) : undefined;
    }
    case "rmtag": {
      nargs(1);
      const res = underTagDiff(doc, child, ctx);
      if (!res) return undefined;
      let t = res.tag;
      for (const l of tagLabels("!" + args[0])) t = tagRemove(t, l.head);
      return setTag(res, t);
    }
    case "get-path":
    case "list-path":
      // The value is what results; it is not applied as a patch.
      return fetchPath(pathOperand(op, child, args), doc, ctx.root);
    case "json-patch":
      return jsonPatch(doc, child, args);
    case "nullify": {
      if (args.length) throw new TonyError(`nullify op has no args, got [${args.join(" ")}]`);
      // A new null with the document's tag and line comment.
      const res = nullNode(doc.tag);
      if (doc.comment) res.comment = clone(doc.comment);
      return res;
    }
    case "quote":
      if (args.length) throw new TonyError(`quote op expects no args, got [${args.join(" ")}]`);
      // A string is already its text; anything else is written as Tony.
      if (doc.type === "String") return doc;
      return stringNode(encode(stripComments(clone(doc))));
    case "unquote": {
      if (args.length) throw new TonyError(`unquote op expects no args, got [${args.join(" ")}]`);
      if (doc.type !== "String") throw new TonyError(`unquote requires a string, got ${doc.type}`);
      const res = parse(doc.string!);
      if (!res) throw new TonyError("unquote: empty input");
      return res;
    }
    case "retag": {
      nargs(2);
      if (doc.tag !== "!" + args[0]) throw new TonyError(`!retag: the document is tagged ${doc.tag ?? "nothing"}, not !${args[0]}`);
      const res = underTagDiff(doc, child, ctx);
      return res ? setTag(res, "!" + args[1]) : undefined;
    }
  }
  if (ops[op] === "match") throw new TonyError(`cannot patch with !${op} operation`);
  throw new Error(`!${op} is not implemented in a patch`);
}

function show(n: Node): string {
  try {
    return encode(stripComments(clone(n)));
  } catch {
    return n.type;
  }
}

function underTagDiff(doc: Node, child: Node, ctx: Ctx): Node | undefined {
  if (child.type === "Null" && !chainHasOp(child.tag)) return clone(doc);
  return doPatch(doc, child, ctx);
}

// retagFromDiff gives a string or array patched by a diff the document's tag,
// then the tag change the diff's own tag carries, if any.
function retagFromDiff(doc: Node, res: Node, child: Node, ctx: Ctx): Node | undefined {
  setTag(res, doc.tag);
  for (const l of tagLabels(child.tag)) {
    if (l.head === "!addtag" || l.head === "!rmtag" || l.head === "!retag") {
      return doPatch(res, nullNode(tagCompose(l.head, l.args)), ctx);
    }
  }
  return res;
}

function renameFields(doc: Node, op: string, rs: [string, string][]): Node {
  if (doc.type !== "Object") throw new TonyError(`!${op}: cannot rename fields in a ${doc.type}`);
  const to = new Map<string, string>();
  for (const [f, t] of rs) {
    if (to.has(f)) throw new TonyError(`!${op}: ${JSON.stringify(f)} is renamed twice, to ${JSON.stringify(to.get(f))} and to ${JSON.stringify(t)}`);
    to.set(f, t);
  }
  const held = new Map<string, string>();
  const from = new Set<string>();
  const fields = doc.fields!.map((k) => {
    const key = clone(k);
    if (k.type === "String") {
      from.add(k.string!);
      const t = to.get(k.string!);
      if (t !== undefined) key.string = t;
      const prev = held.get(key.string!);
      if (prev !== undefined) throw new TonyError(`!${op}: ${JSON.stringify(prev)} and ${JSON.stringify(k.string)} would both be ${JSON.stringify(key.string)}`);
      held.set(key.string!, k.string!);
    }
    return key;
  });
  for (const [f, t] of rs) {
    if (!from.has(f)) throw new TonyError(`!${op}: there is no ${JSON.stringify(f)} to rename to ${JSON.stringify(t)}`);
  }
  return setTag(objectNode(fields, doc.values!), doc.tag);
}

// dive patches every node of doc, the deepest first, with each of child's
// {match, patch} whose match it matches.
function dive(doc: Node, child: Node, ctx: Ctx): Node | undefined {
  if (child.type !== "Array") throw new TonyError("!dive expects a list");
  const steps = child.values!.map((v) => {
    if (v.type !== "Object") throw new TonyError("!dive expects a list of objects");
    const p = get(v, "patch");
    if (!p) throw new TonyError("!dive: field 'patch' is required");
    return { match: get(v, "match"), patch: p };
  });
  const apply = (n: Node, field: string | undefined): Node | undefined => {
    let cur: Node | undefined = n;
    for (const s of steps) {
      if (s.match && !matchWith(cur!, s.match, ctx, field)) continue;
      cur = doPatch(cur!, clone(s.patch), ctx, field);
      if (!cur) return undefined;
    }
    return cur;
  };
  const walk = (n: Node, field: string | undefined): Node | undefined => {
    if (n.type === "Object") {
      const fs: Node[] = [];
      const vs: Node[] = [];
      n.fields!.forEach((k, i) => {
        const v = walk(n.values![i], k.type === "String" ? k.string : undefined);
        if (!v) return;
        fs.push(clone(k));
        vs.push(v);
      });
      return apply(setTag(objectNode(fs, vs), n.tag), field);
    }
    if (n.type === "Array") {
      const vs: Node[] = [];
      for (const v of n.values!) {
        const r = walk(v, undefined);
        if (r) vs.push(r);
      }
      return apply(setTag(arrayNode(vs), n.tag), field);
    }
    return apply(n, field);
  };
  return walk(doc, undefined);
}

function keyedPatch(args: string[], child: Node, doc: Node, ctx: Ctx): Node {
  if (args.length > 1) throw new TonyError(`!key expects 1 arg (the key's path), got ${args.length}`);
  const key = args[0] ?? "";
  if (child.type !== "Array") throw new TonyError(`!key(${key}) needs a list, got ${child.type}`);
  const byKey = new Map<string, Node>();
  child.values!.forEach((item, i) => {
    const k = keyOf(item, key);
    if (k === undefined) {
      const u = uncomment(item);
      const have = u && u.type === "Object" && u.fields!.length ? ` (it has ${u.fields!.map(fieldName).join(", ")})` : "";
      throw new TonyError(`!key(${key}): patch element ${i} has no ${JSON.stringify(key)} to merge by${have}; a keyed-list element without its key matches nothing and cannot be placed`);
    }
    byKey.set(k, item);
  });
  const res: Node[] = [];
  for (const d of doc.type === "Array" ? doc.values! : []) {
    const k = keyOf(d, key);
    const p = k === undefined ? undefined : byKey.get(k);
    if (!p) {
      res.push(d);
      continue;
    }
    byKey.delete(k!);
    const r = doPatch(d, p, ctx);
    if (r) res.push(r);
  }
  for (const k of [...byKey.keys()].sort(byteOrder)) {
    const r = doPatch(absent(), byKey.get(k)!, ctx);
    if (r) res.push(r);
  }
  return setTag(arrayNode(res), doc.type === "Array" ? doc.tag : child.tag);
}

// intKeys reads a diff's int-keyed object as index -> op, refusing other keys.
function intKeys(p: Node, what: string): Map<number, Node> {
  const m = new Map<number, Node>();
  p.fields!.forEach((k, i) => {
    if (k.type !== "Number" || k.int === undefined) throw new TonyError(`${what}: the key ${fieldName(k) || k.type} is not an index`);
    if (k.int < 0n || k.int > 4294967295n) throw new TonyError(`${what}: int key ${k.int} is outside the 32-bit index range`);
    m.set(Number(k.int), p.values![i]);
  });
  return m;
}

// strPatch applies a !strdiff: at each key, counted in the units of the
// result so far, a !delete, !insert or !replace of text.
function strPatch(doc: Node, p: Node, multiLine: boolean): Node {
  const split = (s: string) => (multiLine ? s.split("\n") : Array.from(s));
  const join = (u: string[]) => u.join(multiLine ? "\n" : "");
  const unit = multiLine ? "line" : "rune";
  const ops = intKeys(p, "!strdiff");
  const units = split(doc.string!);
  const res: string[] = [];
  let fi = 0;
  let di = 0;
  const prefix = (want: string[]) => want.length <= units.length - fi && want.every((u, i) => units[fi + i] === u);
  const unexpected = (key: number, want: string) =>
    new TonyError(`!strdiff: unexpected text ${JSON.stringify(join(units.slice(fi, fi + split(want).length)))} at key ${key}, expected ${JSON.stringify(want)}`);
  for (const key of [...ops.keys()].sort((a, b) => a - b)) {
    const op = uncomment(ops.get(key)!)!;
    if (key < di) throw new TonyError(`invalid !strdiff: key ${key} is inside the operation before it, which runs to ${di}`);
    const n = key - di;
    if (n > units.length - fi) throw new TonyError(`invalid !strdiff: key ${key} reaches ${unit} ${fi + n} of ${units.length}`);
    res.push(...units.slice(fi, fi + n));
    fi += n;
    di = key;
    const head = op.tag ? tagArgs(op.tag).head : "";
    switch (head) {
      case "!delete": {
        if (op.type !== "String") throw new TonyError(`invalid !strdiff, got type ${op.type}`);
        const gone = split(op.string!);
        if (!prefix(gone)) throw unexpected(key, op.string!);
        fi += gone.length;
        di += gone.length;
        break;
      }
      case "!replace": {
        if (op.type !== "Object") throw new TonyError(`invalid !strdiff, got type ${op.type}`);
        const to = get(op, "to");
        const from = get(op, "from");
        if (!to) throw new TonyError("invalid !strdiff, missing 'to:' under !replace");
        if (!from) throw new TonyError("invalid !strdiff, missing 'from:' under !replace");
        const was = split(from.string ?? ""),
          now = split(to.string ?? "");
        if (!prefix(was)) throw unexpected(key, from.string ?? "");
        res.push(...now);
        fi += was.length;
        di += Math.max(was.length, now.length);
        break;
      }
      case "!insert": {
        if (op.type !== "String") throw new TonyError(`invalid !strdiff, got type ${op.type}`);
        const added = split(op.string!);
        res.push(...added);
        di += added.length;
        break;
      }
      default:
        throw new TonyError(`unexpected tag in !strdiff: ${head || "none"}`);
    }
  }
  res.push(...units.slice(fi));
  return stringNode(join(res));
}

// withCommentOf puts val in the head comments op was wrapped in.
function withCommentOf(commented: Node, val: Node): Node {
  if (commented.type !== "Comment" || commented.values?.length !== 1) return val;
  const res: Node = { type: "Comment", lines: commented.lines?.slice() ?? [], values: [withCommentOf(commented.values[0], val)] };
  if (commented.tag) res.tag = commented.tag;
  return res;
}

// arrayPatch applies an !arraydiff: keys are indices of the result so far; an
// element no key names is kept; !delete and !replace check the element they
// remove, !insert adds one, anything else patches the element there.
function arrayPatch(doc: Node, p: Node, ctx: Ctx): Node {
  const byIndex = intKeys(p, "!arraydiff");
  const dv = doc.values!;
  const res: Node[] = [];
  let fi = 0;
  let di = 0;
  let count = 0;
  const overrun = (what: string) => new TonyError(`invalid !arraydiff: ${what} at key ${di} reaches element ${fi} of ${dv.length}`);
  while (count <= byIndex.size) {
    const commented = byIndex.get(di);
    if (!commented) {
      if (count === byIndex.size) {
        res.push(...dv.slice(fi));
        break;
      }
      if (fi >= dv.length) throw overrun("unchanged element");
      res.push(dv[fi]);
      fi++;
      di++;
      continue;
    }
    count++;
    const op = uncomment(commented) ?? nullNode();
    const s = splitChild(op);
    const rest = s.child?.tag ?? "";
    let replTag = "";
    if (s.args.length === 1) replTag = "!" + s.args[0];
    else if (tagHas(rest, "!raw")) replTag = tagRemove(rest, "!raw");
    if (s.pre !== "") replTag = replTag === "" ? s.pre : tagCompose(replTag, [], s.pre);
    switch (s.op) {
      case "delete": {
        if (fi >= dv.length) throw overrun("delete");
        if (!rawEqual(dv[fi], setTag(clone(op), replTag))) throw new TonyError(`cannot patch, unexpected value at element ${fi}`);
        fi++;
        di++;
        break;
      }
      case "replace": {
        if (op.type !== "Object") throw new TonyError(`invalid !arraydiff, got type ${op.type}`);
        const to = get(op, "to");
        const from = get(op, "from");
        if (!to) throw new TonyError("invalid !arraydiff, missing 'to:' under !replace");
        if (!from) throw new TonyError("invalid !arraydiff, missing 'from:' under !replace");
        if (fi >= dv.length) throw overrun("replace");
        if (!rawEqual(dv[fi], from)) throw new TonyError(`cannot patch, unexpected value at element ${fi}`);
        res.push(withCommentOf(commented, clone(to)));
        di++;
        fi++;
        break;
      }
      case "insert":
        res.push(withCommentOf(commented, setTag(clone(op), replTag)));
        di++;
        break;
      default: {
        if (fi >= dv.length) throw overrun("patch");
        const r = doPatch(dv[fi], commented, ctx);
        if (r) res.push(r);
        di++;
        fi++;
      }
    }
  }
  return arrayNode(res);
}
