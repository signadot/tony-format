// The conformance corpus (../../conformance, described in its README), run against
// tony.wasm. The build is go-tony, so it is held to what go-tony/conformance_test.go holds
// go-tony to: each case's contract, and then what is true of go-tony alone -- its normalized
// encoding, libdiff.Reverse, an explained match -- which the corpus records but does not
// require of other implementations. Each test below is the Go test of the same name, check
// for check; where one passes a node to the next, this passes the IRNode, so every node
// crosses the boundary as IR JSON.
//
// The equalities (irEqual, sameDocument, rawEqual) and the txtar reader are written here
// rather than asked of the module, so that the build is not the judge of itself.
//
//     npm run build && npm test

import { after, describe, test } from "node:test";
import { readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

import { irFromJSON, load } from "../index.js";

const corpus = join(dirname(fileURLToPath(import.meta.url)), "..", "..", "conformance");
const tony = await load();

// --- txtar, as golang.org/x/tools/txtar reads it ---------------------------------------

function fixNL(data) {
  return data === "" || data.endsWith("\n") ? data : data + "\n";
}

function isMarker(data) {
  if (!data.startsWith("-- ")) return ["", ""];
  let line = data;
  let after = "";
  const i = data.indexOf("\n");
  if (i >= 0) {
    line = data.slice(0, i);
    after = data.slice(i + 1);
    if (line.endsWith("\r")) line = line.slice(0, -1);
  }
  if (!(line.endsWith(" --") && line.length >= 6)) return ["", ""];
  return [trimSpace(line.slice(3, line.length - 3)), after];
}

function findFileMarker(data) {
  let i = 0;
  for (;;) {
    const [name, after] = isMarker(data.slice(i));
    if (name !== "") return [data.slice(0, i), name, after];
    const j = data.indexOf("\n-- ", i);
    if (j < 0) return [fixNL(data), "", ""];
    i = j + 1;
  }
}

function parseTxtar(data) {
  const files = [];
  let [, name, rest] = findFileMarker(data);
  while (name !== "") {
    const [body, next, after] = findFileMarker(rest);
    files.push({ name, data: body });
    name = next;
    rest = after;
  }
  return files;
}

// Go's strings.TrimSpace: Unicode White_Space, which is not quite JavaScript's \s (U+FEFF).
const goSpace = new Set([
  0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x20, 0x85, 0xa0, 0x1680, 0x2000, 0x2001, 0x2002, 0x2003, 0x2004,
  0x2005, 0x2006, 0x2007, 0x2008, 0x2009, 0x200a, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000,
]);
function trimSpace(s) {
  let i = 0;
  let j = s.length;
  while (i < j && goSpace.has(s.charCodeAt(i))) i++;
  while (j > i && goSpace.has(s.charCodeAt(j - 1))) j--;
  return s.slice(i, j);
}

function loadConformance(op) {
  const path = join(corpus, `${op}.txtar`);
  const byName = new Map();
  const cases = [];
  for (const f of parseTxtar(readFileSync(path, "utf8"))) {
    const at = f.name.indexOf("/");
    if (at < 0) throw new Error(`${path}: section ${JSON.stringify(f.name)} is not <case>/<file>`);
    const name = f.name.slice(0, at);
    let c = byName.get(name);
    if (!c) {
      c = { name, files: new Map() };
      byName.set(name, c);
      cases.push(c);
    }
    c.files.set(f.name.slice(at + 1), f.data);
  }
  cases.sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));
  return cases;
}

// --- the corpus's equalities, over IR as docs/ir.md gives it in JSON --------------------

// canon writes a node as go-tony's ir.Node.MarshalJSON does: its keys in that order, the
// empty ones left out, a string only on a String and a bool only on a Bool. Two nodes are
// equal IR when their canon is the same text, as the Go runner compares marshalled bytes.
function canon(n) {
  if (n === null || n === undefined) return "null";
  const parts = [`"type":${JSON.stringify(n.type)}`];
  if (n.fields?.length) parts.push(`"fields":[${n.fields.map(canon).join(",")}]`);
  if (n.values?.length) parts.push(`"values":[${n.values.map(canon).join(",")}]`);
  if (n.tag) parts.push(`"tag":${JSON.stringify(n.tag)}`);
  if (n.lines?.length) parts.push(`"lines":${JSON.stringify(n.lines)}`);
  if (n.comment != null) parts.push(`"comment":${canon(n.comment)}`);
  if (n.number) parts.push(`"number":${JSON.stringify(n.number)}`);
  if (n.float != null) parts.push(`"float":${Object.is(n.float, -0) ? "-0" : JSON.stringify(n.float)}`);
  if (n.int != null) parts.push(`"int":${BigInt(n.int)}`);
  if (n.type === "String") parts.push(`"string":${JSON.stringify(n.string ?? "")}`);
  if (n.type === "Bool") parts.push(`"bool":${n.bool ? "true" : "false"}`);
  return `{${parts.join(",")}}`;
}

