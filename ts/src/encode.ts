import type { Node } from "./ir.ts";

export interface EncodeOptions {
  // write the comments the IR holds; they are left out otherwise
  comments?: boolean;
}

export function encode(_n: Node, _opts: EncodeOptions = {}): string {
  throw new Error("encode is not implemented");
}
