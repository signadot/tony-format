// What the wrapper adds to go-tony, which the corpus does not reach: integers past 2^53
// crossing both ways, refusals as TonyErrors, and the shapes index.d.ts promises.

import assert from "node:assert/strict";
import { test } from "node:test";

import { TonyError, irFromJSON, irToJSON, load } from "../index.js";

const tony = await load();

test("an int past 2^53 keeps its digits", () => {
  const doc = tony.parse("n: 9007199254740993\nm: 7\n");
  assert.equal(doc.values[0].int, 9007199254740993n);
  assert.equal(doc.values[1].int, 7);
  assert.equal(tony.encode(doc), "n: 9007199254740993\nm: 7\n");
  assert.equal(irToJSON(irFromJSON('{"type":"Number","int":-9223372036854775808}')), '{"type":"Number","int":-9223372036854775808}');
  const next = tony.patch(doc, { type: "Object", fields: [{ type: "String", string: "m" }], values: [{ type: "Number", int: 9223372036854775807n }] });
  assert.equal(tony.encode(next), "m: 9223372036854775807\nn: 9007199254740993\n");
});

test("a refusal is a TonyError carrying go-tony's message, and the module goes on", () => {
  assert.throws(() => tony.parse("[1,,2]"), (e) => e instanceof TonyError && /','/.test(e.message));
  assert.throws(() => tony.patch("a: 1", "a: !replace {from: 2, to: 3}"), TonyError);
  assert.throws(() => tony.encode({ type: "Object", fields: [{ type: "String", string: "a" }] }), /1 fields and 0 values/);
  assert.equal(tony.encode(tony.parse("a: 1")), "a: 1\n");
});

test("what each operation answers", () => {
  assert.equal(tony.patch("a: 1", "!delete null"), null);
  assert.equal(tony.diff("a: 1", "a: 1"), null);
  assert.equal(tony.match("a: 1", "a: 1"), true);
  assert.deepEqual(tony.match("a: 1", "a: 2", { explain: true }), {
    matched: false,
    failures: 1,
    explanation: "a: value: expected 2, found 1",
  });
  assert.equal(tony.encode(tony.reverse(tony.diff("a: 1", "a: 2"))), "a: !replace\n  from: 2\n  to: 1\n");
  assert.equal(tony.encode(tony.parse("a: 1 # why\n", { comments: true }), { comments: true }), "a: 1 # why\n");
  assert.throws(() => tony.patch(null, "a: 1"), TypeError);
});
