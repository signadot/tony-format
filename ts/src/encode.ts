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

class Writer {
  out: string[] = [];
  cur = "";
  // the current line's indent, its '- ' count, and whether it holds a ':'
  ind = 0;
  dashes = 0;
  colon = false;
  started = false;
  comments: boolean;

  constructor(comments: boolean) {
    this.comments = comments;
  }

  line(indent: number) {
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
    if (this.started) this.out.push(this.cur);
    this.started = true;
    this.cur = s;
    this.ind = 0;
    this.dashes = 0;
    this.colon = false;
  }

  finish(): string {
    if (this.started) this.out.push(this.cur);
    return this.out.join("\n") + "\n";
  }

  root(n: Node) {
    this.line(0);
    this.value(n, { indent: 0, dash: 0, inline: false, bracket: false });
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
  value(n: Node, ctx: { indent: number; dash: number; inline: boolean; bracket: boolean }) {
    if (n.type === "Comment") throw new TonyError("comments are not written yet");
    const tag = this.tagOf(n);
    const bracket =
      ctx.bracket ||
      tagHas(n.tag, BracketTag) ||
      ((n.type === "Object" || n.type === "Array") && (n.values?.length ?? 0) === 0);
    if (n.type === "Object" || n.type === "Array") {
      if (bracket) {
        if (tag) {
          this.sep();
          this.write(tag);
          // A tagged bracketed value opens on the line after its tag.
          if ((n.values?.length ?? 0) > 0) this.line(this.ind);
        }
        this.sep();
        this.brackets(n);
        return;
      }
      if (n.type === "Object") this.blockObject(n, tag, ctx);
      else this.blockArray(n, tag, ctx);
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
      n.lines!.forEach((p, i) => {
        if (i > 0 || !here) this.line(at);
        this.write(quote(p));
      });
      return;
    }
    if (useBlockLiteral(n)) {
      if (tag) {
        this.sep();
        this.write(tag);
      }
      this.sep();
      this.blockLiteral(n.string ?? "");
      return;
    }
    if (tag) {
      this.sep();
      this.write(tag);
    }
    this.sep();
    this.write(scalarText(n));
  }

  blockLiteral(v: string) {
    let chomp = "";
    if (!v.endsWith("\n")) chomp = "-";
    else {
      const body = v.slice(0, -1);
      if (body === "" || body.endsWith("\n")) chomp = "+";
    }
    let levels = this.dashes + (this.colon ? 1 : 0);
    if (levels < 1) levels = 1;
    const want = Math.max(2, this.ind + 2 * levels);
    this.write("|" + chomp);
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

  blockObject(n: Node, tag: string, ctx: { indent: number; dash: number; inline: boolean }) {
    const fields = n.fields ?? [];
    const values = n.values ?? [];
    let inlineFirst = false;
    if (tag) {
      this.sep();
      this.write(tag);
    } else if (this.dashes > 0 && this.cur.trim().endsWith("-")) {
      // `- k: v`: the first key shares the marker's line.
      inlineFirst = true;
    } else if (!ctx.inline && this.cur.trim() === "") {
      inlineFirst = true;
    }
    for (let i = 0; i < fields.length; i++) {
      if (i > 0 || !inlineFirst) this.line(ctx.indent);
      else this.sep();
      this.write(this.key(fields[i]) + ":");
      this.colon = true;
      this.value(values[i], { indent: ctx.indent + 2, dash: ctx.indent, inline: true, bracket: false });
    }
  }

  blockArray(n: Node, tag: string, ctx: { indent: number; dash: number; inline: boolean }) {
    const values = n.values ?? [];
    let inlineFirst = false;
    if (tag) {
      this.sep();
      this.write(tag);
    } else if (this.dashes > 0 && this.cur.trim().endsWith("-")) {
      inlineFirst = true;
    } else if (!ctx.inline && this.cur.trim() === "") {
      inlineFirst = true;
    }
    for (let i = 0; i < values.length; i++) {
      if (i > 0 || !inlineFirst) this.line(ctx.dash);
      else this.sep();
      this.write("-");
      this.dashes++;
      this.value(values[i], { indent: ctx.dash + 2, dash: ctx.dash + 2, inline: true, bracket: false });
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
      this.line(base + 2);
      const v = values[i];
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
