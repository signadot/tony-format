# parse: a merge key takes any value, though docs/tony.md says strings only

## Today

docs/tony.md (String merge keys) says a merge key takes only a string value. Neither reader enforces it:

- the parser takes any value after `<<:`: `{m: 1}`, `[1]`, `1`, `true` and `null` all read, in brace and block objects alike;
- IR JSON (`ir.Node.UnmarshalJSON`) takes a Null field over an Object value, and `o load` writes it back as `<<:` over a mapping.

The one place merge values are given meaning shows the harm: `o view -x` injects the value at the mapping's indentation, so `a:\n  <<: {m: 1}` is written as `a:\n  {\n    m: 1\n  }`, which reads as something else.

Relying on it today: go-tony/patch_merge_order_test.go:57-58 and all_dive_keep_tag_test.go:53 (`<<: {...}` as their merge key), mergeop/ir_match_test.go:108 (`!ir {<<: 3}` expects a match-time message), conformance/patch-comments.txtar 005, and go-tony/testdata/t12-in.yaml, which no test reads.

## Proposed

Both readers would refuse a merge key whose value is not a string, seen through a comment wrapper. Whether a tagged string (`<<: !t x`) is a string value is left as it is: it reads today. refuse.txtar would gain cases for the parser; the tests above would use string values; patch-comments 005 would be re-recorded with a string merge value, together with q7v6btbwh12kr83q1dng.