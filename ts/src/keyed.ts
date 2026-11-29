// The key of a keyed list's element (!key(path)): the value at path, written
// without its tag, so elements are the same element when their keys read alike.

import { type Node, clone } from "./ir.ts";
import { uncomment, stripComments } from "./equal.ts";
import { getKPath } from "./kpath.ts";
import { encode } from "./encode.ts";
import { TonyError } from "./errors.ts";

export function keyOf(item: Node, path: string): string | undefined {
  let v: Node | undefined;
  try {
    v = path === "" ? item : getKPath(item, path);
  } catch (e) {
    if (e instanceof TonyError) return undefined;
    throw e;
  }
  v = uncomment(v);
  if (!v) return undefined;
  const k = stripComments(clone(v));
  delete k.tag;
  return encode(k);
}
