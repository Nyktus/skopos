# Configuration

Skopos reads its configuration from environment variables only. It checks all of them at start and refuses to start if any is invalid, listing every problem at once.

- A variable that starts with `SKOPOS_` but is not listed here is an error, so that a typo cannot silently switch off a limit.
- A variable that is set but empty is an error. Unset it to use the default.
- Durations use Go syntax (`10s`, `2m`), must be greater than zero and at most one hour.
- Sizes are plain numbers of bytes.

## Roles and listeners

| Variable | Default | Meaning |
|---|---|---|
| `SKOPOS_ROLES` | `capture,ui` | Roles this process runs: `capture`, `ui` or both, separated by a comma. |
| `SKOPOS_CAPTURE_ADDR` | `:8080` | Listen address of the capture listener. |
| `SKOPOS_UI_ADDR` | `127.0.0.1:9090` | Listen address of the web UI. Must differ from the capture address. The container image sets `:9090`. |
| `SKOPOS_UI_HOSTS` | `localhost,127.0.0.1,::1` | Host names the web UI answers to, without a port, separated by a comma. Requests with any other `Host` header get `403`, which protects a UI on loopback against DNS rebinding. Add the name under which analysts reach the UI. |
| `SKOPOS_SHUTDOWN_TIMEOUT` | `10s` | How long running requests may take to finish after `SIGTERM` or `SIGINT`, together with writing the captured requests that still wait for the store. |

## Sign-in

| Variable | Default | Meaning |
|---|---|---|
| `SKOPOS_ADMIN_USER` | `admin` | User name. At most 64 bytes, no colon, no control characters. |
| `SKOPOS_ADMIN_PASSWORD` | unset | Password. Setting it enables HTTP Basic authentication for the web UI. At least 15 characters, at most 256 bytes, no control characters. |
| `SKOPOS_ADMIN_PASSWORD_FILE` | unset | Path of a file that holds the password, for Docker or Kubernetes secrets. One trailing line break is removed. Set either this or `SKOPOS_ADMIN_PASSWORD`, not both. |

**Start rule:** if the web UI listens on anything but loopback (`127.0.0.0/8`, `::1` or `localhost`) and no password is set, Skopos does not start. An address without a host, such as `:9090`, listens on every interface and is not loopback.

Failed sign-in attempts are throttled per client address (per `/64` network for IPv6): ten attempts at once, then one every 30 seconds. While a client is throttled, it gets `429` with `Retry-After`, even for correct credentials. A successful sign-in lifts the throttle. The client address is the address of the direct peer; behind a reverse proxy, all clients share the proxy's address.

Basic authentication sends the credentials with every request. Outside loopback, serve the UI over TLS, for example through a TLS-terminating reverse proxy. Signing out works only by closing the browser.

## Limits of the capture listener

The capture listener answers one request per connection and closes it (`Connection: close`). Bytes that arrive after the request and before the answer, such as a pipelined or smuggled second request, are stored with it as trailing bytes (at most 4 KiB).

| Variable | Default | Range | Meaning |
|---|---|---|---|
| `SKOPOS_CAPTURE_MAX_HEADER_BYTES` | `65536` | 1024 to 1048576 | Size of the request line and headers. Larger requests get `431`. |
| `SKOPOS_CAPTURE_MAX_BODY_BYTES` | `1048576` | 0 to 67108864 | Bytes of a body that are stored. |
| `SKOPOS_CAPTURE_MAX_READ_BYTES` | `16777216` | 0 to 1073741824 | Bytes of a body that are read to learn its size; beyond the stored part they are discarded. A larger body is stored with its size as a lower bound, and the connection is closed after the answer. Not smaller than `SKOPOS_CAPTURE_MAX_BODY_BYTES`. |
| `SKOPOS_CAPTURE_MAX_CONNECTIONS` | `256` | 1 to 65535 | Connections served at a time. A connection beyond that is closed at once and counted. |
| `SKOPOS_CAPTURE_READ_HEADER_TIMEOUT` | `10s` | | Time to read the request line and headers. Not longer than the read timeout. |
| `SKOPOS_CAPTURE_READ_TIMEOUT` | `30s` | | Time to read the whole request. |
| `SKOPOS_CAPTURE_WRITE_TIMEOUT` | `30s` | | Time to write the response. |

## Queue and stored bytes

Captured requests go to the store through a queue, so that an answer never waits for the database. A request that does not fit into the queue or the store is not recorded: it gets the same `404` as a request that matches no group, and it is counted. A request that the HTTP server rejects as malformed gets its `400` (or `417`, `431`, `501`, `505`) instead, whether it is recorded or not.

| Variable | Default | Range | Meaning |
|---|---|---|---|
| `SKOPOS_QUEUE_SIZE` | `1000` | 1 to 1000000 | Requests that wait for the store. |
| `SKOPOS_QUEUE_MAX_BYTES` | `67108864` | 1048576 to 4294967296 | Bytes of requests that wait for the store. Must hold at least one request of the largest size: header limit plus 4 KiB, body limit and 4 KiB of trailing bytes. |
| `SKOPOS_MAX_STORAGE_BYTES` | `1073741824` | 1048576 to 1099511627776 | Captured bytes the store keeps: heads, stored bodies and trailing bytes. The database file is larger, by its own structure, its write-ahead log and the index of the search, which can reach several times the text it indexes (see below). When the limit is reached, new requests are counted as `storage_full`; groups keep running, and nothing is deleted on its own. Delete groups to make room. |

A request is admitted when its largest possible size fits: its head, its body up to the stored limit (or its `Content-Length`, if smaller) and 4 KiB of trailing bytes. Once admitted, it counts with its real size.

The search indexes the text of every head and of the first 64 KiB of every body (and of its decoded chunks). Its index does not count towards `SKOPOS_MAX_STORAGE_BYTES`. Text in requests makes an index of about one to two times its size; random printable characters, the worst case a sender can choose, make about seven times. Plan the disk of the data directory for up to eight times `SKOPOS_MAX_STORAGE_BYTES` when hostile senders can fill the store.

## Storage and logging

| Variable | Default | Meaning |
|---|---|---|
| `SKOPOS_DATA_DIR` | `/data` | Absolute path of the data directory. Created with mode `0700` if it does not exist. |
| `SKOPOS_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. |
| `SKOPOS_LOG_FORMAT` | `json` | `json` or `text`. Logs go to standard error. |

### Data directory

Skopos keeps its database in `skopos.db` in the data directory, next to the files `skopos.db-wal` and `skopos.db-shm` of SQLite's write-ahead log. All three are created with mode `0600`. An existing directory or database file that other users can access, including a write-ahead log left from a copy, is left as it is and reported with a warning at start, because the directory may be a mount point that Skopos does not own.

At start, Skopos brings the schema of the database up to date in one transaction. It refuses to start if the database was created by a build with a different schema, or by a newer build.

The data directory must be on a local file system. SQLite's write-ahead log needs memory shared between processes, which many network file systems do not provide reliably; Skopos refuses to start if SQLite cannot use the write-ahead log. To back up the database, stop Skopos and copy all three files.
