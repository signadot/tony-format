# mergeop: a !let body expands $[...], over bindings bound as Go *ir.Node structs

## Today

Measured on main (go-tony at 339d61c8), patching `spec: 1` with
`!let {let: [{x: 3}, {s: hi}, {o: {a: 1}}, {l: [5, 6]}], in: {r: <string>}}`:

- `.[x]` with a name is substituted, as docs/matchpatch.md says.
- `.[<anything but a name>]` is refused: `.[x + 1]`, `.[upper(s)]` and `.[o.a]` all give "let does not bind .[...]".
- `$[...]` in a string in the body IS evaluated, by expr-lang. docs/eval.md says `$[x]` is text everywhere but under `!eval`, so this is a second place.
- Its environment binds each name to the binding as written, an `*ir.Node`, rather than to a value:
  - `$[x + 1]`, `$[x > 2 ? ...]`, `$[upper(s)]`, `$[len(l)]` and `$[o.a]` are errors (`invalid operation: ir.Node + int`, `cannot fetch a from *ir.Node`);
  - `$[x.Int64]` is `3`, `$[x.String]` is empty, and `$[x.Type]` is `"Number"`: Go struct fields, through reflection;
  - `$[o]` is `{"a":1}` and `$["a" in o]` is false.
- Expressions that use no binding work (`$[1 / 2]` is 0.5, `$[fail("no")]` refuses). `$[whereami()]` answers `$.in.r`, a place in the patch, not in the document.

## Why it matters now

The TypeScript port (71d79ckqh12krhva1dng) refuses `$[...]` in a `!let` body. It cannot copy go-tony here: no JavaScript engine can expose Go struct fields. So the contract has to be settled first.

## Open

Either `$[...]` in a `!let` body is text, as docs/eval.md states, or it is expanded with each binding converted to a value (as ToAny does), so that `$[x + 1]` is 4. Which one is a design decision.