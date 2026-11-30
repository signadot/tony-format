// The conformance corpus (../../conformance, described in its README), run
// against this implementation. Each file's checks are the contract the README's
// table states for it, and only that: go-tony's normalized encoding, its error
// messages, its exact diffs and its explanations are held of go-tony alone.

import { describe, it } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { execFileSync } from "node:child_process";
import { parseTxtar, cases, type Case } from "./txtar.ts";
import {
  type Node,
  parse,
  encode,
  patch,
  match,
  trim,
  diff,
  fromJSON,
  valueJSON,
  equalValue,
  sameData,
  sameDocument,
  hasComment,
  clone,
  type PatchOptions,
  TonyError,
} from "../src/index.ts";

const corpus = new URL("../../conformance/", import.meta.url);

function load(file: string): Case[] {
  return cases(parseTxtar(readFileSync(new URL(file + ".txtar", corpus), "utf8")));
}

function part(c: Case, name: string): string {
  const s = c.files.get(name);
  if (s === undefined) throw new Error(`case ${c.name} has no ${name}`);
  return s;
}

// read parses a part, which must hold a document.
function read(c: Case, name: string, comments = false): Node {
  const n = parse(part(c, name), { comments });
  if (n === undefined) throw new Error(`${name} holds no document`);
  return n;
}

// !pipe runs a program; the library leaves how to the host, and this is the host.
const pipe = (cmd: string, input: string): string =>
  execFileSync("/bin/sh", ["-c", cmd], { input, encoding: "utf8" });

const opts = (comments = false): PatchOptions => ({ comments, pipe });

function assertEqualValue(got: Node | undefined, want: Node | undefined, what: string) {
  if (!equalValue(got, want)) {
    assert.fail(`${what}\ngot  ${valueJSON(got)}\nwant ${valueJSON(want)}`);
  }
}

function show(n: Node | undefined, comments = false): string {
  if (n === undefined) return "(none)";
  try {
    return encode(n, { comments });
  } catch (e) {
    return `(unencodable: ${(e as Error).message}) ${valueJSON(n)}`;
  }
}

function runParse(file: string, comments: boolean) {
  describe(file, () => {
    for (const c of load(file)) {
      it(c.name, () => {
        const got = read(c, "in.tony", comments);
        const want = fromJSON(part(c, "ir.json"));
        assertEqualValue(got, want, "in.tony reads as another value than ir.json");
        assertEqualValue(read(c, "encoded.tony", comments), got, "encoded.tony reads as another value");
        const enc = encode(got, { comments });
        let back: Node | undefined;
        try {
          back = parse(enc, { comments });
        } catch (e) {
          assert.fail(`own encoding does not parse: ${(e as Error).message}\n${enc}`);
        }
        assertEqualValue(back, got, `own encoding reads as another value\n${enc}`);
      });
    }
  });
}

runParse("parse", false);
runParse("comments", true);

describe("refuse", () => {
  for (const c of load("refuse")) {
    it(c.name, () => {
      // An in.json is refused read as IR: fromJSON says so with a "json:" error,
      // and anything else thrown is a bug, not a refusal.
      if (c.files.has("in.json")) {
        const src = part(c, "in.json");
        let n: Node;
        try {
          n = fromJSON(src);
        } catch (e) {
          if (e instanceof Error && e.message.startsWith("json:")) return;
          throw e;
        }
        assert.fail(`accepted ${src} as IR ${valueJSON(n)}`);
      }
      // An in.tony is refused read with comments dropped and with them kept.
      for (const comments of [false, true]) {
        let n: Node | undefined;
        try {
          n = parse(part(c, "in.tony"), { comments });
        } catch (e) {
          if (e instanceof TonyError) continue;
          throw e;
        }
        assert.fail(`accepted ${JSON.stringify(part(c, "in.tony"))} (comments kept: ${comments}) as ${valueJSON(n)}`);
      }
    });
  }
});

describe("patch", () => {
  for (const c of load("patch")) {
    it(c.name, () => {
      const doc = read(c, "doc.tony");
      const p = read(c, "patch.tony");
      if (c.files.has("error")) {
        let got: Node | undefined;
        try {
          got = patch(doc, p, opts());
        } catch (e) {
          if (e instanceof TonyError) return;
          throw e;
        }
        assert.fail(`want a refusal, got\n${show(got)}`);
      }
      assertEqualValue(patch(doc, p, opts()), read(c, "want.tony"), "patch result differs");
    });
  }
});

