# mergeop: !json-patch panics, taking the process down, on a null document or a test with no value

## Today

!json-patch applies its operations with github.com/evanphx/json-patch v0.5.2, which panics on shapes a patch can hold. Measured on main (339d61c8) with the o-style probe:

- `x: 1` patched by `{a: !json-patch [{op: add, path: /c, value: 2}]}`: `a` is absent, so the document is null, and the add panics with "assignment to entry in nil map".
- `{a: {b: 1}}` patched by `{a: !json-patch [{op: test, path: /c}]}`: a test with no value, of a key the document lacks, panics with a nil pointer dereference.
- By reading the library: a negative index in a replace, test, move or copy reads `ary[idx]` with idx < 0, and a path walking into a member written null dereferences a nil RawMessage.

A patch is input, and nothing recovers the panic, so one bad patch takes down the process applying it.

## Change

jPatchOp.Patch recovers the library panic and answers it as an error. Behaviour where the library does not panic is unchanged. The corpus gains the first two shapes as refusals.