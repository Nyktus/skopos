# Groups

Package `internal/group` decides which group takes a request, whether the group records it and what it answers. The store keeps the groups; this package checks their settings and works with them.

## Matching

- The groups are checked in their order. The first group that matches takes the request, whether it runs or not: a stopped group, or one whose capture window is full, does not pass the request on. Such a request gets the identical `404` (a request that `net/http` rejects gets its answer instead, whatever the group, see [capture.md](capture.md)) and is counted as `group_stopped` or `limit_reached`. A group that stopped at its limit counts `limit_reached` until it is started again, also after the store closed its window and after a restart.
- A request is matched by the path of its target up to the query, with percent escapes decoded (`%2F` becomes `/`). The path is not cleaned: `..` stays, `//` is not merged, and case matters. Proxies and web servers normalize paths because they serve resources; for an analyst, where the sender aimed matters, so `/test/../admin` belongs to the group on `/test`.
- A target with an invalid escape is matched as it arrived. A target without a path (`*`, the authority form of `CONNECT`) is taken only by a group on `/`.
- In the absolute form (`http://host/path`), the host comes from the target instead of the `Host` header, as HTTP requires of servers, and the scheme of the target decides its default port.
- A path prefix matches at segment boundaries: `/test` matches `/test`, `/test/` and `/test/a`, but not `/testx`. A group on `/` matches every request.
- The host of a request is compared in ASCII lower case without the default port of the listener it arrived on: `80` on the HTTP listener, `443` on the HTTPS listener. `example.com:443` on the HTTP listener keeps its port, because it names a port that is not the default there. Only ASCII letters are lowered: Unicode case folding would turn characters such as the Kelvin sign into ASCII letters. A trailing dot stays, so `example.com.` is not `example.com`.
- The target and the matched path are both stored.

## Settings

- A path prefix is written decoded and must start with `/`. A trailing `/` is removed. `?`, `#`, `%`, control and format characters (such as bidirectional controls and zero-width spaces), empty segments and the segments `.` and `..` are refused, because they could never match or would be ambiguous.
- A host is a name of letters, digits, `-`, `_` and `.`, an IPv4 address or an IPv6 address in brackets, with an optional port. It is stored in lower case without port 80 or 443, so that a group on `example.com` catches the host on both listeners.

## Capture windows

- The capture role keeps a snapshot of the groups in memory and a count for each open capture window. A request reserves its place in the window before it is answered, so that the answer never waits for the store. The store counts again when it writes the request and closes the window at its limit, as a last guard.
- Every change to the groups goes through `group.Service`, which reloads the snapshot afterwards, also when the caller has gone away in the meantime. The count of a window that stays open survives the reload. A request that cannot be handed to the store after all gives its place back.
- A window counts what it recorded, not what is still stored: deleting requests makes no room in it, so that a full group does not start to record again on its own. The next start opens a new window.
- A window keeps the limit the group had when it started. A changed limit applies from the next start; until then, the UI shows the limit of the open window.

## Responses

- A group answers with a fixed status (200 to 599), headers and a body of at most 64 KiB. Statuses 204, 205 and 304 have no body.
- At most 32 headers. A name is a token of at most 128 bytes; a value has at most 4 KiB, no control characters except tab and no leading or trailing white space.
- Hop-by-hop headers (`Connection`, `Keep-Alive`, `Proxy-Connection`, `TE`, `Trailer`, `Transfer-Encoding`, `Upgrade`) and `Content-Length` are refused: they belong to the connection, which `net/http` manages. `WWW-Authenticate` and `Proxy-Authenticate` are refused, because the capture listener never asks for credentials.
- The response carries exactly the configured headers plus `Content-Length`, `Date` and `Connection: close`, because the capture listener answers one request per connection. Without a configured `Content-Type`, none is sent: `net/http` does not guess one from the body.
- A responder is one kind of response. The fixed answer is the only one so far; others can be added without changing the stored groups.