// ir.TagArgs: a composed tag's first label, its arguments, and the rest, "!"-prefixed.
function tagArgs(tag) {
  let head = "";
  let rest = "";
  const args = [];
  let depth = 0;
  let open = 0;
  let argStart = 0;
  for (let i = 0; i < tag.length; i++) {
    switch (tag[i]) {
      case ".":
        if (depth !== 0) continue;
        head = open !== 0 ? tag.slice(0, open) : tag.slice(0, i);
        rest = tag.slice(i + 1);
        return [head, args, "!" + rest];
      case "(":
        if (depth === 0) {
          open = i;
          argStart = i + 1;
        }
        depth++;
        break;
      case ")":
        depth--;
        if (depth !== 0) continue;
        if (i !== argStart && argStart !== 0) args.push(tag.slice(argStart, i));
        argStart = 0;
        break;
      case ",":
        if (depth !== 1) continue;
        if (argStart !== 0) args.push(tag.slice(argStart, i));
        argStart = i + 1;
        break;
    }
  }
  if (rest !== "") rest = "!" + rest;
  head = open !== 0 ? tag.slice(0, open) : tag;
  return [head, args, rest];
}

// ir.StripPresentation: the tag without the labels that say how a value was written.
const presentation = new Set(["!bracket", "!literal", "!hex", "!oct", "!bin", "!exp"]);
function stripPresentationTag(tag) {
  let out = "";
  while (tag !== "") {
    let [hd, args, rest] = tagArgs(tag);
    tag = rest;
    if (presentation.has(hd)) continue;
    if (out.length !== 0) {
      out += ".";
      if (hd.startsWith("!")) hd = hd.slice(1);
    } else if (hd.length > 0 && hd[0] !== "!") {
      out += "!";
    }
    out += hd;
    if (args.length === 0) continue;
    out += `(${args.join(",")})`;
  }
  return out;
}

function stripPresentation(n) {
  if (n == null) return n;
  if (n.tag !== undefined) n.tag = stripPresentationTag(n.tag);
  for (const f of n.fields ?? []) stripPresentation(f);
  for (const v of n.values ?? []) stripPresentation(v);
  stripPresentation(n.comment);
  return n;
}

const clone = (n) => (n == null ? n : structuredClone(n));

// The corpus's equal value: equal IR with presentation tags left out.
function irEqual(a, b) {
  const ja = canon(stripPresentation(clone(a)));
  const jb = canon(stripPresentation(clone(b)));
  return [ja === jb, ja, jb];
}

// sortFields orders every object's fields by key, so that irEqual compares them as a set.
function sortFields(n) {
  if (n == null) return n;
  if (n.type === "Object" && n.fields) {
    const idx = n.fields.map((_, i) => i);
    const key = (i) => canon(n.fields[i]);
    idx.sort((a, b) => (key(a) < key(b) ? -1 : key(a) > key(b) ? 1 : 0));
    const fs = idx.map((i) => n.fields[i]);
    const vs = idx.map((i) => n.values[i]);
    n.fields = fs;
    n.values = vs;
  }
  for (const v of n.values ?? []) sortFields(v);
  sortFields(n.comment);
  return n;
}

// The same document: the same data, with every comment where the other has it.
function sameDocument(a, b) {
  return irEqual(sortFields(clone(a)), sortFields(clone(b)));
}

function uncomment(n) {
  while (n != null && n.type === "Comment") {
    if (!n.values?.length) return null;
    n = n.values[0];
  }
  return n ?? null;
}

