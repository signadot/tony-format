import type { Node } from "./ir.ts";
export interface DiffOptions { comments?: boolean }
export function diff(_a: Node, _b: Node, _opts: DiffOptions = {}): Node | undefined { throw new Error("diff is not implemented"); }
