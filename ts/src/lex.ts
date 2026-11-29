// The Tony lexer: text to tokens, each knowing the line it is on, how far that
// line is indented, and whether it is the first thing on it. The parser reads
// block structure from those, so no indent tokens are made.

import { TonyError } from "./errors.ts";

export { TonyError };

export type Kind =
  | "colon"
  | "dash"
  | "docsep"
  | "comment"
  | "null"
  | "true"
  | "false"
  | "tag"
  | "string"
  | "literal"
  | "int"
  | "float"
  | "mlit"
  | "merge"
  | "{"
  | "}"
  | "["
  | "]"
  | ",";

export interface Token {
  kind: Kind;
  // the source text (for a comment: from the '#' to the end of the line)
  text: string;
  line: number;
  col: number;
  // leading spaces of the line the token starts on
  indent: number;
  // the token is the first on its line
  first: boolean;
  // the line it ends on, for tokens running over several (block literals,
  // folded strings)
  endLine: number;
  // a string's value; a folded string's parts
  value?: string;
  parts?: string[];
  // a comment: the whitespace written before the '#' and what the line held
  // before it
  pre?: string;
  after?: "value" | "colon" | "open" | "dash" | "none";
  // a comment token standing for a folded string part's line comment ("" when
  // the part has none)
  partComment?: boolean;
}

const allowedPunct = new Set(["$", "~", "@", ":", "/", ".", "_", "+", "-", "\\", "*", "%", "!", "="]);
const reSpace = /^\s$/u;
const reControl = /^\p{Cc}$/u;
const rePunct = /^\p{P}$/u;
const reLiteralOK = /^[\p{L}\p{N}\p{M}\p{S}\p{P}\p{Zs}]$/u;
const reLetter = /^\p{L}$/u;
const reOther = /^\p{C}$/u;

function isSpace(r: string): boolean {
  return reSpace.test(r) || r === "\u0085";
}

// literalEnd scans a literal run from i: the maximal run of literal characters,
// cut before an unopened closer, with a final ':' or ',' left off. It answers the
// end, or throws for a run which is no literal.
export function literalRun(s: string, i: number): { end: number; err?: string } {
  let j = i;
  let cb = 0,
    sb = 0,
    rb = 0;
  scan: while (j < s.length) {
    const cp = s.codePointAt(j)!;
    const r = String.fromCodePoint(cp);
    if (isSpace(r) || reControl.test(r)) break;
    switch (r) {
      case "(":
        rb++;
        break;
      case ")":
        if (--rb < 0) break scan;
        break;
      case "[":
        sb++;
        break;
      case "]":
        if (--sb < 0) break scan;
        break;
      case "{":
        cb++;
        break;
      case "}":
        if (--cb < 0) break scan;
        break;
      default:
        if (allowedPunct.has(r)) break;
        if (rePunct.test(r)) break scan;
        if (!reLiteralOK.test(r)) break scan;
    }
    j += r.length;
  }
  if (j > i) {
    const c = s[i];
    if (c === ":" || c === "[" || c === "!" || c === "{") return { end: i, err: `invalid leading character ${c}` };
  }
  if (cb > 0) return { end: i, err: "unbalanced {} in literal" };
  if (sb > 0) return { end: i, err: "unbalanced [] in literal" };
  if (j > i && (s[j - 1] === ":" || s[j - 1] === ",")) j--;
  if (j === i) return { end: i, err: "bad literal" };
  return { end: j };
}

function isMidLiteral(r: string | undefined): boolean {
  if (r === undefined) return false;
  if (allowedPunct.has(r) || r === "[" || r === "]") return true;
  if (rePunct.test(r) || reControl.test(r) || isSpace(r)) return false;
  return reLiteralOK.test(r);
}

// keywordAt: s holds kw at i, and it ends there rather than running on into a
// longer literal.
function keywordAt(s: string, i: number, kw: string): boolean {
  if (!s.startsWith(kw, i)) return false;
  const cp = s.codePointAt(i + kw.length);
  if (cp === undefined) return true;
  const r = String.fromCodePoint(cp);
  if (r === "]" || r === "}") return true;
  return !isMidLiteral(r);
}

// ---- numbers ----

function digits(s: string, i: number): number {
  let j = i;
  while (j < s.length && s[j] >= "0" && s[j] <= "9") j++;
  return j - i;
}

