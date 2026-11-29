// The Tony encoder: IR to text which reads back as the same value.
//
// Block style unless a node carries !bracket (or has no block form: an empty
// object or array); below a bracket everything is bracketed. A string holding a
// newline is a block literal where one can hold it, a string with its folded
// parts recorded is written folded, and anything else is a literal where one
// reads back as the string, and quoted where not.

import { type Node, BracketTag, LiteralTag, HexTag, OctTag, BinTag, ExpTag, stripPresentation, tagHas } from "./ir.ts";
import { literalRun, digitLeadingString } from "./lex.ts";
import { TonyError } from "./errors.ts";

export interface EncodeOptions {
  // write the comments the IR holds; they are left out otherwise
  comments?: boolean;
}

export function encode(n: Node, opts: EncodeOptions = {}): string {
  const w = new Writer(!!opts.comments);
  w.root(n);
  return w.finish();
}

// ---- scalars ----

// needsQuote: v written bare would not read back as the string v.
export function needsQuote(v: string): boolean {
  if (v === "") return true;
  const r = literalRun(v, 0);
  if (r.err || r.end !== v.length) return true;
  const c = v[0];
  if ((c >= "0" && c <= "9") || (c === "-" && v.length > 1 && v[1] >= "0" && v[1] <= "9")) {
    const d = c === "-" ? v.slice(1) : v;
    if (/^[0-9]+(\.[0-9]+)?([eE][-+]?[0-9]+)?$/.test(d)) return true;
    return !digitLeadingString(v);
  }
  if (c === "<" || c === ">" || c === "|") return true;
  if (v.startsWith("---")) return true;
  return v === "true" || v === "false" || v === "null" || v === "-";
}

// quote writes v quoted, with the quote character needing fewer escapes ('"'
// on a tie).
export function quote(v: string): string {
  let ndq = 0,
    nsq = 0;
  for (const c of v) {
    if (c === '"') ndq++;
    else if (c === "'") nsq++;
  }
  const q = nsq >= ndq ? '"' : "'";
  let out = q;
  for (const r of v) {
    switch (r) {
      case q:
        out += "\\" + q;
        break;
      case "\\":
        out += "\\\\";
        break;
      case "\b":
        out += "\\b";
        break;
      case "\f":
        out += "\\f";
        break;
      case "\n":
        out += "\\n";
        break;
      case "\r":
        out += "\\r";
        break;
      case "\t":
        out += "\\t";
        break;
      default: {
        const cp = r.codePointAt(0)!;
        if (cp < 0x20 || (cp >= 0x7f && cp < 0xa0) || cp === 0xfffd || (cp >= 0xd800 && cp < 0xe000)) {
          out += "\\u" + cp.toString(16).padStart(4, "0");
        } else out += r;
      }
    }
  }
  return out + q;
}

function stringText(v: string): string {
  return needsQuote(v) ? quote(v) : v;
}

function tidyExp(v: string): string {
  const i = v.search(/[eE]/);
  if (i < 0) return v;
  const mant = v.slice(0, i);
  let exp = v.slice(i + 1);
  const neg = exp.startsWith("-");
  exp = exp.replace(/^[-+]/, "").replace(/^0+/, "") || "0";
  return mant + "e" + (neg ? "-" : "") + exp;
}

function floatText(f: number, exp: boolean): string {
  if (!Number.isFinite(f)) throw new TonyError(`${f} has no number syntax`);
  // -0 is a float of its own (docs/ir.md writes it "-0"), and String drops its sign.
  if (Object.is(f, -0)) return exp ? "-0e0" : "-0.0";
  if (exp) return tidyExp(f.toExponential());
  if (f === 0) return "0.0";
  let v = String(f);
  if (!/[.eE]/.test(v)) v += ".0";
  return tidyExp(v);
}

function intText(n: Node): string {
  const i = n.int!;
  const radix = (base: number, prefix: string) => (i < 0n ? "-" + prefix + (-i).toString(base) : prefix + i.toString(base));
  if (tagHas(n.tag, HexTag)) return radix(16, "0x");
  if (tagHas(n.tag, OctTag)) return radix(8, "0o");
  if (tagHas(n.tag, BinTag)) return radix(2, "0b");
  return i.toString();
}

function scalarText(n: Node): string {
  switch (n.type) {
    case "Null":
      return "null";
    case "Bool":
      return n.bool ? "true" : "false";
    case "Number":
      if (n.int !== undefined) return intText(n);
      if (n.float !== undefined) return floatText(n.float, tagHas(n.tag, ExpTag));
      if (n.number !== undefined) return n.number;
      throw new TonyError("a number with no value");
    case "String":
      return stringText(n.string ?? "");
    default:
      throw new TonyError(`${n.type} is not a scalar`);
  }
}