// mergeop.RawEqual: the same data, comments and presentation tags left out and fields
// compared as a set.
function rawEqual(doc, pattern) {
  doc = uncomment(doc);
  pattern = uncomment(pattern);
  if (doc === null || pattern === null) return doc === pattern;
  if (doc.type !== pattern.type) return false;
  if (stripPresentationTag(doc.tag ?? "") !== stripPresentationTag(pattern.tag ?? "")) return false;
  switch (doc.type) {
    case "Object": {
      const df = doc.fields ?? [];
      const pf = pattern.fields ?? [];
      if (df.length !== pf.length) return false;
      const pMap = new Map();
      pf.forEach((f, i) => pMap.set(f.string ?? "", pattern.values[i]));
      return df.every((f, i) => pMap.has(f.string ?? "") && rawEqual(doc.values[i], pMap.get(f.string ?? "")));
    }
    case "Array": {
      const dv = doc.values ?? [];
      const pv = pattern.values ?? [];
      return dv.length === pv.length && dv.every((v, i) => rawEqual(v, pv[i]));
    }
    case "String":
      return (doc.string ?? "") === (pattern.string ?? "");
    case "Bool":
      return !!doc.bool === !!pattern.bool;
    case "Null":
      return true;
    case "Number":
      if ((doc.int == null) !== (pattern.int == null)) return false;
      if ((doc.float == null) !== (pattern.float == null)) return false;
      if (doc.int != null) return BigInt(doc.int) === BigInt(pattern.int);
      if (doc.float != null) return doc.float === pattern.float;
      return (doc.number ?? "") === (pattern.number ?? "");
  }
  return false;
}

// ir.Node.Visit walks values, not fields or a line comment's node.
function hasComment(n) {
  let found = false;
  const visit = (x) => {
    found = found || x.type === "Comment" || x.comment != null;
    for (const v of x.values ?? []) visit(v);
  };
  visit(n);
  return found;
}

// --- running a case as testing.T runs one ------------------------------------------------

class Fatal extends Error {}

// A case's T: error records and goes on, fatal records and stops, as t.Errorf and t.Fatalf.
class T {
  errors = [];
  logs = [];
  error(msg) {
    this.errors.push(msg);
  }
  fatal(msg) {
    this.errors.push(msg);
    throw new Fatal(msg);
  }
  log(msg) {
    this.logs.push(msg);
  }
}

function caseNode(t, c, f, comments = false) {
  try {
    return tony.parse(c.files.get(f), { comments });
  } catch (e) {
    t.fatal(`parse ${f}: ${e.message}\n${c.files.get(f)}`);
  }
}

// What a call that should not fail answers; its failure is the case's, fatally.
function must(t, what, f) {
  try {
    return f();
  } catch (e) {
    t.fatal(`${what}: ${e.message}`);
  }
}

// [value, error]: a call whose failure the case looks at.
function attempt(f) {
  try {
    return [f(), null];
  } catch (e) {
    return [null, e];
  }
}

// encode.MustString.
function mustString(t, n) {
  return trimSpace(must(t, "encode", () => tony.encode(n)));
}

function writeWithComments(t, n) {
  return must(t, "encode", () => tony.encode(n, { comments: true }));
}

function checkError(t, err, part) {
  for (const want of trimSpace(part ?? "").split("\n")) {
    if (want !== "" && !err.message.includes(want)) {
      t.error(`error ${JSON.stringify(err.message)} does not say ${JSON.stringify(want)}`);
    }
  }
}

const q = JSON.stringify;
const tally = new Map();

// Cases this build cannot pass, and why. Each still runs, as a todo: its failure is
// printed and counted here, and a known gap that starts passing is reported as such.
const knownGaps = new Map([
  [
    "patch/014",
    "!pipe runs `sed` in a subprocess; js/wasm has no processes, so os/exec refuses it " +
      '(exec: "sed": executable file not found in $PATH)',
  ],
]);

function suite(op, run) {
  const counts = { passed: 0, failed: [], gaps: [], closed: [] };
  tally.set(op, counts);
  describe(op, () => {
    for (const c of loadConformance(op)) {
      const gap = knownGaps.get(`${op}/${c.name}`);
      test(c.name, gap ? { todo: gap } : {}, (ctx) => {
        const t = new T();
        try {
          run(t, c);
        } catch (e) {
          if (!(e instanceof Fatal)) t.errors.push(`threw: ${e.stack ?? e}`);
        }
        for (const l of t.logs) ctx.diagnostic(l);
        if (t.errors.length > 0) {
          (gap ? counts.gaps : counts.failed).push(c.name);
          throw new Error(t.errors.join("\n\n"));
        }
        if (gap) counts.closed.push(c.name);
        else counts.passed++;
      });
    }
  });
}