// numberAt lexes the number at i (no sign): its length, whether it is a float,
// and an error for a leading zero.
function numberAt(s: string, i: number): { len: number; float: boolean; err?: string } {
  const d = digits(s, i);
  if (d === 0) return { len: 0, float: false, err: "not a number" };
  let j = i + d;
  let f = 0;
  if (s[j] === "." && digits(s, j + 1) > 0) f = 1 + digits(s, j + 1);
  j += f;
  let e = 0;
  if (s[j] === "e" || s[j] === "E") {
    let k = j + 1;
    if (s[k] === "+" || s[k] === "-") k++;
    const ed = digits(s, k);
    if (ed > 0) e = k + ed - j;
  }
  if (f + e === 0) {
    if (d > 1 && s[i] === "0") return { len: d, float: false, err: "leading zero" };
    return { len: d, float: false };
  }
  return { len: d + f + e, float: true };
}

export function radixLiteral(s: string): { base: number; digits: string } | undefined {
  if (s.startsWith("-")) s = s.slice(1);
  if (s.length < 3 || s[0] !== "0") return undefined;
  const p = s[1];
  const base = p === "x" || p === "X" ? 16 : p === "o" || p === "O" ? 8 : p === "b" || p === "B" ? 2 : 0;
  if (!base) return undefined;
  const ds = s.slice(2);
  for (const c of ds) {
    const v = parseInt(c, 16);
    if (Number.isNaN(v) || v >= base) return undefined;
  }
  return { base, digits: ds };
}

function hasLetter(s: string): boolean {
  for (const r of s) if (reLetter.test(r)) return true;
  return false;
}

function dottedDigits(s: string): boolean {
  const g = s.split(".");
  return g.length >= 3 && g.every((x) => /^[0-9]+$/.test(x));
}

// digitLeadingString: a digit-leading run that outran its number reads as text
// when it holds a letter (a quantity, a duration) or is three or more dotted
// digit groups (a version, an address). docs/tony.md, Numbers.
export function digitLeadingString(lit: string): boolean {
  if (lit.includes(":")) return false;
  let d = lit.startsWith("-") ? lit.slice(1) : lit;
  if (d.length === 0) return false;
  if (d.length >= 2 && d[0] === "0" && "xXbBoO".includes(d[1])) return false;
  if (hasLetter(d)) return true;
  return dottedDigits(d);
}

function endsNumber(c: string | undefined): boolean {
  return c === undefined || " \t\n\r,:#\"')]}".includes(c);
}

// ---- quoted strings ----

// quotedEnd scans the quoted string at i and answers the offset past its
// closing quote.
function quotedEnd(s: string, i: number, line: number, col: number): number {
  const q = s[i];
  let esc = false;
  let j = i + 1;
  while (j < s.length) {
    const cp = s.codePointAt(j)!;
    const r = String.fromCodePoint(cp);
    j += r.length;
    if (r === q) {
      if (!esc) return j;
      esc = false;
      continue;
    }
    if (r === "\\") {
      esc = !esc;
      continue;
    }
    if (r === "u" && esc) {
      if (!/^[0-9a-fA-F]{4}$/.test(s.slice(j, j + 4))) throw new TonyError("bad unicode escape", line, col);
      esc = false;
      continue;
    }
    if ("/bfnrt".includes(r)) {
      esc = false;
      continue;
    }
    if (reControl.test(r)) throw new TonyError("control character in quoted string", line, col);
    if (esc) throw new TonyError(`bad escape \\${r}`, line, col);
  }
  throw new TonyError("unterminated quoted string", line, col);
}

export function unquote(t: string): string {
  const q = t[0];
  let out = "";
  for (let i = 1; i < t.length - 1; i++) {
    const c = t[i];
    if (c !== "\\") {
      out += c;
      continue;
    }
    const e = t[++i];
    switch (e) {
      case "t":
        out += "\t";
        break;
      case "n":
        out += "\n";
        break;
      case "f":
        out += "\f";
        break;
      case "r":
        out += "\r";
        break;
      case "b":
        out += "\b";
        break;
      case "/":
        out += "/";
        break;
      case "\\":
        out += "\\";
        break;
      case "u": {
        const hi = parseInt(t.slice(i + 1, i + 5), 16);
        i += 4;
        if (hi >= 0xd800 && hi < 0xdc00) {
          if (t[i + 1] !== "\\" || t[i + 2] !== "u") throw new TonyError("lone surrogate in \\u escape");
          const lo = parseInt(t.slice(i + 3, i + 7), 16);
          if (!(lo >= 0xdc00 && lo < 0xe000)) throw new TonyError("bad surrogate pair in \\u escape");
          out += String.fromCharCode(hi, lo);
          i += 6;
        } else if (hi >= 0xdc00 && hi < 0xe000) {
          throw new TonyError("lone surrogate in \\u escape");
        } else out += String.fromCharCode(hi);
        break;
      }
      default:
        if (e === q) out += q;
        else throw new TonyError(`bad escape \\${e}`);
    }
  }
  return out;
}

