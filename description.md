# ts: !ir in a match and !nullify in a patch

## Today

The TypeScript port (71d79ckqh12krhva1dng) throws 'not implemented' for !ir in a match and !nullify in a patch, and the corpus has no case for either.

## Change

- ts implements both as go-tony/mergeop does. !ir matches against a node's own IR fields; a field holding its zero value is absent, and a container has fields and values even when they are empty. !nullify writes a null with the document's tag and line comment.
- ts match keeps a Comment holding no value (a line comment, which !ir's comment field hands over) as itself, as go-tony does, rather than reading it as null.
- Corpus: match 112-130, match-comments 011, patch 054-057, patch-comments 028.