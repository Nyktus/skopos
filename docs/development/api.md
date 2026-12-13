# API of the web UI

Package `internal/api` serves the JSON API under `/api/` on the UI listener. The web UI is its only intended client, but every route works with any HTTP client. The checks of package `internal/ui` run first, in this order: security headers, the `Host` header, the cross-origin check, sign-in. `/api/health` answers without sign-in.

## Requests

- A request that changes state (`POST`, `PUT`, `DELETE`) needs `Content-Type: application/json`, also without a body, and is refused with `415` otherwise. An HTML form cannot send this type, which closes cross-site form submissions on top of the cross-origin check.
- Bodies have at most 512 KiB (`413`), enough for the largest valid group from a client that escapes every non-ASCII character. Actions such as start and stop take an empty body or `{}`.
- JSON is read with `encoding/json/v2`: unknown and duplicate member names, names in another case, invalid UTF-8 and data after the value are refused (`400`).
- IDs in paths are written in canonical decimal form from 1 to 2^53−1, the range a browser keeps exact, without percent escapes; anything else is `404`. Numbers in the query, such as `limit`, follow the same form.

## Responses

- Every answer but a downloaded body is `application/json`, errors of downloads included, with `<`, `>`, `&`, U+2028 and U+2029 escaped. Errors have the form `{"error":{"code":"…","message":"…"}}`. Messages are fixed sentences and never repeat the input, so that a client can show them as they are.
- Members are in `snake_case`. Times are RFC 3339 in UTC with microseconds, the precision of the store.
- A change to the groups that the store accepted, but the capture role in the process did not take over, is a success: the answer carries `"capture_updated": false`, and the log says why. The change stays.

## Captured bytes

- Every value that comes from a captured request is Base64 in JSON, never text, so that the UI decides how to show each byte. `null` means that Skopos could not read the value.
- Structure derived from the raw bytes (request line, header fields, query parameters, cookies, chunks) is sent as offsets `[start, end)` into the raw bytes. Only values that are not a piece of the raw bytes are sent as Base64 of their own: a folded header value joined, a percent-decoded query parameter, a cookie of a folded `Cookie` field.
- The body is not part of the detail of a request, because it can be large. `GET /api/requests/{id}/body` serves the stored bytes and `…/body/decoded` the decoded data of a chunked body, both as `application/octet-stream` with `Content-Disposition: attachment` and support for ranges.
- A body is framed as `net/http` framed it: `Transfer-Encoding` means chunked and overrides `Content-Length`, except before HTTP/1.1, where `net/http` ignores it.
- Anomalies are structural oddities that the parser and the chunk decoder see on the way, such as bare line feeds in the head or in the framing of a chunked body, folded lines, duplicate `Host` or `Content-Length` fields, `Content-Length` together with `Transfer-Encoding`, and `Transfer-Encoding` in a request before HTTP/1.1. Each has a code, the part it points into, at most 100 ranges and a count. Findings of the analysis are a separate list, described below.

## Findings

`findings` in the detail of a request lists the patterns that the analysis in `internal/analysis` recognized (see [analysis.md](analysis.md)). They are computed whenever the detail is read, like the structure, so they always fit the stored bytes.

- Each finding has a `code`, an optional `variant` from a fixed list, the part it points into (`in`: `head`, `body`, `body_decoded` for the decoded data of a chunked body, `decoded` for the decoded bytes of another finding, or none), and a `range` `[start, end)` in that part, `null` without a part.
- `parent` is the index of the finding whose decoded bytes a finding with `in: "decoded"` was found in, and `null` otherwise. Findings are ordered by part and offset, and the findings in decoded bytes follow their parent.
- `decoded` is Base64 of what the bytes decode to, at most 4 KiB per finding and 64 KiB per request; `decoded_size` is the size of everything decoded, and `truncated` says that `decoded` holds less, or nothing once the budget of the request is spent. It is `null` when nothing was decoded. A marker of an attack that only shows in the percent-decoded form of a value covers the raw value and carries that form.
- At most 200 findings are listed, markers of attacks first when there are more; `findings_dropped` counts the rest.
- A finding never carries a sentence or markup. The web UI holds the words for every code.

