// !get-path and !list-path (go-tony/mergeop/get_path.go): the node at a kinded
// path, and the nodes at one as a list. The path is relative to the node the
// operation meets; the tag component root anchors it at the document.

import { type Node, arrayNode, clone } from "./ir.ts";
import { uncomment } from "./equal.ts";
import { TonyError } from "./errors.ts";
import { parseKPath, getKPath, listKPath, type Seg, type At } from "./kpath.ts";

export interface PathOperand {
  name: "get-path" | "list-path";
  path: string;
  root: boolean;
}

// wild: a segment naming a set of nodes rather than one.
function wild(s: Seg): boolean {
  switch (s.kind) {
    case "fieldAll":
    case "indexAll":
    case "sparseAll":
    case "keyAll":
    case "descend":
      return true;
  }
  return false;
}

export function operandType(n: Node | undefined): string {
  return n ? n.type : "nothing";
}

// pathOperand reads the operation's operand and tag components, refusing what
// cannot be walked: a path which does not parse, a wild path for !get-path,
// and a component other than root.
export function pathOperand(name: "get-path" | "list-path", child: Node, args: string[]): PathOperand {
  const c = uncomment(child);
  if (!c || c.type !== "String") throw new TonyError(`${name} op expects a kpath as its operand, got ${operandType(c)}`);
  let segs: Seg[];
  try {
    segs = parseKPath(c.string!);
  } catch (e) {
    throw new TonyError(`${name} ${c.string}: ${(e as Error).message}`);
  }
  if (name === "get-path" && segs.some(wild)) {
    throw new TonyError(`${name} ${c.string}: the path names a set of nodes rather than one; list-path answers a list`);
  }
  let root = false;
  for (const a of args) {
    if (a !== "root") throw new TonyError(`${name}(${a}): the only tag component is "root", which anchors the path at the document`);
    root = true;
  }
  return { name, path: c.string!, root };
}

// fetchPath answers a copy of the value at the path from at, or from root when
// the path is anchored there. A path naming nothing is an error for !get-path
// and the empty list for !list-path. A value's head comment stays where it was;
// its line comment comes with it.
export function fetchPath(g: PathOperand, at: Node, root: Node | undefined): Node {
  const anchor = g.root ? (root ?? at) : at;
  const copy = (n: Node) => clone(uncomment(n) ?? n);
  if (g.name === "list-path") {
    let nodes: At[] = [];
    try {
      nodes = listKPath(anchor, g.path);
    } catch {
      nodes = [];
    }
    return arrayNode(nodes.map((a) => copy(a.node)));
  }
  const where = g.root ? "in the document" : "below the node it is written at";
  let n: Node | undefined;
  try {
    n = getKPath(anchor, g.path);
  } catch (e) {
    throw new TonyError(`${g.name} ${g.path}: the path names nothing ${where}: ${(e as Error).message}`);
  }
  if (n === undefined) throw new TonyError(`${g.name} ${g.path}: the path names nothing ${where}`);
  return copy(n);
}
