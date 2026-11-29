import type { Node } from "./ir.ts";

export interface ParseOptions {
  // keep comments (docs/ir.md, Comments); they are dropped otherwise
  comments?: boolean;
}

export function parse(_src: string, _opts: ParseOptions = {}): Node | undefined {
  throw new Error("parse is not implemented");
}