after(() => {
  for (const [op, { passed, failed, gaps, closed }] of tally) {
    let line = `${op}: ${passed} passed, ${failed.length} failed`;
    if (failed.length) line += ` (${failed.join(" ")})`;
    if (gaps.length) line += `, ${gaps.length} known gap (${gaps.join(" ")})`;
    if (closed.length) line += `, known gap now passing (${closed.join(" ")}): take it out of knownGaps`;
    console.log(line);
  }
});

// --- the tests ----------------------------------------------------------------------------

suite("patch", (t, c) => {
  const doc = caseNode(t, c, "doc.tony");
  const patch = caseNode(t, c, "patch.tony");
  const [got, err] = attempt(() => tony.patch(doc, patch));
  if (c.files.has("error")) {
    if (err === null) t.fatal(`want an error, got\n${mustString(t, got)}`);
    checkError(t, err, c.files.get("error"));
    return;
  }
  if (err !== null) t.fatal(err.message);
  const want = caseNode(t, c, "want.tony");
  const [ok, g, w] = irEqual(got, want);
  if (!ok) t.error(`IR differs\ngot  ${g}\nwant ${w}`);
  // go-tony: the result encodes as want.tony is written.
  const gs = mustString(t, got);
  const ws = trimSpace(c.files.get("want.tony"));
  if (gs !== ws) t.error(`encoding differs\ngot\n${gs}\nwant\n${ws}`);
});

suite("match", (t, c) => {
  const doc = caseNode(t, c, "doc.tony");
  const pat = caseNode(t, c, "match.tony");
  if (c.files.has("error")) {
    const [got, err] = attempt(() => tony.match(doc, pat));
    if (err === null) t.fatal(`want an error, got ${got}`);
    checkError(t, err, c.files.get("error"));
    return;
  }
  const got = must(t, "match", () => tony.match(doc, pat));
  const want = trimSpace(c.files.get("want")) === "true";
  if (got !== want) t.error(`got ${got} want ${want}`);
  // go-tony: asking for an explanation does not change the verdict, and a failed match
  // says why.
  const [why, err] = attempt(() => tony.match(doc, pat, { explain: true }));
  if (err !== null || why.matched !== got) t.error(`explained ${why?.matched}/${err?.message}, plain ${got}`);
  if (!got && why !== null && why.failures === 0) t.error("no failure said why");
});

suite("trim", (t, c) => {
  const doc = caseNode(t, c, "doc.tony");
  const got = must(t, "trim", () => tony.trim(caseNode(t, c, "match.tony"), doc));
  const want = caseNode(t, c, "want.tony");
  const [ok, g, w] = irEqual(got, want);
  if (!ok) t.error(`IR differs\ngot  ${g}\nwant ${w}`);
  const gs = mustString(t, got);
  const ws = mustString(t, want);
  if (gs !== ws) t.error(`encoding differs\ngot\n${gs}\nwant\n${ws}`);
});

suite("diff", (t, c) => {
  const a = caseNode(t, c, "a.tony");
  const b = caseNode(t, c, "b.tony");
  const diff = must(t, "diff", () => tony.diff(a, b));

  // The contract: the diff applies to a and gives b, as data.
  if (diff !== null) {
    const got = must(t, "Patch(a, Diff(a, b))", () => tony.patch(a, diff));
    if (!rawEqual(got, b)) {
      t.error(`Patch(a, Diff(a, b)) is not b\ngot\n${mustString(t, got)}\ndiff\n${mustString(t, diff)}`);
    }
  }
  if (!c.files.has("diff.tony")) {
    if (diff !== null) t.error(`want no diff, got\n${mustString(t, diff)}`);
    return;
  }
  // The recorded diff applies too, whoever produced it.
  const got = must(t, "Patch(a, diff.tony)", () => tony.patch(a, caseNode(t, c, "diff.tony")));
  if (!rawEqual(got, b)) t.error(`Patch(a, diff.tony) is not b\ngot\n${mustString(t, got)}`);

  // go-tony: Diff produces diff.tony as written, and reverses twice to itself.
  if (diff === null) t.fatal(`got no diff, want\n${c.files.get("diff.tony")}`);
  const gotS = mustString(t, diff);
  const w = trimSpace(c.files.get("diff.tony"));
  if (gotS !== w) t.error(`diff differs\ngot\n${gotS}\nwant\n${w}`);
  const rev = must(t, "reverse", () => tony.reverse(diff));
  const revrev = must(t, "reverse", () => tony.reverse(rev));
  const r = mustString(t, revrev);
  if (r !== gotS) t.error(`Reverse(Reverse(diff)) != diff\n${gotS}\n---\n${r}`);
});

