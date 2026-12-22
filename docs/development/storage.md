# Storage

Skopos keeps its state behind the interface in `internal/store`. The SQLite implementation lives in `internal/store/sqlite`; a PostgreSQL implementation will follow. Both must pass the conformance tests in `internal/store/storetest`. A behavior that is not covered there is not guaranteed.

## The interface

- Methods follow the use cases of the capture and UI roles: create, reorder, start and stop groups; write a batch; read and list requests. There is no generic access to tables.
- `WriteBatch` is the only way captured requests reach the store. It counts each request in its window and stops a window that reaches its limit, in the same transaction. A request beyond the limit is counted as dropped, never stored. Requests and counts of a group that was deleted in the meantime are discarded.
- Requests are deleted by ID (`DeleteRequests`, at most `store.MaxListRequests`), by group (`EmptyGroup`) or with their group (`DeleteGroup`, which also takes its windows and counts). Each returns how many requests it deleted. Emptying a group takes the requests it holds when the call begins and leaves the group, its windows and its counts. A window keeps what it counted: deleting makes no room in it. `GroupRequestCounts` gives the number of stored requests of every group, which the UI shows before an analyst deletes one.
- A deletion may work in several transactions, so that `WriteBatch` never waits for a large one. When it fails on the way, it returns how many requests are gone, and the caller treats those as deleted; calling it again removes the rest.
- `Purge` removes what deleted requests left behind in the files as far as the store can, one short step per call, until it reports `PurgeDone`. The analysis after writing calls it at the start and after every deletion, in turns with its own batches, and tries again after a failure, with a growing pause. It keeps no state, so a purge that a restart interrupted goes on.
- There are at most `store.MaxGroups` groups, because the capture role checks every request against all of them. The rules of paths, hosts and responses live in `internal/group` (see [groups.md](groups.md)); the store only refuses what it cannot keep faithfully.
- The analysis after writing reads its backlog with `IndexBacklog` and stores codes and the text of the search with `WriteIndex`, versioned, apart from `WriteBatch` (see [analysis.md](analysis.md) and [search.md](search.md)). `Requests` filters by them; a request without an entry is never found by them.
- Errors that callers act on are `store.ErrNotFound`, `store.ErrConflict` and `store.ErrInvalid`, tested with `errors.Is`.

## Schema

- Everything that comes from a captured request is stored as bytes (`BLOB`, later `bytea`), exactly as received. `NULL` means that Skopos could not read a value, which differs from an empty value. Text columns hold only values that Skopos created or checked.
- Text values are valid UTF-8 without NUL (`store.ValidText`). PostgreSQL rejects anything else in `text`, and JSON would replace invalid UTF-8 silently, so the store refuses such values instead of changing them. Host names are stored in lower case, so that one host cannot get two groups for the same prefix.
- Lists of requests carry at most `store.MaxListValueBytes` of the protocol, method, target, matched path and host each and say when they cut a value; the full request has them whole. A list of hostile requests with huge heads therefore stays small.
- Structure derived from the raw bytes, such as the header list, query parameters and cookies, is not stored. It is computed from the stored head when a request is read, so that it never disagrees with the raw bytes and improvements of the parser apply to requests captured earlier.
- Bodies live in their own table, so that lists of requests never read them. The body is stored as it arrived on the connection, with the framing of a chunked transfer coding; the decoded body is derived when it is read. Bytes that followed the request (`trailing`, at most 4 KiB) live in the same table; `requests.trailing_size` counts all of them.
- `StoredBytes` sums heads, bodies, trailing bytes and what a request keeps of its ClientHello: the server name, the offered application protocols, the JA4 fingerprint and the lists it was computed from. The capture role bounds this sum; it is not the size of the database file.
- The JA4 fingerprint is a text column with a partial index for the filter. The cipher suites, extensions and signature algorithms it was computed from are stored as they came, two bytes a value in network order, GREASE values included; a list the ClientHello did not have is an empty value. All four are `NULL` together when the fingerprint was not computed.
- The settings of the instance are one row of `settings`, with a typed and checked column per setting. A new setting is a new column with its default.
- Counts of requests that were not recorded carry a group when the reason has one: `group_stopped`, `limit_reached` and `store_error` always, `queue_full` and `storage_full` when the request had matched a group. `no_group`, `connection_limit`, `malformed`, `incomplete` and `tls_handshake` arise before or without a match and never carry a group.
- `request_index` holds the version of the analysis of each request, `request_codes` its codes for the filters, and the virtual table `request_text` the text of the search. They hang on the request and go with it; the text table keeps no content, so a trigger removes its entry.
- Times are microseconds since the Unix epoch, UTC, which is the precision of PostgreSQL.
- A group runs while it has an open capture window. There is no state column; a unique partial index allows at most one open window per group.
- Request IDs are never reused, so that a link or an export never points to a different request.
- The schema checks ranges and relations itself (`CHECK`, foreign keys, `STRICT` tables), in addition to the checks in Go. Each layer has its own tests.

