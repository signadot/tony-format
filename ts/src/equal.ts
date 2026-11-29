// The corpus's three notions of equality (conformance/README.md, Equality).

import { type Node, clone, stripPresentation } from "./ir.ts";
import { toJSON } from "./irjson.ts";

function stripPres(n: Node): Node {
  const t = stripPresentation(n.tag);
  if (t) n.tag = t;
  else delete n.tag;
  n.fields?.forEach(stripPres);
  n.values?.forEach(stripPres);
  if (n.comment) stripPres(n.comment);
  return n;
}

// valueJSON is the JSON form equal values share: the IR with presentation tags
// left out.
export function valueJSON(n: Node | undefined): string {
  return n === undefined ? "null" : toJSON(stripPres(clone(n)));
}

// equalValue: equal IR -- type, tag, the fields of an object in order, values and
// comments -- with presentation tags left out.
export function equalValue(a: Node | undefined, b: Node | undefined): boolean {
  return valueJSON(a) === valueJSON(b);
}

// uncomment answers the value a head comment node stands for, or undefined for a
// comment with none.
export function uncomment(n: Node | undefined): Node | undefined {
  while (n && n.type === "Comment") {
    n = n.values && n.values.length ? n.values[0] : undefined;
  }
  return n;
}

// stripComments answers n with every comment left out, in place.
export function stripComments(n: Node): Node {
  const u = uncomment(n);
  if (!u) return { type: "Null" };
  delete u.comment;
  if (u.values) u.values = u.values.map(stripComments);
  if (u.fields) u.fields = u.fields.map(stripComments);
  return u;
}

export function sortFields(n: Node): Node {
  if (n.type === "Object" && n.fields && n.values) {
    const idx = n.fields.map((_, i) => i);
    const key = n.fields.map((f) => toJSON(f));
    idx.sort((a, b) => (key[a] < key[b] ? -1 : key[a] > key[b] ? 1 : a - b));
    const fs = idx.map((i) => n.fields![i]);
    const vs = idx.map((i) => n.values![i]);
    n.fields = fs;
    n.values = vs;
  }
  n.values?.forEach(sortFields);
  if (n.comment) sortFields(n.comment);
  return n;
}

// sameData: equal values with comments left out and the fields of an object
// compared as a set.
export function sameData(a: Node | undefined, b: Node | undefined): boolean {
  const f = (n: Node | undefined) => (n === undefined ? undefined : sortFields(stripComments(clone(n))));
  return equalValue(f(a), f(b));
}

// sameDocument: equal values with the fields of an object compared as a set,
// comments included.
export function sameDocument(a: Node | undefined, b: Node | undefined): boolean {
  const f = (n: Node | undefined) => (n === undefined ? undefined : sortFields(clone(n)));
  return equalValue(f(a), f(b));
}

export function hasComment(n: Node): boolean {
  if (n.type === "Comment" || n.comment) return true;
  return (n.values ?? []).some(hasComment) || (n.fields ?? []).some(hasComment);
}
