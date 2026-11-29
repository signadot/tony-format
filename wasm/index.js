// tony-wasm: go-tony, built to WebAssembly, behind a typed API. index.d.ts documents it.
//
// The module is go-tony/wasm. It sets one object on globalThis, under a name this loader
// chooses, whose functions take Tony text or IR JSON and answer a plain object -- the value,
// or {error} -- so that nothing thrown in Go crosses into JavaScript. This file turns those
// answers into values and TonyErrors, and IR JSON into IRNode objects and back.

import "./wasm_exec.js";

/** An error go-tony reported: a document it refused, a patch it could not apply. */
export class TonyError extends Error {
  constructor(message) {
    super(message);
    this.name = "TonyError";
  }
}

/**
 * Reads IR JSON (docs/ir.md) into an IRNode. An "int" is a number when it is a safe
 * integer and a bigint when it is not, so no integer loses digits.
 */
export function irFromJSON(text) {
  return JSON.parse(text, function (key, value, context) {
    if (key === "int" && typeof value === "number" && !Number.isSafeInteger(value)) {
      return BigInt(context.source);
    }
    return value;
  });
}

/** Writes an IRNode as IR JSON, a bigint "int" with all its digits and -0 as -0. */
export function irToJSON(node) {
  return JSON.stringify(node, (_key, value) => {
    if (typeof value === "bigint") return JSON.rawJSON(value.toString());
    if (Object.is(value, -0)) return JSON.rawJSON("-0");
    return value;
  });
}

function nodeArg(n, what) {
  if (typeof n === "string") return n;
  if (n !== null && typeof n === "object") return { ir: irToJSON(n) };
  throw new TypeError(`${what}: want Tony text or an IRNode, got ${n === null ? "null" : typeof n}`);
}

function answer(res) {
  if (res.error !== undefined) throw new TonyError(res.error);
  return res;
}

function irAnswer(res) {
  const { ir } = answer(res);
  return ir === null ? null : irFromJSON(ir);
}

class Tony {
  #api;

  constructor(api) {
    this.#api = api;
  }

  parse(text, opts) {
    if (typeof text !== "string") throw new TypeError(`parse: want Tony text, got ${typeof text}`);
    return irAnswer(this.#api.parse(text, opts));
  }

  encode(node, opts) {
    return answer(this.#api.encode(nodeArg(node, "encode"), opts)).tony;
  }

  patch(doc, patch, opts) {
    return irAnswer(this.#api.patch(nodeArg(doc, "patch: doc"), nodeArg(patch, "patch: patch"), opts));
  }

  match(doc, pattern, opts) {
    const res = answer(this.#api.match(nodeArg(doc, "match: doc"), nodeArg(pattern, "match: pattern"), opts));
    if (opts?.explain) {
      return { matched: res.matched, failures: res.failures, explanation: res.explanation };
    }
    return res.matched;
  }

  trim(match, doc) {
    return irAnswer(this.#api.trim(nodeArg(match, "trim: match"), nodeArg(doc, "trim: doc")));
  }

  diff(from, to, opts) {
    return irAnswer(this.#api.diff(nodeArg(from, "diff: from"), nodeArg(to, "diff: to"), opts));
  }

  reverse(diff) {
    return irAnswer(this.#api.reverse(nodeArg(diff, "reverse")));
  }
}

let loads = 0;

async function wasmBytes(source) {
  if (source instanceof WebAssembly.Module) return source;
  if (source instanceof ArrayBuffer || ArrayBuffer.isView(source)) return source;
  if (typeof Response !== "undefined" && source instanceof Response) return source.arrayBuffer();
  const url = source === undefined ? new URL("./tony.wasm", import.meta.url) : new URL(source, import.meta.url);
  if (url.protocol === "file:") {
    const { readFile } = await import("node:fs/promises");
    return readFile(url);
  }
  const res = await fetch(url);
  if (!res.ok) throw new Error(`fetching ${url}: ${res.status} ${res.statusText}`);
  return res.arrayBuffer();
}

/**
 * Loads the module and answers its API. source is where tony.wasm is -- a URL or path,
 * its bytes, a fetch Response or a compiled WebAssembly.Module -- and defaults to the
 * tony.wasm beside this file. Each call starts an instance of its own.
 */
export async function load(source) {
  const go = new globalThis.Go();
  const name = `__tonyWasm_${++loads}_${Math.random().toString(36).slice(2)}`;
  go.argv = ["tony-wasm", name];
  const bytes = await wasmBytes(source);
  const instance =
    bytes instanceof WebAssembly.Module
      ? await WebAssembly.instantiate(bytes, go.importObject)
      : (await WebAssembly.instantiate(bytes, go.importObject)).instance;
  // run returns when the program exits, which it does not: main sets its API and waits.
  go.run(instance);
  const api = globalThis[name];
  delete globalThis[name];
  if (api === undefined) throw new Error("tony.wasm started without setting its API");
  return new Tony(api);
}
