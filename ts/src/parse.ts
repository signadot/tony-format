// The Tony parser: tokens to IR.
//
// Block structure is read from each token's line and indent. A block object at
// indent I has its keys at I; the value after `key:` continues on later lines
// at I+2, or as a block list whose `- ` is at I; the value after a `- ` at I
// continues at I+2. Brackets carry their own extent: inside them line breaks
// and indentation mean nothing (except to a block literal or a folded string,
// which the lexer has read already), and a bracketed value may start at any
// column.

import { type Token, type Kind, lex, TonyError, radixLiteral } from "./lex.ts";
import {
  type Node,
  BracketTag,
  ExpTag,
  HexTag,
  OctTag,
  BinTag,
  SparseArrayTag,
  tagCompose,
  tagRemove,
  keyName,
} from "./ir.ts";
import { attachComments, Recorder } from "./comments.ts";
import { uncomment } from "./equal.ts";

export interface ParseOptions {
  // keep comments (docs/ir.md, Comments); they are dropped otherwise
  comments?: boolean;
}

// parse reads one document. A document holding no value -- empty, blank or only
// comments -- answers undefined. Anything else it cannot read is refused with a
// TonyError.
export function parse(src: string, opts: ParseOptions = {}): Node | undefined {
  let toks = lex(src);
  while (toks.length && toks[0].kind === "docsep") toks = toks.slice(1);
  const p = new Parser(toks, !!opts.comments);
  return p.document();
}

// Where a value sits: what introduced it, and the indents its continuation may
// take on later lines.
interface Place {
  // the token which introduced the value (a ':' or '- '), or undefined at the
  // document's root
  intro?: Token;
  // indent of a block object, or a scalar, starting on a later line
  indent: number;
  // indent of a block list's '- ' starting on a later line
  dash: number;
  // what to call a missing value
  what: "colon" | "dash" | "root";
}

const keyKinds = new Set<Kind>(["literal", "string", "int", "merge"]);
const scalarKinds = new Set<Kind>(["literal", "string", "int", "float", "null", "true", "false", "mlit"]);

class Parser {
  toks: Token[];
  i = 0;
  // what the comment pass needs to know, when comments are kept
  rec: Recorder | undefined;

  constructor(toks: Token[], comments: boolean) {
    this.toks = toks;
    this.rec = comments ? new Recorder() : undefined;
  }

  fail(msg: string, t?: Token): never {
    throw new TonyError(msg, t?.line, t?.col);
  }

  // peek answers the next token which is not a comment.
  peek(from = this.i): Token | undefined {
    for (let j = from; j < this.toks.length; j++) {
      if (this.toks[j].kind !== "comment") return this.toks[j];
    }
    return undefined;
  }

  peekIndex(from = this.i): number {
    let j = from;
    while (j < this.toks.length && this.toks[j].kind === "comment") j++;
    return j;
  }

  // next consumes the next non-comment token, stepping over comments.
  next(): Token {
    this.i = this.peekIndex();
    return this.toks[this.i++];
  }

  document(): Node | undefined {
    const t = this.peek();
    if (!t) return undefined;
    const root: Place = { indent: 0, dash: 0, what: "root" };
    const v = this.value(root, undefined);
    const rest = this.peek();
    if (rest) this.fail(`unexpected ${describe(rest)} after the document's value`, rest);
    if (this.rec) return attachComments(v, this.toks, this.rec);
    return v;
  }

  // startsLine: t starts on a later line than the token before it.
  startsLine(t: Token, before: Token | undefined): boolean {
    return before === undefined ? true : t.line > before.endLine;
  }

  // missing raises the error for a value position with nothing in it.
  missing(place: Place, at?: Token): never {
    switch (place.what) {
      case "colon":
        this.fail("a ':' must be followed by a value: write `null` for a null, or drop the ':' inside {} to write a key set", place.intro);
      case "dash":
        this.fail("a '- ' must be followed by a value: write `- null` for a null element", place.intro);
      default:
        this.fail("a tag must be followed by a value: write `!t null` for a tagged null", at);
    }
  }

