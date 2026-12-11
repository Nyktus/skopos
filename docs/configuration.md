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
| `SKOPOS_SHUTDOWN_TIMEOUT` | `10s` | How long running requests may take to finish after `SIGTERM` or `SIGINT`. |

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

| Variable | Default | Range | Meaning |
|---|---|---|---|
| `SKOPOS_CAPTURE_MAX_HEADER_BYTES` | `65536` | 1024 to 1048576 | Size of the request line and headers. Larger requests get `431`. |
| `SKOPOS_CAPTURE_MAX_BODY_BYTES` | `1048576` | 0 to 67108864 | Bytes of a body that are stored. |
| `SKOPOS_CAPTURE_READ_HEADER_TIMEOUT` | `10s` | | Time to read the request line and headers. Not longer than the read timeout. |
| `SKOPOS_CAPTURE_READ_TIMEOUT` | `30s` | | Time to read the whole request. |
| `SKOPOS_CAPTURE_WRITE_TIMEOUT` | `30s` | | Time to write the response. |
| `SKOPOS_CAPTURE_IDLE_TIMEOUT` | `60s` | | Time a kept-alive connection may wait for the next request. |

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
