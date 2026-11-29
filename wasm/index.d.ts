// tony-wasm: go-tony built to WebAssembly (go-tony/wasm), behind a typed API.
//
// Every operation is go-tony's own, so this package and go-tony cannot disagree; the
// conformance runner in test/ holds the build to the whole of conformance/.
//
//     import { load } from "tony-wasm";
//     const tony = await load();
//     const doc = tony.parse("a: 1\n");
//     const next = tony.patch(doc, "b: 2\n");
//     tony.encode(next);                    // "a: 1\nb: 2\n"
//
// Loading the module sets globalThis.Go (wasm_exec.js, from the Go that built it) and, when
// they are absent, globalThis.fs and globalThis.process stubs that refuse everything; go-tony
// reaches no file through them.

/** The type of an IR node, as docs/ir.md writes it. */
export type IRType = "Object" | "Array" | "String" | "Bool" | "Number" | "Null" | "Comment";

/**
 * A Tony value as go-tony's IR (docs/ir.md), in its JSON form. Fields that are empty are
 * absent.
 */
export interface IRNode {
  type: IRType;
  /** The value's tag, such as "!replace" or "!a.b(x)". */
  tag?: string;
  /** An Object's keys, one per value: String, Number (int keys) or Null (a merge key). */
  fields?: IRNode[];
  /** An Object's or an Array's values; a Comment's one value, the node it heads. */
  values?: IRNode[];
  /** A String's value. */
  string?: string;
  /** A Bool's value. */
  bool?: boolean;
  /** A Number as written, when neither int nor float holds it. */
  number?: string;
  /** An integer Number: a number when it is a safe integer, a bigint when it is not. */
  int?: number | bigint;
  /** A Number that is not an integer. */
  float?: number;
  /** A Comment's lines, or a multiline String's folding. */
  lines?: string[];
  /** The comment on the line of this value. */
  comment?: IRNode;
}

/**
 * A node argument: an IRNode, or Tony text, which is parsed first -- with comments when the
 * call keeps them (`comments: true`) and without otherwise. To read text one way and
 * operate another, parse it first and pass the IRNode.
 */
export type Input = IRNode | string;

/** An error go-tony reported, with its message. */
export class TonyError extends Error {
  name: "TonyError";
}

export interface CommentOption {
  /**
   * Keep comments. parse: parse.ParseComments; encode: encode.EncodeComments; patch:
   * mergeop.Comments; diff: tony.DiffComments. Off by default, as in go-tony: a patch
   * then answers with no comment at all, and a diff neither compares nor carries them.
   */
  comments?: boolean;
}

export interface Explanation {
  /** What the match answered. */
  matched: boolean;
  /** How many failing places the explanation names; 0 when the match succeeded. */
  failures: number;
  /** go-tony's account of why, one failure per line: tony.Explanation.String. */
  explanation: string;
}

export interface Tony {
  /** Reads a Tony document. Throws TonyError for a document Tony refuses. */
  parse(text: string, opts?: CommentOption): IRNode;

  /** Writes a node as Tony text, in go-tony's normalized form, ending in a newline. */
  encode(node: Input, opts?: CommentOption): string;

  /**
   * Applies patch to doc: tony.Patch. null is a deletion, the patch removing the document.
   * Throws TonyError for a patch go-tony refuses. Neither argument is changed.
   *
   * Every operation is go-tony's, and what needs the host differs here: !pipe runs a
   * command, and WebAssembly has no processes, so a patch using it throws TonyError with
   * os/exec's message (exec: "<command>": executable file not found in $PATH); and the
   * module is given no environment, so getenv() in an expression (a !let's) answers "".
   */
  patch(doc: Input, patch: Input, opts?: CommentOption): IRNode | null;

  /** Whether doc matches pattern: tony.Match. Comments are not part of what is matched. */
  match(doc: Input, pattern: Input, opts?: { explain?: false }): boolean;
  /** Whether doc matches pattern, and why: tony.Match with tony.Explaining. */
  match(doc: Input, pattern: Input, opts: { explain: true }): Explanation;

  /** The part of doc that match names: tony.Trim. */
  trim(match: Input, doc: Input): IRNode | null;

  /**
   * The patch that takes from to to: tony.DiffWith. null when there is no difference. Diff
   * is order-blind: patching from with it gives to's data, with Patch's field order.
   */
  diff(from: Input, to: Input, opts?: CommentOption): IRNode | null;

  /** The diff that undoes diff: libdiff.Reverse. */
  reverse(diff: Input): IRNode;
}

/**
 * Loads tony.wasm and answers its API. source is where the module is -- a URL or a path
 * relative to this package, its bytes, a fetch Response, or a compiled WebAssembly.Module --
 * and defaults to the tony.wasm beside index.js. Each call starts an instance of its own.
 */
export function load(source?: string | URL | ArrayBuffer | ArrayBufferView | Response | WebAssembly.Module): Promise<Tony>;

/** Reads IR JSON into an IRNode, an int past 2^53 as a bigint. */
export function irFromJSON(text: string): IRNode;

/** Writes an IRNode as IR JSON, a bigint int with all its digits. */
export function irToJSON(node: IRNode): string;
