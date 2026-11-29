// Comment association: not implemented yet.

import type { Node } from "./ir.ts";
import type { Token } from "./lex.ts";

export interface Span {
  start: Token;
  end: Token;
  intro?: Token;
}

export type CommentSink = Map<Node, Span>;

export function attachComments(_v: Node, _toks: Token[]): Node {
  throw new Error("reading comments is not implemented");
}
