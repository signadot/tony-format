# ts: !json-patch, as go-tony applies it

## Today

The TypeScript port (71d79ckqh12krhva1dng) throws 'not implemented' for !json-patch, and the corpus has no case for it.

## Change

- ts implements !json-patch the way go-tony applies it: the node and operand are written as JSON (expand.ToAny, encoding/json), the operations are applied following evanphx/json-patch v0.5.2, and the answer is read back as Tony. Where the library departs from RFC 6902, ts follows the library: a replace of a missing object key adds it, negative indices work in add and remove, test compares scalars by their JSON text.
- Corpus: patch 058-092. 090 and 091 are the shapes that panicked in go-tony (hzh22az6h12krctw1nng); 092 records that a .[...] reference with an expression in a !let is refused (go-tony and ts both refuse it).
- docs/typescript.md: what is missing is now only $[...] in a !let body, pending tva5kg92h12kr8av1nng.