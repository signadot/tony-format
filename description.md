# wasm: go-tony would ship to JavaScript as a WASM build with a typed npm wrapper, after its patch path stops linking an HTTP client

## Today

go-tony has no JavaScript build. A sketch exporting only patch and diff (GOOS=js GOARCH=wasm, -ldflags='-s -w') is 18.7 MB raw, 4.3 MB gzip -9, 3.1 MB brotli. Most of it is not patch or diff: mergeop imports eval, which imports net/http and github.com/expr-lang/expr, and mergeop itself imports os/exec, so linking Patch links an HTTP client and an expression language.

## Proposed

- mergeop's patch path would stop importing eval, net/http and os/exec, without changing go-tony's public API or behaviour; size measured before and after.
- A js/wasm main would export parse, encode, patch, match, trim and diff, with the comment options, over Tony text and IR JSON (docs/ir.md).
- An npm package in wasm/ would load it and type it (.d.ts), and a Node runner would hold it to the whole of conformance/.

Part of kwzt2s8hh12kssj41dng. Independent of the native TypeScript port: neither changes conformance/.