describe("match", () => {
  for (const c of load("match")) {
    it(c.name, () => {
      const doc = read(c, "doc.tony");
      const m = read(c, "match.tony");
      if (c.files.has("error")) {
        let got: boolean;
        try {
          got = match(doc, m);
        } catch (e) {
          if (e instanceof TonyError) return;
          throw e;
        }
        assert.fail(`want a refusal, got ${got}`);
      }
      const want = part(c, "want").trim() === "true";
      assert.equal(match(doc, m), want);
    });
  }
});

describe("trim", () => {
  for (const c of load("trim")) {
    it(c.name, () => {
      assertEqualValue(trim(read(c, "match.tony"), read(c, "doc.tony")), read(c, "want.tony"), "trim result differs");
    });
  }
});

describe("diff", () => {
  for (const c of load("diff")) {
    it(c.name, () => {
      const a = read(c, "a.tony");
      const b = read(c, "b.tony");
      const d = diff(clone(a), clone(b));
      // The contract: the diff applies to a and gives b, as data. No diff
      // applies as a itself.
      const got = d === undefined ? clone(a) : patch(clone(a), d, opts());
      assert.ok(sameData(got, b), `patch(a, diff(a, b)) is not b\ngot\n${show(got)}\ndiff\n${show(d)}`);
      if (!c.files.has("diff.tony")) {
        assert.equal(d, undefined, `want no diff, got\n${show(d)}`);
        return;
      }
      // The recorded diff applies too, whoever produced it.
      const rec = patch(clone(a), read(c, "diff.tony"), opts());
      assert.ok(sameData(rec, b), `patch(a, diff.tony) is not b\ngot\n${show(rec)}`);
    });
  }
});

describe("patch-comments", () => {
  for (const c of load("patch-comments")) {
    it(c.name, () => {
      const doc = () => read(c, "doc.tony", true);
      const p = () => read(c, "patch.tony", true);
      if (c.files.has("error")) {
        for (const comments of [true, false]) {
          let got: Node | undefined;
          const d = doc(),
            pp = p();
          try {
            got = patch(d, pp, opts(comments));
          } catch (e) {
            if (e instanceof TonyError) continue;
            throw e;
          }
          assert.fail(`want a refusal with comments ${comments ? "kept" : "dropped"}, got\n${show(got, true)}`);
        }
        return;
      }
      const kept = patch(doc(), p(), opts(true));
      assertEqualValue(kept, read(c, "want.tony", true), "comments kept: result differs");
      // Without the option no comment survives, the patch's nor the document's,
      // and the data is want's.
      const dropped = patch(doc(), p(), opts(false));
      assert.ok(dropped === undefined || !hasComment(dropped), `comments dropped: one survived\n${show(dropped, true)}`);
      assertEqualValue(dropped, read(c, "want.tony"), "comments dropped: result differs");
    });
  }
});

describe("match-comments", () => {
  for (const c of load("match-comments")) {
    it(c.name, () => {
      const want = part(c, "want").trim() === "true";
      assert.equal(match(read(c, "doc.tony", true), read(c, "match.tony", true)), want);
    });
  }
});

describe("diff-comments", () => {
  for (const c of load("diff-comments")) {
    it(c.name, () => {
      const a = read(c, "a.tony", true);
      const b = read(c, "b.tony", true);
      // Asked about comments: patching a with the diff, keeping comments, is b.
      const d = diff(clone(a), clone(b), { comments: true });
      const got = d === undefined ? clone(a) : patch(clone(a), d, opts(true));
      assert.ok(sameDocument(got, b), `patch(a, diff(a, b)) is not b\ngot\n${show(got, true)}\ndiff\n${show(d, true)}`);
      if (c.files.has("diff.tony")) {
        const rec = patch(clone(a), read(c, "diff.tony", true), opts(true));
        assert.ok(sameDocument(rec, b), `patch(a, diff.tony) is not b\ngot\n${show(rec, true)}`);
      }
      // Not asked: blind. The same data diffs to nothing, other data to a delta
      // giving b's data.
      const plain = diff(clone(a), clone(b));
      if (sameData(a, b)) {
        assert.equal(plain, undefined, `a comment-only change has a plain diff\n${show(plain, true)}`);
        return;
      }
      assert.notEqual(plain, undefined, "no plain diff between different data");
      const pgot = patch(clone(a), plain!, opts());
      assert.ok(sameData(pgot, b), `patch(a, diff(a, b)) is not b's data\n${show(pgot, true)}`);
    });
  }
});
