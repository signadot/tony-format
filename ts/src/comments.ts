// Reading comments (docs/tony.md, Comments; docs/ir.md, Comments).
//
// The parser records, as it builds the IR, which node each token begins, ends
// or introduces. This pass then walks the tokens once:
//
// - A comment after something on its line is a line comment: of the value that
//   ends there, of the value a ':' or a tag introduces when it ends the line, or
//   of the value before a ','. Its text keeps the whitespace before the '#'.
// - A comment on its own line, or after a '- ', '{' or '[', joins the head
//   comment of the next value to begin. A block object begins at its first key
//   and a block list at its first '- ', so a comment above either is the
//   collection's; above a later key it is that key's value's, above a later
//   '- ' that element's, and inside brackets every key is a later key. Every
//   comment going to one value is one comment node.
// - Comments after the last value are lines of the root's line comment, after
//   an empty line standing for the line comment it lacks.

import type { Node } from "./ir.ts";
import type { Token } from "./lex.ts";

export class Recorder {
  // the outermost node beginning at a token
  startAt = new Map<Token, Node>();
  // the innermost node ending at a token
  endAt = new Map<Token, Node>();
  // the value a ':', a tag, a later key or a later '- ' introduces
  owner = new Map<Token, Node>();

  // node records n, built from start to end, with tag (if any) before start.
  // Nodes are recorded innermost first.
  node(n: Node, start: Token, end: Token, tag?: Token) {
    this.startAt.set(start, n);
    if (tag) this.startAt.set(tag, n);
    if (!this.endAt.has(end)) this.endAt.set(end, n);
  }

  introduces(t: Token, n: Node) {
    this.owner.set(t, n);
  }
}

const passes = new Set(["}", "]", ",", "colon", "docsep"]);

export function attachComments(root: Node, toks: Token[], rec: Recorder): Node {
  const head = new Map<Node, string[]>();
  const line = new Map<Node, string[]>();
  const add = (m: Map<Node, string[]>, n: Node, ls: string[]) => {
    const have = m.get(n);
    if (have) have.push(...ls);
    else m.set(n, ls.slice());
  };
  let pending: string[] = [];
  // the non-comment tokens so far
  const seen: Token[] = [];
  for (const t of toks) {
    if (t.kind === "comment") {
      const p = seen[seen.length - 1];
      if (!p || (t.first && !t.partComment) || p.kind === "dash" || p.kind === "{" || p.kind === "[") {
        pending.push(t.text);
        continue;
      }
      let target: Node | undefined;
      if (p.kind === "colon" || p.kind === "tag") target = rec.owner.get(p);
      else if (p.kind === ",") target = rec.endAt.get(seen[seen.length - 2]);
      else target = rec.endAt.get(p);
      if (!target) throw new Error(`no value for the comment ${JSON.stringify(t.text)} at ${t.line + 1}:${t.col + 1}`);
      const ls = line.get(target);
      // After a folded string's ',' a comment is its last part's.
      if (p.kind === "," && ls && ls[ls.length - 1] === "") ls[ls.length - 1] = t.pre + t.text;
      else add(line, target, [t.text === "" ? "" : t.pre + t.text]);
      continue;
    }
    seen.push(t);
    if (pending.length === 0 || passes.has(t.kind)) continue;
    const target = rec.owner.get(t) ?? rec.startAt.get(t);
    if (!target) throw new Error(`no value begins at ${t.text} (${t.line + 1}:${t.col + 1}) for the comment before it`);
    add(head, target, pending);
    pending = [];
  }
  const build = (n: Node): Node => {
    if (n.values) n.values = n.values.map(build);
    const l = line.get(n);
    if (l && l.some((x) => x !== "")) n.comment = { type: "Comment", lines: l };
    const h = head.get(n);
    return h ? { type: "Comment", lines: h, values: [n] } : n;
  };
  const res = build(root);
  if (pending.length) {
    // A folded string's line comment is a line a part; what follows them is
    // trailing.
    const stand = root.type === "String" && root.lines && root.lines.length > 1 ? root.lines.length : 1;
    if (!root.comment) root.comment = { type: "Comment", lines: Array(stand).fill("") };
    root.comment.lines!.push(...pending);
  }
  return res;
}
