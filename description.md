# ts: a native TypeScript implementation of Tony, built against the conformance corpus stage by stage

## Today

Tony has one implementation, go-tony. conformance/ states what a reader accepts and refuses, where comments go, and what patch, match, trim and diff do, in files any implementation can run.

## Proposed

A TypeScript package in ts/, with no go-tony code in it, would be built in stages, each held to the corpus files it covers:

1. a txtar reader and a corpus runner, and the IR as TypeScript types (int as bigint)
2. a parser to IR: parse.txtar, refuse.txtar
3. an encoder whose output reads back as the same value (normalized form optional)
4. patch: patch.txtar
5. match and trim: match.txtar, trim.txtar
6. diff: diff.txtar
7. comments: comments.txtar and the comment-op files

Part of kwzt2s8hh12kssj41dng. Independent of the WASM build: neither changes conformance/.