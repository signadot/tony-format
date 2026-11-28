# encode: a head comment on an object's first value is written above the key, where it reads back as the object's, so o diff -c | o patch -c moves comments

## Today

The encoder writes a head comment on a field's value above the field's key. For any field but the first that reads back as written. For the first it does not: by the association rule, a comment above an object's first key is the object's (as above an array's first '- ' is the array's, haw04psch12ksnn2j1n0).

Minimal: the IR `{a: <# c> 1, b: 2}` encodes as

```tony
# c
a: 1
b: 2
```

which reads back as `<# c>{a: 1, b: 2}`. The spelling `a:\n  # c\n  1` reads back as the original, so a form exists; inside brackets the encoder already uses it (conformance/comments.txtar 027 writes `spec: {\n  a:\n    # inside\n    1\n}`).

Parsing never produces this shape from block text, so parse/encode round trips do not show it. Diff does: a comment-keeping diff of an array in which a commented element is inserted, deleted or replaced puts the element's comment on the first value of the `!arraydiff` object. Applied in memory the diff is right; written and read back it is not:

```
$ cat a.tony
items:
- a
- b
$ cat b.tony
items:
- a
- # c
  c
- b
$ o diff -c a.tony b.tony > d.tony; cat d.tony
items: !arraydiff
  # c
  1: !insert c
$ o patch -c -f d.tony a.tony
items:
# c
- a
- c
- b
```

The comment moved from the inserted element to the array. Found while recording conformance/diff-comments.txtar: cases 015-017 and 019-021 (from TestDiffCommentsArrayElementInsertedOrDeleted) show it; 018, a commented object inserted, diffs to another shape and reads back correctly. For a deletion the stray comment appears on the array where b has none; for a replace, both old and new comments end up on the element.

## Proposed

The encoder would write a head comment on a block object's first value below the key, as `k:\n  # c\n  v`, the form that reads back as written. The conformance corpus would then record diff.tony for those six, and a check that a written diff read back applies.