// ---- the lexer ----

export function lex(src: string): Token[] {
  const s = src.endsWith("\n") ? src : src + "\n";
  const toks: Token[] = [];
  let i = 0;
  let line = 0;
  let lineStart = 0;
  let indent = 0;
  // per line state
  let first = true;
  let colonOnLine = false;
  let dashes = 0;
  let last: Kind | undefined;
  let after: Token["after"] = "none";

  // tok0First: nothing precedes on this line.
  const tok0First = () => first;
  const startLine = (at: number) => {
    lineStart = at;
    let k = at;
    while (s[k] === " ") k++;
    indent = k - at;
    first = true;
    colonOnLine = false;
    dashes = 0;
    after = "none";
  };
  startLine(0);

  const push = (t: Omit<Token, "line" | "col" | "indent" | "first" | "endLine"> & { endLine?: number }, at: number) => {
    const tok: Token = { line, col: at - lineStart, indent, first, endLine: line, ...t } as Token;
    if (t.endLine === undefined) tok.endLine = line;
    toks.push(tok);
    first = false;
    last = tok.kind;
    return tok;
  };

  while (i < s.length) {
    const c = s[i];
    if (c === "\n") {
      i++;
      line++;
      startLine(i);
      if (lineStart === i && s.startsWith("---", i) && (s[i + 3] === "\n" || s[i + 3] === " " || s[i + 3] === undefined)) {
        push({ kind: "docsep", text: "---" }, i);
        i += 3;
      }
      continue;
    }
    if (c === " " || c === "\t" || c === "\r" || c === "\v" || c === "\f") {
      i++;
      continue;
    }
    if (i === 0 && s.startsWith("---", 0) && (s[3] === "\n" || s[3] === " ")) {
      push({ kind: "docsep", text: "---" }, i);
      i += 3;
      continue;
    }
    const col = i - lineStart;
    switch (c) {
      case ":":
        push({ kind: "colon", text: ":" }, i);
        colonOnLine = true;
        after = "colon";
        i++;
        continue;
      case "{":
      case "[":
        push({ kind: c, text: c }, i);
        after = "open";
        i++;
        continue;
      case "}":
      case "]":
        push({ kind: c, text: c }, i);
        after = "value";
        i++;
        continue;
      case ",":
        push({ kind: ",", text: "," }, i);
        i++;
        continue;
      case "#": {
        let e = s.indexOf("\n", i);
        if (e < 0) e = s.length;
        let p = i;
        while (p > lineStart && (s[p - 1] === " " || s[p - 1] === "\t")) p--;
        const open = last === "{" || last === "[";
        const tok = push({ kind: "comment", text: s.slice(i, e), pre: s.slice(p, i), after: open && !tok0First() ? "open" : after }, i);
        void tok;
        i = e;
        continue;
      }
      case "!": {
        let j = i + 1;
        let depth = 0;
        scan: while (j < s.length) {
          const cp = s.codePointAt(j)!;
          const r = String.fromCodePoint(cp);
          if (isSpace(r)) break;
          if (reOther.test(r)) throw new TonyError("control character in tag", line, j - lineStart);
          switch (r) {
            case "(":
              depth++;
              break;
            case ")":
              if (depth > 0) depth--;
              break;
            case ",":
            case "[":
            case "]":
            case "{":
            case "}":
              if (depth === 0) break scan;
          }
          j += r.length;
        }
        if (j === i + 1) throw new TonyError("empty tag", line, col);
        push({ kind: "tag", text: s.slice(i, j) }, i);
        i = j;
        continue;
      }
      case "|": {
        i = blockLiteral(i);
        continue;
      }
      case ">":
        throw new TonyError("unexpected >", line, col);
      case "<":
        if (s[i + 1] !== "<") throw new TonyError("unexpected <", line, col);
        push({ kind: "merge", text: "<<" }, i);
        after = "value";
        i += 2;
        continue;
      case '"':
      case "'": {
        i = quoted(i);
        continue;
      }
      case "-": {
        const n = s[i + 1];
        if (n === " " || n === "\n" || n === "\t") {
          push({ kind: "dash", text: "-" }, i);
          dashes++;
          after = "dash";
          i += n === "\n" ? 1 : 2;
          continue;
        }
        if (n >= "0" && n <= "9") {
          i = number(i, 1);
          continue;
        }
        i = literal(i);
        continue;
      }
      default:
        if (c >= "0" && c <= "9") {
          i = number(i, 0);
          continue;
        }
        if (keywordAt(s, i, "null")) {
          push({ kind: "null", text: "null" }, i);
          after = "value";
          i += 4;
          continue;
        }
        if (keywordAt(s, i, "true")) {
          push({ kind: "true", text: "true" }, i);
          after = "value";
          i += 4;
          continue;
        }
        if (keywordAt(s, i, "false")) {
          push({ kind: "false", text: "false" }, i);
          after = "value";
          i += 5;
          continue;
        }
        i = literal(i);
        continue;
    }
  }
  return toks;

  function literal(at: number): number {
    const r = literalRun(s, at);
    if (r.err) throw new TonyError(r.err, line, at - lineStart);
    const text = s.slice(at, r.end);
    push({ kind: "literal", text, value: text }, at);
    after = "value";
    return r.end;
  }

  function number(at: number, sign: number): number {
    const num = numberAt(s, at + sign);
    const numEnd = at + sign + num.len;
    if (!endsNumber(s[numEnd])) {
      // The run decides: "30s" is a quantity, "0x1f" a number, "1_000" an error.
      const r = literalRun(s, at);
      if (!r.err) {
        let lit = s.slice(at, r.end);
        const colon = lit.indexOf(":");
        if (colon >= 0) lit = lit.slice(0, colon);
        if (lit.length > numEnd - at) {
          if (radixLiteral(lit)) {
            push({ kind: "int", text: lit }, at);
          } else if (digitLeadingString(lit)) {
            push({ kind: "literal", text: lit, value: lit }, at);
          } else {
            throw new TonyError(`${JSON.stringify(lit)} is neither a number nor a string: quote it if it is text`, line, at - lineStart);
          }
          after = "value";
          return at + lit.length;
        }
      }
    }
    if (num.err) throw new TonyError(`${num.err} in number ${JSON.stringify(s.slice(at, numEnd))}`, line, at - lineStart);
    push({ kind: num.float ? "float" : "int", text: s.slice(at, numEnd) }, at);
    after = "value";
    return numEnd;
  }

  function quoted(at: number): number {
    const col = at - lineStart;
    const end = quotedEnd(s, at, line, col);
    if (!first) {
      const text = s.slice(at, end);
      push({ kind: "string", text, value: unquote(text) }, at);
      after = "value";
      return end;
    }
    // First on its line, so a folded string: further quoted strings at the same
    // indent, each first on its own line, continue it.
    const myIndent = indent;
    const startLineNo = line;
    const tok = push({ kind: "string", text: s.slice(at, end) }, at);
    const parts = [unquote(s.slice(at, end))];
    const partComments: Token[] = [];
    let j = end;
    for (;;) {
      partComments.push(partComment(j));
      // The rest of this line: whitespace and a comment.
      let k = j;
      while (s[k] === " " || s[k] === "\t" || s[k] === "\r") k++;
      if (s[k] === "#") {
        const e = s.indexOf("\n", k);
        k = e < 0 ? s.length : e;
      }
      if (s[k] !== "\n") break;
      // Look past blank and comment lines for a quote at this indent.
      let m = k;
      let ln = line;
      let found = -1;
      for (;;) {
        if (s[m] !== "\n") break;
        m++;
        ln++;
        let sp = 0;
        while (s[m + sp] === " ") sp++;
        const ch = s[m + sp];
        if (ch === "\n") {
          m += sp;
          continue;
        }
        if (ch === "#") {
          const e = s.indexOf("\n", m + sp);
          m = e < 0 ? s.length : e;
          continue;
        }
        if ((ch === '"' || ch === "'") && sp === myIndent) found = m + sp;
        break;
      }
      if (found < 0) break;
      line = ln;
      lineStart = found - myIndent;
      const e2 = quotedEnd(s, found, line, myIndent);
      parts.push(unquote(s.slice(found, e2)));
      j = e2;
    }
    tok.value = parts.join("");
    after = "value";
    if (parts.length === 1) {
      // One part: an ordinary string, whose comment the lexer reads as any other.
      return end;
    }
    tok.parts = parts;
    tok.endLine = line;
    tok.text = s.slice(at, j);
    for (const pc of partComments) toks.push(pc);
    // Past the last part's comment, if it has one.
    while (s[j] === " " || s[j] === "\t") j++;
    if (s[j] === "#") {
      const e = s.indexOf("\n", j);
      j = e < 0 ? s.length : e;
    }
    return j;

    function partComment(from: number): Token {
      let k = from;
      while (s[k] === " " || s[k] === "\t") k++;
      if (s[k] === "#") {
        let e = s.indexOf("\n", k);
        if (e < 0) e = s.length;
        const pre = s.slice(from, k);
        return { kind: "comment", text: s.slice(k, e), pre, after: "value", line, col: k - lineStart, indent, first: false, endLine: line, partComment: true };
      }
      return { kind: "comment", text: "", pre: "", after: "value", line, col: from - lineStart, indent, first: false, endLine: line, partComment: true };
    }
  }

  function blockLiteral(at: number): number {
    const col = at - lineStart;
    let levels = dashes + (colonOnLine ? 1 : 0);
    if (levels < 1) levels = 1;
    let want = indent + 2 * levels;
    if (want < 2) want = 2;
    // The opening line: '|', a chomping indicator, whitespace, a comment.
    let j = at + 1;
    let chomp = "";
    if (s[j] === "-" || s[j] === "+") chomp = s[j++];
    while (s[j] === " " || s[j] === "\t" || s[j] === "\r") j++;
    let cmt: Token | undefined;
    if (s[j] === "#") {
      let e = s.indexOf("\n", j);
      if (e < 0) e = s.length;
      let p = j;
      while (p > at && (s[p - 1] === " " || s[p - 1] === "\t")) p--;
      cmt = { kind: "comment", text: s.slice(j, e), pre: s.slice(p, j), after: "value", line, col: j - lineStart, indent, first: false, endLine: line };
      j = e;
    }
    if (s[j] !== "\n") throw new TonyError(`unexpected ${s[j]} after a block literal's '|'`, line, j - lineStart);
    const tok = push({ kind: "mlit", text: s.slice(at, j) }, at);
    // The content: lines indented at least `want`, and empty lines.
    let k = j + 1;
    const contentLines: string[] = [];
    let endLn = line;
    while (k < s.length) {
      let e = s.indexOf("\n", k);
      if (e < 0) e = s.length;
      const ln = s.slice(k, e);
      let sp = 0;
      while (ln[sp] === " ") sp++;
      if (ln.length === 0 || sp >= want) {
        contentLines.push(ln);
        k = e + 1;
        endLn++;
        continue;
      }
      break;
    }
    if (contentLines.length === 0 && k < s.length) {
      let sp = 0;
      while (s[k + sp] === " ") sp++;
      throw new TonyError(`a block literal's content starts at column ${sp} and must start at ${want}`, line + 1, sp);
    }
    // Trailing empty lines belong to the literal only when it keeps them, and
    // past the document's end there are none.
    if (k >= s.length && contentLines.length && contentLines[contentLines.length - 1] === "" && s.endsWith("\n")) {
      // the split above never yields a line past the final newline
    }
    let out = "";
    let trailing = 0;
    for (const ln of contentLines) {
      if (ln.length === 0) {
        out += "\n";
        trailing++;
        continue;
      }
      trailing = 0;
      out += ln.slice(want) + "\n";
    }
    if (chomp === "-") trailing++;
    if (chomp !== "+") out = out.slice(0, Math.max(0, out.length - trailing));
    tok.value = out;
    tok.endLine = endLn;
    after = "value";
    if (cmt) toks.push(cmt);
    // Resume at the newline ending the literal's last line, so the next line
    // starts as any other.
    const resume = k - 1;
    line = endLn;
    lineStart = resume;
    return resume;
  }
}
