# patch: an object patch with no merge key drops the document's merge keys, so '{}' removes every <<

## Today

A patch with no merge key drops every merge key of the object it patches. objPatch (go-tony/patch.go) collects the document's `<<` fields into docMerges, but only the branch for a patch that has merge keys of its own writes them back; `if len(merges) == 0` builds the result from the named fields alone.

```
$ cat d.tony
a: 1
<<: x
z: 2
$ o patch '{}' d.tony
a: 1
z: 2
$ o patch '{z: 3}' d.tony
a: 1
z: 3
```

`o view d.tony` keeps `<<: x`. Precondition: an object holding a merge key, patched by an object patch with none. Found by the native TypeScript port (71d79ckqh12krhva1dng), which keeps the merge key and so fails conformance/patch-comments.txtar 005: that case's want.tony was recorded from go-tony and drops `<<: {m: 1}`. The case also writes a mapping as the merge value, which docs/tony.md (String merge keys) says Tony does not take.

## Proposed

The branch for a patch without merge keys would place the document's merge keys as the other branch does. patch-comments 005 would be re-recorded with a string merge value and the merge key kept.