// blockLiteralOK: v can be written as a block literal. Its lines are written
// raw, so a control character other than a tab cannot be in one.
function blockLiteralOK(v: string): boolean {
  if (!v.includes("\n")) return false;
  for (const r of v) {
    const cp = r.codePointAt(0)!;
    if (r === "\n" || r === "\t") continue;
    if (cp < 0x20 || (cp >= 0x7f && cp < 0xa0) || cp === 0xfffd || (cp >= 0xd800 && cp < 0xe000)) return false;
  }
  return true;
}

function isFolded(n: Node): boolean {
  return n.type === "String" && !!n.lines && n.lines.length > 1 && n.lines.join("") === n.string;
}

// writtenQuoted: n is written as a quoted string, or a folded one.
function writtenQuoted(n: Node): boolean {
  if (n.type !== "String") return false;
  if (isFolded(n) && !tagHas(n.tag, LiteralTag)) return true;
  if (useBlockLiteral(n)) return false;
  return needsQuote(n.string ?? "");
}

function useBlockLiteral(n: Node): boolean {
  if (n.type !== "String") return false;
  const v = n.string ?? "";
  if (!blockLiteralOK(v)) return false;
  return true;
}

// ---- the writer ----

type Ctx = { indent: number; dash: number; inline: boolean; bracket: boolean; root?: boolean };