  // value reads the block value at a place. before is the token the value
  // follows (the ':', the '- ', or a tag), which says whether it starts on the
  // same line.
  value(place: Place, before: Token | undefined, tag?: Token): Node {
    const t = this.peek();
    if (!t) {
      if (tag) this.fail("a tag must be followed by a value: write `!t null` for a tagged null", tag);
      this.missing(place);
    }
    const later = this.startsLine(t, before);
    if (later && before !== undefined) {
      if (t.kind === "{" || t.kind === "[") {
        // a bracket is the value whatever its column
      } else if (t.indent !== (t.kind === "dash" ? place.dash : place.indent)) {
        if (t.indent > place.indent) this.fail(`${describe(t)} indented too far`, t);
        if (tag) this.fail("a tag must be followed by a value: write `!t null` for a tagged null", tag);
        this.missing(place, t);
      }
    } else if (later && t.indent !== 0 && t.kind !== "{" && t.kind !== "[") {
      this.fail(`the document's value is indented`, t);
    }
    switch (t.kind) {
      case "tag": {
        if (tag) this.fail(`two tags on one node, ${tag.text} and ${t.text}: tags compose with '.', as ${tag.text}.${t.text.slice(1)}`, t);
        this.next();
        const v = this.value(place, t, t);
        this.rec?.introduces(t, v);
        return v;
      }
      case "{":
      case "[":
        return this.bracketed(tag);
      case "dash":
        return this.blockArray(place.dash, tag);
      default:
        break;
    }
    if (keyKinds.has(t.kind)) {
      const ci = this.peekIndex(this.peekIndex() + 1);
      const c = this.toks[ci];
      if (c && c.kind === "colon" && c.line === t.endLine) {
        if (t.parts) this.fail("a folded string cannot be a key", t);
        return this.blockObject(place.indent, tag);
      }
    }
    if (scalarKinds.has(t.kind)) {
      this.next();
      return this.scalar(t, tag);
    }
    this.fail(`${describe(t)} cannot start a value`, t);
  }

  scalar(t: Token, tag?: Token): Node {
    let n: Node;
    switch (t.kind) {
      case "null":
        n = { type: "Null" };
        break;
      case "true":
      case "false":
        n = { type: "Bool", bool: t.kind === "true" };
        break;
      case "literal":
      case "string":
      case "mlit":
        n = { type: "String", string: t.value! };
        if (t.parts) n.lines = t.parts.slice();
        break;
      case "int":
      case "float":
        n = numberNode(t);
        break;
      default:
        this.fail(`${describe(t)} is not a value`, t);
    }
    if (tag) n.tag = n.tag ? tagCompose(n.tag, [], tag.text) : tag.text;
    this.note(n, t, t, tag);
    return n;
  }

  // note records where a node's text began and ended, for the comment pass.
  note(n: Node, start: Token, end: Token, tag?: Token) {
    this.rec?.node(n, start, end, tag);
  }

  blockObject(indent: number, tag?: Token): Node {
    const fields: Node[] = [];
    const values: Node[] = [];
    const keyToks: Token[] = [];
    const startTok = this.peek()!;
    let last: Token = startTok;
    for (;;) {
      const k = this.next();
      if (!keyKinds.has(k.kind)) this.fail(`${describe(k)} is not a key`, k);
      if (k.parts) this.fail("a folded string cannot be a key", k);
      const colon = this.next();
      if (!colon || colon.kind !== "colon" || colon.line !== k.endLine) this.fail(`key ${k.text} not followed by ':'`, k);
      fields.push(keyNode(k, this));
      keyToks.push(k);
      // A block list under a key has its '- ' at the key's indent: the marker is
      // the indentation (docs/tony.md, Indentation).
      const place: Place = { intro: colon, indent: indent + 2, dash: indent, what: "colon" };
      const v = this.value(place, colon);
      values.push(v);
      this.rec?.introduces(colon, v);
      if (fields.length > 1) this.rec?.introduces(k, v);
      last = this.lastConsumed();
      const n = this.peek();
      if (!n) break;
      if (!this.startsLine(n, last)) this.fail(`unexpected ${describe(n)} after a value`, n);
      if (n.indent < indent) break;
      if (n.indent > indent) this.fail(`${describe(n)} indented too far`, n);
      if (n.kind === "dash") this.fail("a '- ' where a key goes", n);
      if (!keyKinds.has(n.kind)) {
        if (n.kind === "tag") this.fail("a key cannot carry a tag", n);
        this.fail(`${describe(n)} is not a key`, n);
      }
    }
    const obj = makeObject(fields, values, keyToks, tag ? tag.text : undefined, this);
    this.note(obj, startTok, last, tag);
    return obj;
  }