## Lists, search and filters

- A summary in a list carries the codes of findings and anomalies that the analysis after writing stored (`findings`, `anomalies`, each code once, sorted) and `analyzed`, which says that they come from the analysis of this build. Before the analysis reached a request, both lists are empty and `analyzed` is false.
- The filters of the list and their rules are in [search.md](search.md). Each parameter may appear once; an unknown one, a term that is not text of 3 to 256 bytes, a time that is not RFC 3339, a size that is not a canonical decimal, and a code of other characters than `a`–`z`, digits and `_` are refused with `400` and a fixed sentence that names the parameter, never its value.
- `GET /api/requests/{id}/matches?q=` returns the places of a term in the head (`in: "head"`), the first 64 KiB of the body (`body`) and of the decoded data of a chunked body (`body_decoded`): at most 200 ranges, and `count` for all of them. The places do not overlap. The UI frames them, so that it never searches captured bytes itself.

## Endpoints

| Method | Path | Purpose |
|---|---|---|
| GET | `/api/groups` | All groups in their order, with their number of stored requests, the open capture window (`window`) and, while stopped, the last one (`last_window`) |
| POST | `/api/groups` | Create a group; only `path_prefix` is required |
| GET, PUT, DELETE | `/api/groups/{id}` | Read, replace (every setting required), delete |
| PUT | `/api/groups/order` | New order, `{"ids":[…]}` naming every group once |
| POST | `/api/groups/{id}/start`, `/stop` | Start or stop one group |
| POST | `/api/groups/start-all`, `/stop-all` | Start or stop every group |
| GET | `/api/requests?group=&before=&after=&limit=` and the filters | Captured requests, newest first; `after` lists only newer ones, `next_before` continues the list. Filters: `q`, `method`, `since`, `until`, `body_min`, `body_max`, `finding`, `anomaly` (see [search.md](search.md)) |
| GET | `/api/requests/{id}` | One request: summary, head, trailing bytes, structure, anomalies, findings |
| GET | `/api/requests/{id}/body`, `/body/decoded` | The body as stored, or decoded |
| GET | `/api/requests/{id}/matches?q=` | Where a search term occurs in the parts the search covers |
| GET | `/api/status` | Stored bytes, bytes on their way to the store, the limit, the counts of requests that were not recorded, and the requests that wait for the analysis after writing (`index`, `null` without it in the process) |
| GET | `/api/events` | A stream of Server-Sent Events that says which kinds of data changed |

## Live updates

`GET /api/events` keeps the response open and sends an event named `change` whenever data changed, with the kinds as a JSON array: `requests` (new requests are stored), `groups` (a group was changed through the API, including the requests a deleted group took with it; the counts of a capture window and a stop at its limit come with `requests`, because they change with every stored request) and `status` (stored bytes or counts of requests that were not recorded). An event carries no data of its own and never a byte of a captured request: the client reads the data through the endpoints above. The stream reads nothing from the store, so it never holds a read transaction open.

- In one process, the capture role reports every batch it wrote and the group service every change. Separate processes will report through the database; the stream stays the same.
- A stream sends at most one event per second. The first change after a quiet second goes out at once; later ones are merged into the next event, so that a stream that cannot keep up costs no memory and a busy capture listener does not flood the UI with reads.
- Events have no ID, and `Last-Event-ID` is ignored. A client loads everything again whenever it connects, because it cannot know what changed in between. The stream starts with `retry: 5000` for the reconnection delay of the browser.
- A comment line every 25 seconds keeps proxies from closing a quiet stream. Every write has a deadline of 10 seconds, so a client that stops reading loses its stream. The read deadline of the server does not end a stream, because `net/http` clears it once the request is read.
- At most 32 streams are open at a time. Beyond that, the answer is `503` with `Retry-After: 60` and the error code `too_many_streams`. A browser keeps at most six connections to a host over HTTP/1.1, and every open stream takes one, so the UI holds a stream only while its tab is visible.
- When the server shuts down, it ends every stream at once, so that the shutdown does not wait for them.
- The stream answers `GET` only and changes nothing, so the cross-origin check has nothing to protect; it runs behind the same checks as every other route.
