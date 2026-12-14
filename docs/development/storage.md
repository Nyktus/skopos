# Storage

Skopos keeps its state behind the interface in `internal/store`. The SQLite implementation lives in `internal/store/sqlite`; a PostgreSQL implementation will follow. Both must pass the conformance tests in `internal/store/storetest`. A behavior that is not covered there is not guaranteed.

## The interface

- Methods follow the use cases of the capture and UI roles: create, reorder, start and stop groups; write a batch; read and list requests. There is no generic access to tables.
- `WriteBatch` is the only way captured requests reach the store. It counts each request in its window and stops a window that reaches its limit, in the same transaction. A request beyond the limit is counted as dropped, never stored. Requests and counts of a group that was deleted in the meantime are discarded.
- Deleting a group deletes its windows, requests and counts, and returns how many requests it deleted, counted in the same transaction. `GroupRequestCounts` gives the number of stored requests of every group, which the UI shows before an analyst deletes one.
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
- Until the first release, the schema lives in `0001_initial.sql` and is changed in place. A database created by an earlier development build is then refused and has to be deleted. From the first release on, applied migrations never change; every change is a new file.

## SQLite

- One connection writes and takes the write lock when a transaction begins (`BEGIN IMMEDIATE`). A small pool of connections reads with `query_only`.
- Every connection runs with the write-ahead log, `foreign_keys`, `synchronous=NORMAL`, `temp_store=MEMORY` (the root file system of the container is read-only), `trusted_schema=0`, defensive mode and without double-quoted string literals.
- The database path goes into a `file:` URI with escaping, so that characters in the data directory cannot add parameters.

## Dependencies

The driver is `modernc.org/sqlite`, a translation of SQLite to Go without cgo. It requires the exact version of `modernc.org/libc` that its own `go.mod` names. Update both together, never `modernc.org/libc` alone.