  lastConsumed(): Token {
    let j = this.i - 1;
    while (j > 0 && this.toks[j].kind === "comment") j--;
    return this.toks[j];
  }

  blockArray(dash: number, tag?: Token): Node {
    const values: Node[] = [];
    const startTok = this.peek()!;
    let last: Token = startTok;
    for (;;) {
      const d = this.next();
      if (d.kind !== "dash") this.fail(`${describe(d)} where a '- ' goes`, d);
      const place: Place = { intro: d, indent: dash + 2, dash: dash + 2, what: "dash" };
      const v = this.value(place, d);
      values.push(v);
      if (values.length > 1) this.rec?.introduces(d, v);
      last = this.lastConsumed();
      const n = this.peek();
      if (!n) break;
      if (!this.startsLine(n, last)) this.fail(`unexpected ${describe(n)} after an element`, n);
      if (n.indent < dash) break;
      if (n.indent > dash) this.fail(`${describe(n)} indented too far`, n);
      if (n.kind !== "dash") break;
    }
    const arr: Node = { type: "Array", values };
    if (tag) arr.tag = tag.text;
    this.note(arr, startTok, last, tag);
    return arr;
  }

  // bracketed reads a {...} or [...] value; inside, lines mean nothing.
  bracketed(tag?: Token): Node {
    const open = this.next();
    const t = tag ? tagCompose(BracketTag, [], tag.text) : BracketTag;
    if (open.kind === "{") return this.bracketObject(open, t, tag);
    return this.bracketArray(open, t, tag);
  }

  bracketObject(open: Token, tag: string, tagTok?: Token): Node {
    const fields: Node[] = [];
    const values: Node[] = [];
    const keyToks: Token[] = [];
    let comma = false; // a ',' has followed the last entry
    for (;;) {
      const t = this.next();
      if (!t) this.fail("'{' not closed", open);
      if (t.kind === "}") {
        const obj = makeObject(fields, values, keyToks, tag, this);
        this.note(obj, open, t, tagTok);
        return obj;
      }
      if (t.kind === ",") {
        if (fields.length === 0 || comma) this.fail("a ',' with no entry before it", t);
        comma = true;
        continue;
      }
      if (t.kind === "tag") this.fail("a key cannot carry a tag", t);
      if (!keyKinds.has(t.kind) || t.parts) this.fail(`${describe(t)} is not a key`, t);
      comma = false;
      fields.push(keyNode(t, this));
      keyToks.push(t);
      const n = this.peek();
      if (n && n.kind === "colon" && n.line === t.endLine) {
        this.next();
        const v = this.bracketValue(n, "}");
        values.push(v);
        this.rec?.introduces(t, v);
        this.rec?.introduces(n, v);
        continue;
      }
      // A key set: the key alone is a key with a null value, and a tag written
      // after it on its line is that null's.
      if (n && n.kind === "tag" && n.line === t.endLine) {
        this.next();
        const v: Node = { type: "Null", tag: n.text };
        this.note(v, n, n);
        values.push(v);
        this.rec?.introduces(t, v);
        this.rec?.introduces(n, v);
        continue;
      }
      const v: Node = { type: "Null" };
      this.note(v, t, t);
      values.push(v);
      this.rec?.introduces(t, v);
    }
  }

  bracketArray(open: Token, tag: string, tagTok?: Token): Node {
    const values: Node[] = [];
    let comma = false;
    for (;;) {
      const t = this.peek();
      if (!t) this.fail("'[' not closed", open);
      if (t.kind === "]") {
        this.next();
        const arr: Node = { type: "Array", values, tag };
        this.note(arr, open, t, tagTok);
        return arr;
      }
      if (t.kind === ",") {
        this.next();
        if (values.length === 0 || comma) this.fail("a ',' with no element before it", t);
        comma = true;
        continue;
      }
      comma = false;
      values.push(this.bracketValue(undefined, "]"));
      const n = this.peek();
      if (n && n.kind === "colon") this.fail("a key in a bracketed list", n);
    }
  }