suite("parse", (t, c) => {
  const got = caseNode(t, c, "in.tony");
  const want = must(t, "ir.json", () => irFromJSON(c.files.get("ir.json")));
  let [ok, g, w] = irEqual(got, want);
  if (!ok) t.error(`IR differs\ngot  ${g}\nwant ${w}`);
  // The contract: encoded.tony, and the implementation's own encoding, read back as the
  // same value.
  [ok, g, w] = irEqual(caseNode(t, c, "encoded.tony"), got);
  if (!ok) t.error(`encoded.tony reads as another value\ngot  ${g}\nwant ${w}`);
  const enc = mustString(t, got);
  const [back, err] = attempt(() => tony.parse(enc));
  if (err !== null) t.fatal(`own encoding does not parse: ${err.message}\n${enc}`);
  [ok, g, w] = irEqual(back, got);
  if (!ok) t.error(`own encoding reads as another value\ngot  ${g}\nwant ${w}`);

  // go-tony: the IR is ir.json with its presentation tags too, and the normalized
  // encoding is encoded.tony.
  if (canon(got) !== canon(want)) t.error(`IR with presentation differs\ngot  ${canon(got)}\nwant ${canon(want)}`);
  const ws = trimSpace(c.files.get("encoded.tony"));
  if (enc !== ws) t.error(`encoding differs\ngot\n${enc}\nwant\n${ws}`);
  const again = mustString(t, back);
  if (again !== enc) t.error(`a second pass wrote\n${again}\nafter\n${enc}`);
});

suite("refuse", (t, c) => {
  // An in.json is refused read as IR. The module reads IR wherever it takes a node,
  // so encoding it is reading it: the error is go-tony's IR JSON reader's.
  if (c.files.has("in.json")) {
    const src = c.files.get("in.json");
    const [out, err] = attempt(() => tony.encode(irFromJSON(src), { comments: true }));
    if (err === null) t.fatal(`accepted ${src} as IR, written\n${out}`);
    checkError(t, err, c.files.get("error"));
    return;
  }
  // An in.tony is refused read with comments dropped and read with them kept.
  for (const comments of [false, true]) {
    const [n, err] = attempt(() => tony.parse(c.files.get("in.tony"), { comments }));
    if (err === null) t.fatal(`accepted ${q(c.files.get("in.tony"))} (comments kept: ${comments}) as\n${mustString(t, n)}`);
    checkError(t, err, c.files.get("error"));
  }
});

suite("comments", (t, c) => {
  const got = caseNode(t, c, "in.tony", true);
  const want = must(t, "ir.json", () => irFromJSON(c.files.get("ir.json")));
  let [ok, g, w] = irEqual(got, want);
  if (!ok) t.error(`IR differs\ngot  ${g}\nwant ${w}`);
  // The contract: encoded.tony, and the implementation's own encoding with comments, read
  // back with every comment where it was.
  [ok, g, w] = irEqual(caseNode(t, c, "encoded.tony", true), got);
  if (!ok) t.error(`encoded.tony reads as another document\ngot  ${g}\nwant ${w}`);
  const enc = writeWithComments(t, got);
  const [back, err] = attempt(() => tony.parse(enc, { comments: true }));
  if (err !== null) t.fatal(`own encoding does not parse: ${err.message}\n${enc}`);
  [ok, g, w] = irEqual(back, got);
  if (!ok) t.error(`own encoding reads as another document\ngot  ${g}\nwant ${w}`);

  // go-tony: the IR is ir.json with its presentation tags too, the encoding is
  // encoded.tony, and writing what it reads back changes nothing.
  if (canon(got) !== canon(want)) t.error(`IR with presentation differs\ngot  ${canon(got)}\nwant ${canon(want)}`);
  if (enc !== c.files.get("encoded.tony")) t.error(`encoding differs\ngot\n${q(enc)}\nwant\n${q(c.files.get("encoded.tony"))}`);
  const again = writeWithComments(t, back);
  if (again !== enc) t.error(`a second pass wrote\n${q(again)}\nafter\n${q(enc)}`);
});

