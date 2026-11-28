# proposal: TypeScript would be Tony's second implementation, after a language-neutral conformance corpus

## Today

Go is the only implementation of Tony (go-tony). The other languages in the tree are tooling around it: `grammar/` is a Node/TextMate grammar package, `docs/sketchy/editors/tree-sitter-tony` is a tree-sitter grammar, and `site/sketchy/tony-highlight.py` is a Pygments highlighter. None of them parse to a document, patch, match or diff.

The tests that pin the format's behaviour are Go-only. go-tony has 538 `_test.go` files, and most cases are tables inside them. `go-tony/testdata` holds 146 files (92 yaml, 34 tony, 16 txtar), mostly inputs rather than input/expected pairs. Another implementation has nothing language-neutral to check itself against.

## Proposed

The second language would be **TypeScript**, preceded by a conformance corpus that any implementation can run.

### Why TypeScript over Python

- **docd's watch has a browser-shaped client.** A watch delivers diffs that the client applies with the same fold. The most natural such client is a web UI, which needs parse and patch-apply in JS. No Python consumer has a comparable need.
- **The editor tooling is already Node.** A VS Code extension that formats, validates or previews without shelling out to `o` would want a JS implementation. The LSP (`o system lsp`) would stay in Go.
- **Users are k8s and Signadot people.** That world is Go first, then TS for dashboards and UIs. Python there is mostly scripts, which can shell out to `o` or read JSON.

Python would win under a different adoption goal: Tony as the config format of Python tools (ML configs, CI tooling). That is not the goal docs/index.md sets out.

### 1. Conformance corpus first

Pull language-neutral vectors out of the Go tests into files that any implementation can run:

- parse: input `.tony`, expected IR (or JSON where it suffices), and the expected normalized encoding
- patch: `(doc, patch, result)` triples
- diff: `(a, b)` pairs, checked by `Patch(a, Diff(a, b)) == b`, not by comparing diff text, since Diff is order-blind and may reshape
- match: `(doc, match, matches?)`
- refusals: inputs that must be rejected (a bare `!t` document, `{a: 1,,b: 2}` and `[1,,2]`, block-literal indent errors)

go-tony would run the corpus in its own tests, so it stays true of the Go implementation instead of becoming a second spec that drifts. txtar already appears in testdata and would suit multi-part vectors.

### 2. TypeScript port, in order

1. parse and encode, including tags and comments
2. patch-apply: the fold a watch client runs
3. match
4. diff, last: it is the largest piece and the one most prone to drift between implementations, and clients mostly consume diffs rather than produce them

A port of parse alone would add little, since a JS YAML library already reads most Tony. The operations are where Tony differs from YAML.

### Alternative: go-tony compiled to WASM

go-tony built for `GOOS=js GOARCH=wasm` and wrapped as an npm package would give the full surface with one implementation, so the two could not disagree. The cost is bundle size: standard Go WASM output runs to several MB, heavy for a browser. TinyGo is smaller but limits reflection, which gomap uses. A split is possible: native TS for parse and patch-apply in browsers, WASM for the rest.

## Open

- The WASM size is not measured: a `GOOS=js` build of a package that exports parse/patch/diff would say, with and without TinyGo.
- Whether the corpus records expected results as IR, JSON or Tony text. JSON loses tags and comments; Tony text needs a parser to compare, which is what is under test.
- Where the TS package would live: in this repo (beside `grammar/`) or its own.
- Whether docd's wire (HTTP plus the watch stream) is specified well enough for a non-Go client, or needs a spec page first.