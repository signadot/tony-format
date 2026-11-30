# ts: the ordered comparisons, !get-path and !list-path, and !quote and !unquote

## Today

The TypeScript port (71d79ckqh12krhva1dng) throws 'not implemented' for !lt, !le, !gt, !ge, !get-path and !list-path in a match, and for !get-path, !list-path, !quote and !unquote in a patch. The corpus has no case for any of them, so nothing holds an implementation to go-tony's answers.

## Change

- ts implements them as go-tony/mergeop does: numbers compare exactly, as rationals; times compare as RFC 3339 instants; !get-path(root) reads the document as given, before the patch, as go-tony does.
- The corpus gains the cases: match 068-111 and patch 029-053. A match case may now expect a refusal (an error part); the go-tony, TS and WASM runners all read it.
- docs/typescript.md lists what is still missing: !ir in a match, !nullify and !json-patch in a patch, and the !let expression forms. A comparison scale is read as decimal text or a/b; the base-prefixed forms go-tony also reads are refused.