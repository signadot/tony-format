import type { Node } from "./ir.ts";
export interface PatchOptions { comments?: boolean; pipe?: (cmd: string, input: string) => string }
export function patch(_doc: Node, _p: Node, _opts: PatchOptions = {}): Node { throw new Error("patch is not implemented"); }