// headLine checks a head comment's line, which is written on its own.
function headLine(l: string): string {
  if (!/^#[^\n]*$/.test(l)) throw new TonyError(`${JSON.stringify(l)} cannot be written as a comment line: it does not start with '#'`);
  return l;
}

// lineComment checks a line comment, which is written after a value with the
// whitespace it holds before its '#'.
function lineComment(l: string): string {
  if (l !== "" && !/^[ \t]*#[^\n]*$/.test(l)) throw new TonyError(`${JSON.stringify(l)} cannot be written as a line comment`);
  return l;
}

class Writer {
  out: string[] = [];
  cur = "";
  // a line comment to end the current line with, once nothing else goes on it
  pending: string | undefined;
  // the current line's indent, its '- ' count, and whether it holds a ':'
  ind = 0;
  dashes = 0;
  colon = false;
  started = false;
  comments: boolean;

  constructor(comments: boolean) {
    this.comments = comments;
  }

  flush() {
    if (this.pending) this.cur += this.pending;
    this.pending = undefined;
  }

  line(indent: number) {
    this.flush();
    if (this.started) this.out.push(this.cur);
    this.started = true;
    this.cur = " ".repeat(indent);
    this.ind = indent;
    this.dashes = 0;
    this.colon = false;
  }

  write(s: string) {
    if (!this.started) this.line(0);
    this.cur += s;
  }

  // raw adds a whole line as it is.
  raw(s: string) {
    this.flush();
    if (this.started) this.out.push(this.cur);
    this.started = true;
    this.cur = s;
    this.ind = 0;
    this.dashes = 0;
    this.colon = false;
  }

  finish(): string {
    this.flush();
    if (this.started) this.out.push(this.cur);
    return this.out.join("\n") + "\n";
  }

  root(n: Node) {
    this.line(0);
    const [head, v] = this.unwrap(n);
    this.value(v, { indent: 0, dash: 0, inline: false, bracket: false, root: true }, head);
    // The document's trailing comments are lines of its value's line comment
    // after the first; a folded string's first lines are its parts'.
    const lines = this.lineComments(v);
    const from = isFolded(v) && !tagHas(v.tag, LiteralTag) ? this.partLines(v, true) : 1;
    for (const l of lines.slice(from)) this.raw(headLine(l));
  }

  // unwrap answers the head comment lines on n, if comments are written, and
  // the value they are on.
  unwrap(n: Node): [string[] | undefined, Node] {
    let head: string[] | undefined;
    while (n.type === "Comment") {
      if (this.comments && n.lines?.length) head = [...(head ?? []), ...n.lines.map(headLine)];
      const v = n.values?.[0];
      if (!v) throw new TonyError("a comment with no value is written only as a document of comments, which is no value");
      n = v;
    }
    return [head, n];
  }

  lineComments(n: Node): string[] {
    if (!this.comments || !n.comment) return [];
    return n.comment.lines ?? [];
  }

  // partLines: how many of a folded string's comment lines are its parts':
  // one a part, then on the document's value its trailing comments.
  partLines(n: Node, root: boolean): number {
    const lines = this.lineComments(n);
    const parts = n.lines!.length;
    if (!root && lines.length > parts) throw new TonyError("a folded string has more comment lines than parts");
    return Math.min(parts, lines.length);
  }

  // lineOf answers the line comment written after n, or "".
  lineOf(n: Node, root: boolean): string {
    const lines = this.lineComments(n);
    if (lines.length > 1 && !root) throw new TonyError("a line comment of more than one line is written only on the document's value");
    return lineComment(lines[0] ?? "");
  }

  // writeHead writes head comment lines where the value they are on is about to
  // begin, and leaves a fresh line at indent for it: after a '- ' the first
  // shares its line.
  writeHead(head: string[], onDash: boolean, indent: number) {
    const fresh = this.cur.trim() === "";
    head.forEach((l, i) => {
      if (i === 0 && (fresh || onDash)) {
        this.sep();
        this.write(l);
      } else {
        this.line(indent);
        this.write(l);
      }
    });
    this.line(indent);
  }

  // tagOf is the tag written for n: its data tags, presentation left out.
  tagOf(n: Node): string {
    return stripPresentation(n.tag);
  }

  sep() {
    if (this.cur.length > this.ind && !this.cur.endsWith(" ")) this.cur += " ";
  }

  // value writes n at the current position. ctx.indent is where a block
  // object's keys (or a value on a later line) go, ctx.dash where a block
  // list's '- ' goes; ctx.inline says the line already holds a ':' or '- '.
  // value writes n at the current position, with head comment lines head.
  value(n: Node, ctx: Ctx, head?: string[]): void {
    if (n.type === "Comment") {
      const [h, v] = this.unwrap(n);
      return this.value(v, ctx, h ? [...(head ?? []), ...h] : head);
    }
    const tag = this.tagOf(n);
    const coll = n.type === "Object" || n.type === "Array";
    const folded = isFolded(n) && !tagHas(n.tag, LiteralTag);
    const lc = folded ? "" : this.lineOf(n, !!ctx.root);
    const fresh = this.cur.trim() === "";
    const onDash = !fresh && this.dashes > 0 && this.cur.trimEnd().endsWith("-");
    let bracket = ctx.bracket || tagHas(n.tag, BracketTag) || (coll && (n.values?.length ?? 0) === 0);
    // A block collection's line comment follows its tag, or the ':' before it;
    // with neither to follow, the collection is written in brackets, after
    // whose close it goes.
    if (coll && !bracket && lc && (tag ? !/^[ \t]/.test(lc) : fresh || onDash)) bracket = true;
    const block = coll && !bracket;
    const at = block && n.type === "Array" && !tag ? ctx.dash : ctx.indent;
    if (head && (fresh || onDash || !block)) {
      this.writeHead(head, onDash, at);
      head = undefined;
    }
    if (coll) {
      if (bracket) {
        if (tag) {
          this.sep();
          this.write(tag);
          // A tagged bracketed value opens on the line after its tag.
          if ((n.values?.length ?? 0) > 0) this.line(this.ind);
        }
        this.sep();
        this.brackets(n);
        this.pending = lc || undefined;
        return;
      }
      if (n.type === "Object") this.blockObject(n, tag, ctx, lc, head);
      else this.blockArray(n, tag, ctx, lc, head);
      return;
    }
    if (n.type === "String" && isFolded(n) && !tagHas(n.tag, LiteralTag)) {
      // Each part first on its own line, at the value's indent: here if the
      // line holds nothing yet, otherwise from the next line on.
      if (tag) {
        this.sep();
        this.write(tag);
      }
      const here = this.cur.trim() === "";
      const at = here ? this.ind : ctx.indent;
      const lines = this.lineComments(n).slice(0, this.partLines(n, !!ctx.root));
      n.lines!.forEach((p, i) => {
        if (i > 0 || !here) this.line(at);
        this.write(quote(p));
        this.pending = lineComment(lines[i] ?? "") || undefined;
      });
      return;
    }
    if (useBlockLiteral(n)) {
      if (tag) {
        this.sep();
        this.write(tag);
      }
      this.sep();
      this.blockLiteral(n.string ?? "", lc);
      return;
    }
    if (tag) {
      this.sep();
      this.write(tag);
    }
    this.sep();
    this.write(scalarText(n));
    this.pending = lc || undefined;
  }

  blockLiteral(v: string, lc: string) {
    let chomp = "";
    if (!v.endsWith("\n")) chomp = "-";
    else {
      const body = v.slice(0, -1);
      if (body === "" || body.endsWith("\n")) chomp = "+";
    }
    let levels = this.dashes + (this.colon ? 1 : 0);
    if (levels < 1) levels = 1;
    const want = Math.max(2, this.ind + 2 * levels);
    this.write("|" + chomp + lc);
    const content = v.endsWith("\n") ? v.slice(0, -1) : v;
    for (const ln of content.split("\n")) {
      this.raw(ln === "" ? "" : " ".repeat(want) + ln);
    }
  }

  key(k: Node): string {
    switch (k.type) {
      case "String":
        return stringText(k.string ?? "");
      case "Number":
        if (k.int === undefined) throw new TonyError("an int key holds an int");
        return k.int.toString();
      case "Null":
        return "<<";
      default:
        throw new TonyError(`a ${k.type} cannot be a key`);
    }
  }

  // opening writes what a block collection's first line holds before its
  // content: its tag, its line comment, and below them the head comment lines
  // left to write. It answers whether the first key or '- ' goes on the
  // current line.
  opening(tag: string, lc: string, head: string[] | undefined, indent: number): boolean {
    if (tag) {
      this.sep();
      this.write(tag);
    }
    if (lc) this.write(lc);
    if (head) {
      for (const l of head) {
        this.line(indent);
        this.write(l);
      }
      return false;
    }
    if (tag || lc) return false;
    // `- k: v`: the first key shares the marker's line; and a line holding
    // nothing yet is the first key's.
    if (this.dashes > 0 && this.cur.trim().endsWith("-")) return true;
    return this.cur.trim() === "";
  }

  blockObject(n: Node, tag: string, ctx: Ctx, lc: string, head: string[] | undefined) {
    const fields = n.fields ?? [];
    const values = n.values ?? [];
    const inlineFirst = this.opening(tag, lc, head, ctx.indent);
    for (let i = 0; i < fields.length; i++) {
      if (i > 0 || !inlineFirst) this.line(ctx.indent);
      else this.sep();
      // A comment above the first key is the object's: the first value's own
      // goes after its key, and a later value's above its key.
      const [h, v] = this.unwrap(values[i]);
      if (h && i > 0) {
        h.forEach((l, j) => {
          if (j > 0) this.line(ctx.indent);
          this.write(l);
        });
        this.line(ctx.indent);
      }
      this.write(this.key(fields[i]) + ":");
      this.colon = true;
      this.value(v, { indent: ctx.indent + 2, dash: ctx.indent, inline: true, bracket: false }, i === 0 ? h : undefined);
    }
  }

  blockArray(n: Node, tag: string, ctx: Ctx, lc: string, head: string[] | undefined) {
    const values = n.values ?? [];
    const inlineFirst = this.opening(tag, lc, head, ctx.dash);
    for (let i = 0; i < values.length; i++) {
      if (i > 0 || !inlineFirst) this.line(ctx.dash);
      else this.sep();
      this.write("-");
      this.dashes++;
      // An element's comment goes after its '- ', where it cannot be the list's.
      const [h, v] = this.unwrap(values[i]);
      this.value(v, { indent: ctx.dash + 2, dash: ctx.dash + 2, inline: true, bracket: false }, h);
    }
  }

  // brackets writes an object or array in bracketed style, one entry a line.
  brackets(n: Node) {
    const base = this.ind;
    const values = n.values ?? [];
    const open = n.type === "Object" ? "{" : "[";
    const close = n.type === "Object" ? "}" : "]";
    if (values.length === 0) {
      this.write(open + close);
      return;
    }
    this.write(open);
    for (let i = 0; i < values.length; i++) {
      // Inside brackets every entry begins after the collection does, so an
      // entry's comment goes above it.
      const [h, v] = this.unwrap(values[i]);
      for (const l of h ?? []) {
        this.line(base + 2);
        this.write(l);
      }
      this.line(base + 2);
      if (n.type === "Object") {
        this.write(this.key(n.fields![i]) + ":");
        this.colon = true;
      }
      this.value(v, { indent: base + 4, dash: base + 4, inline: n.type === "Object", bracket: true });
      // A quoted string first on its line folds with a quoted string on the
      // next: a comma keeps two elements two.
      if (n.type === "Array" && i + 1 < values.length && writtenQuoted(v)) this.write(",");
    }
    this.line(base);
    this.write(close);
  }
}