## Migrations

- Migrations are SQL files in `internal/store/<implementation>/migrations`, named `0001_name.sql`, embedded into the binary and applied at start in one transaction. They only go forward.
- Every applied migration is recorded with the SHA-256 of its text. Skopos refuses a database whose recorded checksum differs from the migration in the build, or whose version is newer than the build knows.
- **A released migration never changes.** Every change of the schema is a new file with the next number, also a small one such as a comment. A changed migration would make every instance that applied it refuse to start. `TestReleasedMigrationsNeverChange` holds the SHA-256 of every released migration and fails in the pull request that changes one; add a new migration to its list when the release that contains it is tagged.
- A new migration keeps the data of every earlier release: it adds, copies or converts, and it never requires deleting the database.
- Release 0.1.0 contains `0001_initial.sql`. Databases of development builds before it are refused and have to be deleted.
- SQLite changes a `CHECK` constraint only by building the table anew. Constraints that list the values of a set that will grow, such as the kinds of responders, the reasons of `drop_counters`, the stop reasons of capture windows and the problems that a proxy reported, therefore check only the form of a value in the schema; the set itself is checked in Go.

## SQLite

- One connection writes and takes the write lock when a transaction begins (`BEGIN IMMEDIATE`). A small pool of connections reads with `query_only`.
- Every connection runs with the write-ahead log, `foreign_keys`, `synchronous=NORMAL`, `temp_store=MEMORY` (the root file system of the container is read-only), `trusted_schema=0`, defensive mode and without double-quoted string literals.
- Deleting runs in transactions of at most 500 requests or about 8 MiB, whichever comes first, oldest first. Emptying a group of 100,000 requests of 1 KiB took 1.6 s, and a batch of the capture role waited at most 10 ms meanwhile.
- The database path goes into a `file:` URI with escaping, so that characters in the data directory cannot add parameters.

### What a deletion leaves behind

Three things keep deleted bytes in the files, and each has its own remedy:

- **Rows:** the writer runs with `secure_delete`, which overwrites what is deleted with zeros. It had no measurable effect on the rate of storing requests and cost the index about 7 %.
- **The index of the search:** FTS5 only marks the entries of a deleted row (a tombstone), and because the index holds the position of every sequence of three characters, the text can be put together again from it. The entries go when their segments are merged. `Purge` merges all segments in steps of 64 pages. One deleted request is enough to rewrite the whole index: about 4 s for 100,000 requests of 1 KiB, and up to 9 s when half of them are deleted. A batch of the capture role waited at most 40 ms meanwhile. Whether any entry of a deleted row is left is read from the tombstone pages in `request_text_data`, never concluded from a merge that had nothing to do, because new segments can hold up a merge. The FTS5 option `secure-delete` does not apply to tables with `contentless_delete`.
- **The write-ahead log:** it holds the request as it was written, and until it is copied back, the database holds the pages from before the deletion. When the index is clean, `Purge` copies the log back and truncates it. It does not wait for readers, because the writer would wait with it, and tries again after a second.

FTS5 would merge on its own once a tenth of a segment is deleted (`deletemerge`), inside the transaction that deletes; that held the write lock for up to 1.8 s, so the option is off. A step of `Purge` is bounded by the pages it writes, not by the entries it skips: with almost everything deleted, one step can still take about 2 s per 100,000 deleted requests. An index without any request left is dropped instead, in one step of 0.8 s. Meanwhile, requests wait in the queue of the capture role, and are dropped and counted once it is full.

The tests look for the deleted bytes in the files themselves, after random sequences of writing, deleting, purging and restarts. They also notice if a new version of SQLite stored its tombstones elsewhere.

One kind of remains is left. When SQLite distributes the rows of neighbouring pages anew, it does not clear the space a moved row leaves in its old page, not even with `secure_delete`. If that row is deleted later, the copy in the unused part of the old page stays until SQLite writes there. It holds at most the part of a row that lies in the page itself, under 4 KiB; the rest of a large body lies in pages of its own, which are cleared. In a test made to provoke it, with rows of mixed sizes and a third of them deleted again and again, about one database in five held such a copy. Only `VACUUM` removes it for certain. Rewriting the pages through `sqlite_dbpage` would, too, but needs a connection without defensive mode that writes raw pages, where a mistake destroys the database.

The database file does not shrink. SQLite uses the free pages again; `VACUUM` would lock the database and need room for a second copy.

## Dependencies

The driver is `modernc.org/sqlite`, a translation of SQLite to Go without cgo. It requires the exact version of `modernc.org/libc` that its own `go.mod` names. Update both together, never `modernc.org/libc` alone.
