# docs: logd articles — kinded paths decompose and recompose a document; raft's timing assumption; the fold's cost is memory

Review edits to docs/articles/logd-document-store.md and docs/articles/logd-streaming-apply.md:

- the store article says kinded paths decompose a document into paths with leaf values, and re-create it, unambiguously;
- etcd is correct under partition provided leader election follows raft's timing assumptions;
- raft's configuration surface is "a cause of outages", not "a common cause";
- the streaming article says the cost of decoding the whole tree is a memory cost.