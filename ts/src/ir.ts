// The Tony IR, as docs/ir.md gives it: a recursive tagged union which is its own
// JSON form. A node is a plain object; nothing here points back at a parent.

export type Type = "Null" | "Bool" | "Number" | "String" | "Array" | "Object" | "Comment";

export interface Node {
  type: Type;
  tag?: string;
  // Object: fields[i] is the key of values[i]. A key is a String, a Number
  // holding an int, or a Null (a merge key).
  fields?: Node[];
  // Object and Array values; a Comment's one wrapped value.
  values?: Node[];
  string?: string;
  bool?: boolean;
  // An integer is held exactly, as a bigint.
  int?: bigint;
  float?: number;
  // A number neither int nor float holds; this implementation never makes one.
  number?: string;
  // A Comment's text, or a folded string's parts.
  lines?: string[];
  // A value's line comment (and, on the root, the document's trailing comments).
  comment?: Node;
}

export function nullNode(tag?: string): Node {
  const n: Node = { type: "Null" };
  if (tag) n.tag = tag;
  return n;
}

export function boolNode(b: boolean): Node {
  return { type: "Bool", bool: b };
}

export function stringNode(s: string): Node {
  return { type: "String", string: s };
}

export function intNode(i: bigint): Node {
  return { type: "Number", int: i };
}

export function floatNode(f: number): Node {
  return { type: "Number", float: f };
}

export function objectNode(fields: Node[], values: Node[], tag?: string): Node {
  const n: Node = { type: "Object", fields, values };
  if (tag) n.tag = tag;
  return n;
}

export function arrayNode(values: Node[], tag?: string): Node {
  const n: Node = { type: "Array", values };
  if (tag) n.tag = tag;
  return n;
}

export function clone(n: Node): Node {
  const c: Node = { ...n };
  if (n.fields) c.fields = n.fields.map(clone);
  if (n.values) c.values = n.values.map(clone);
  if (n.lines) c.lines = n.lines.slice();
  if (n.comment) c.comment = clone(n.comment);
  return c;
}

// keyName names an object key for lookups and duplicate checks: strings and ints
// live apart, and a merge key (Null) has no name.
export function keyName(k: Node): string | undefined {
  switch (k.type) {
    case "String":
      return "s:" + k.string;
    case "Number":
      return k.int !== undefined ? "i:" + k.int.toString() : undefined;
    default:
      return undefined;
  }
}

// ---- tags ----

export const BracketTag = "!bracket";
export const LiteralTag = "!literal";
export const HexTag = "!hex";
export const OctTag = "!oct";
export const BinTag = "!bin";
export const ExpTag = "!exp";
export const SparseArrayTag = "!sparsearray";

const presentation = new Set([BracketTag, LiteralTag, HexTag, OctTag, BinTag, ExpTag]);

export function isPresentation(label: string): boolean {
  return presentation.has(label);
}

export interface TagLabel {
  // the label, '!' prefixed, without its arguments
  head: string;
  args: string[];
  // the labels composed after this one, '!' prefixed, or ""
  rest: string;
}

// tagArgs splits a composed tag `!a(x,y).b.c` into its first label, that label's
// arguments, and the rest (`!b.c`). A '.' or ',' inside parentheses belongs to an
// argument.
export function tagArgs(tag: string): TagLabel {
  let depth = 0;
  let open = -1;
  let argStart = -1;
  const args: string[] = [];
  for (let i = 0; i < tag.length; i++) {
    const c = tag[i];
    if (c === "." && depth === 0) {
      const head = open >= 0 ? tag.slice(0, open) : tag.slice(0, i);
      return { head, args, rest: "!" + tag.slice(i + 1) };
    }
    if (c === "(") {
      if (depth === 0) {
        open = i;
        argStart = i + 1;
      }
      depth++;
    } else if (c === ")") {
      depth--;
      if (depth === 0) {
        if (argStart >= 0 && i !== argStart) args.push(tag.slice(argStart, i));
        argStart = -1;
      }
    } else if (c === "," && depth === 1) {
      if (argStart >= 0) args.push(tag.slice(argStart, i));
      argStart = i + 1;
    }
  }
  const head = open >= 0 ? tag.slice(0, open) : tag;
  return { head, args, rest: "" };
}

export function tagLabels(tag: string | undefined): TagLabel[] {
  const res: TagLabel[] = [];
  let t = tag ?? "";
  while (t !== "") {
    const l = tagArgs(t);
    res.push(l);
    t = l.rest;
  }
  return res;
}

function labelText(l: { head: string; args: string[] }): string {
  return l.args.length ? `${l.head}(${l.args.join(",")})` : l.head;
}

// tagJoin writes labels back as one tag: only the first carries the '!'.
export function tagJoin(labels: { head: string; args: string[] }[]): string {
  let s = "";
  for (const l of labels) {
    const t = labelText(l);
    if (s === "") s = t.startsWith("!") ? t : "!" + t;
    else s += "." + (t.startsWith("!") ? t.slice(1) : t);
  }
  return s;
}

// tagCompose puts the label head(args) in front of tag.
export function tagCompose(head: string, args: string[], tag?: string): string {
  const first = labelText({ head, args });
  if (!tag) return first;
  return first + "." + tag.slice(1);
}

export function tagFilter(tag: string | undefined, drop: (head: string) => boolean): string {
  return tagJoin(tagLabels(tag).filter((l) => !drop(l.head)));
}

export function stripPresentation(tag: string | undefined): string {
  return tagFilter(tag, isPresentation);
}

export function tagRemove(tag: string | undefined, what: string): string {
  return tagFilter(tag, (h) => h === what);
}

export function tagHas(tag: string | undefined, what: string): boolean {
  return tagLabels(tag).some((l) => l.head === what);
}

export function tagGet(tag: string | undefined, what: string): TagLabel | undefined {
  return tagLabels(tag).find((l) => l.head === what);
}

// withTag sets n's tag, dropping the property when it is empty.
export function setTag(n: Node, tag: string | undefined): Node {
  if (tag) n.tag = tag;
  else delete n.tag;
  return n;
}