  // bracketValue reads a value inside brackets.
  bracketValue(colon: Token | undefined, close: "}" | "]"): Node {
    let t = this.peek();
    let tag: Token | undefined;
    if (t && t.kind === "tag") {
      tag = this.next();
      t = this.peek();
      // A tag which ends a bracketed value is the tag of a null.
      if (t && (t.kind === "," || t.kind === "}" || t.kind === "]")) {
        const v: Node = { type: "Null", tag: tag.text };
        this.note(v, tag, tag);
        this.rec?.introduces(tag, v);
        return v;
      }
      if (t && t.kind === "tag") this.fail(`two tags on one node, ${tag.text} and ${t.text}`, t);
    }
    if (!t) this.fail(`'${close === "}" ? "{" : "["}' not closed`);
    let v: Node | undefined;
    if (t.kind === "{" || t.kind === "[") v = this.bracketed(tag);
    else if (scalarKinds.has(t.kind)) {
      this.next();
      v = this.scalar(t, tag);
    }
    if (v) {
      if (tag) this.rec?.introduces(tag, v);
      return v;
    }
    if (colon && (t.kind === "," || t.kind === "}")) {
      this.fail("a ':' must be followed by a value: write `null` for a null, or drop the ':' to write a key set", colon);
    }
    if (t.kind === "dash") this.fail("a '- ' under brackets", t);
    this.fail(`${describe(t)} cannot start a value`, t);
  }
}

function describe(t: Token): string {
  switch (t.kind) {
    case "comment":
      return "a comment";
    case "dash":
      return "'- '";
    default:
      return JSON.stringify(t.text);
  }
}

function numberNode(t: Token): Node {
  const s = t.text;
  if (t.kind === "float") {
    const f = Number(s);
    const n: Node = Number.isFinite(f) ? { type: "Number", float: f } : { type: "Number", number: s };
    if (/[eE]/.test(s)) n.tag = ExpTag;
    return n;
  }
  const r = radixLiteral(s);
  if (!r) return { type: "Number", int: BigInt(s) };
  const prefix = r.base === 16 ? "0x" : r.base === 8 ? "0o" : "0b";
  let v = BigInt(prefix + r.digits);
  if (s.startsWith("-")) v = -v;
  return { type: "Number", int: v, tag: r.base === 16 ? HexTag : r.base === 8 ? OctTag : BinTag };
}

function keyNode(t: Token, p: Parser): Node {
  let k: Node;
  switch (t.kind) {
    case "literal":
    case "string":
      k = { type: "String", string: t.value! };
      break;
    case "merge":
      k = { type: "Null" };
      break;
    case "int": {
      // A key cannot carry a tag, so an int key is base-10; and it is a sparse
      // array's index, 32 bits wide (docs/tony.md, Sparse Arrays).
      if (!/^[0-9]+$/.test(t.text)) p.fail(`bad int key ${t.text}: an int key is base-10 and not negative`, t);
      const v = BigInt(t.text);
      if (v > 4294967295n) p.fail(`bad int key ${t.text}: above the 32-bit sparse array index`, t);
      k = { type: "Number", int: v };
      break;
    }
    default:
      p.fail(`${describe(t)} is not a key`, t);
  }
  return k;
}

function makeObject(fields: Node[], values: Node[], keyToks: Token[], tag: string | undefined, p: Parser): Node {
  const seen = new Set<string>();
  let kind: "string" | "int" | undefined;
  for (let i = 0; i < fields.length; i++) {
    const f = fields[i];
    // A merge key takes a string (docs/tony.md, String merge keys).
    if (f.type === "Null") {
      const v = uncomment(values[i]);
      if (!v || v.type !== "String") p.fail(`a merge key takes a string, got ${v ? v.type : "a comment"}`, keyToks[i]);
    }
    const name = keyName(f);
    if (name !== undefined) {
      if (seen.has(name)) {
        p.fail(`duplicate key ${f.type === "String" ? JSON.stringify(f.string) : f.int!.toString()} in object`, keyToks[i]);
      }
      seen.add(name);
    }
    const k = f.type === "Number" ? "int" : "string";
    if (kind === undefined) kind = k;
    else if (kind !== k) p.fail("mixed key types in an object", keyToks[i]);
  }
  if (kind !== "int") {
    const o: Node = { type: "Object", fields, values };
    if (tag) o.tag = tag;
    return o;
  }
  // An int keyed object is a sparse array, held in key order.
  const idx = fields.map((_, i) => i).sort((a, b) => (fields[a].int! < fields[b].int! ? -1 : fields[a].int! > fields[b].int! ? 1 : 0));
  const o: Node = { type: "Object", fields: idx.map((i) => fields[i]), values: idx.map((i) => values[i]) };
  const rest = tagRemove(tag, SparseArrayTag);
  o.tag = rest ? tagCompose(rest, [], SparseArrayTag) : SparseArrayTag;
  return o;
}