suite("patch-comments", (t, c) => {
  const keep = (f) => caseNode(t, c, f, true);
  const [kept, err] = attempt(() => tony.patch(keep("doc.tony"), keep("patch.tony"), { comments: true }));
  const [, plainErr] = attempt(() => tony.patch(keep("doc.tony"), keep("patch.tony")));
  if (c.files.has("error")) {
    if (err === null || plainErr === null) {
      t.fatal(`want a refusal with comments kept and without: got ${err?.message}, ${plainErr?.message}`);
    }
    checkError(t, err, c.files.get("error"));
    return;
  }
  if (err !== null) t.fatal(err.message);
  let [ok, g, w] = irEqual(kept, keep("want.tony"));
  if (!ok) t.error(`comments kept: IR differs\ngot  ${g}\nwant ${w}`);
  // The contract without the option: no comment survives, neither the patch's nor the
  // document's, and the data is the same.
  const dropped = must(t, "patch", () => tony.patch(keep("doc.tony"), keep("patch.tony")));
  if (hasComment(dropped)) t.error(`comments dropped: one survived\n${writeWithComments(t, dropped)}`);
  [ok, g, w] = irEqual(dropped, caseNode(t, c, "want.tony"));
  if (!ok) t.error(`comments dropped: IR differs\ngot  ${g}\nwant ${w}`);
  // go-tony: the kept result is written as want.tony is.
  if (c.files.has("gap")) {
    t.log(`go-tony's encoding is not checked: ${trimSpace(c.files.get("gap"))}`);
  } else {
    const gs = writeWithComments(t, kept);
    if (gs !== c.files.get("want.tony")) t.error(`encoding differs\ngot\n${q(gs)}\nwant\n${q(c.files.get("want.tony"))}`);
  }
});

suite("diff-comments", (t, c) => {
  const a = caseNode(t, c, "a.tony", true);
  const b = caseNode(t, c, "b.tony", true);

  // Asked about comments: a delta, and it arrives at b, comments included.
  const d = must(t, "DiffWith", () => tony.diff(a, b, { comments: true }));
  if (d === null) t.fatal("no delta between documents whose comments differ");
  const got = must(t, "Patch(a, DiffWith(a, b))", () => tony.patch(a, d, { comments: true }));
  let [ok, g, w] = sameDocument(got, b);
  if (!ok) t.error(`Patch(a, DiffWith(a, b)) is not b\ngot  ${g}\nwant ${w}`);
  if (c.files.has("diff.tony")) {
    const got = must(t, "Patch(a, diff.tony)", () =>
      tony.patch(a, caseNode(t, c, "diff.tony", true), { comments: true }),
    );
    [ok, g, w] = sameDocument(got, b);
    if (!ok) t.error(`Patch(a, diff.tony) is not b\ngot  ${g}\nwant ${w}`);
    // go-tony: DiffWith writes diff.tony as recorded.
    const gs = writeWithComments(t, d);
    if (gs !== c.files.get("diff.tony")) t.error(`diff differs\ngot\n${q(gs)}\nwant\n${q(c.files.get("diff.tony"))}`);
  }

  // Not asked: blind. The same data diffs to nothing, and other data to a delta that
  // arrives at b's data.
  const plain = must(t, "Diff", () => tony.diff(a, b));
  if (rawEqual(a, b)) {
    if (plain !== null) t.error(`a comment-only change has a plain diff\n${writeWithComments(t, plain)}`);
    return;
  }
  if (plain === null) t.fatal("no plain diff between different data");
  const pgot = must(t, "Patch(a, Diff(a, b))", () => tony.patch(a, plain));
  if (!rawEqual(pgot, b)) t.error(`Patch(a, Diff(a, b)) is not b's data\n${writeWithComments(t, pgot)}`);
});

suite("match-comments", (t, c) => {
  const got = must(t, "match", () => tony.match(caseNode(t, c, "doc.tony", true), caseNode(t, c, "match.tony", true)));
  const want = trimSpace(c.files.get("want")) === "true";
  if (got !== want) t.error(`got ${got} want ${want}`);
});
