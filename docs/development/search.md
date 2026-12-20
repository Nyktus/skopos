# Search

The list of captured requests can be searched for text and filtered by group, method, time, body size, the codes of findings and anomalies and the JA4 fingerprint. Everything runs on the server: the web UI sends the term as typed and shows what the server found, and it never searches captured bytes itself (see [secure-coding.md](secure-coding.md)).

## What the search finds

- Text, as `strings(1)` finds it: runs of characters that are valid UTF-8 and not control characters. The term must be such text itself, of 3 to 256 bytes and at least three characters. A term with a control character, such as a line break, or with invalid UTF-8 is refused, because no run holds one.
- In the head, in the first 64 KiB of the body as received and, for a chunked body, in the first 64 KiB of its decoded data, because chunks can split a word. Of a body with content codings also in the decompressed text (see [analysis.md](analysis.md#decompression)): its first 64 KiB, but at most 16 times the size of the stored body. Without that bound, 30 bytes that expand to 64 KiB would fill the disk with the index while the limit of stored bytes is far away. Ordinary text compresses to a tenth or so and is searched whole. 64 KiB is what the detail of a request shows of a body, so every place the search finds can be marked there.
- The letters A to Z match in either case; every other character matches exactly. Decoded forms that the analysis finds, such as Base64 or percent escapes, are not searched; the filter by finding covers them.

Package `internal/search` holds these rules: `ParseTerm` checks a term, `Text` derives what the index holds of some bytes, and `Find` returns the places of a term. Because a term is text, every place it occurs lies within one run, so the index finds a request exactly when `Find` finds the term in it. A fuzz test holds the two together.

## The index

- The pass after writing (see [analysis.md](analysis.md)) stores the text of every request. A request is searchable once the pass reached it, usually within a second of its arrival. Until then, the search and the filters by finding or anomaly skip it; `/api/status` says how many requests wait, and the UI says so beside an active search.
- SQLite keeps the text in an FTS5 table with the trigram tokenizer, case-sensitive, without keeping the text itself (`content=''`): the index finds a term as a phrase of its trigrams, which is a substring of one column. Head, body, decoded chunks and decompressed body are a column each. The store lowers A to Z itself, so that folding is the same in every store. A trigger removes the entry with its request; its traces in the index go with the next purge (see [storage.md](storage.md#what-a-deletion-leaves-behind)).
- A term reaches FTS5 only as one string in double quotes, with every double quote doubled and bound as a parameter, so that no character of it is read as an operator of the query syntax. The conformance tests search for terms made of that syntax.
- Indexing only runs of text keeps random bytes, which make the largest index for their size, out of it. The index does not count towards the limit of stored bytes; [configuration.md](../configuration.md) says how large it can grow.
- PostgreSQL will keep the same text with `pg_trgm` and must pass the same conformance tests.

## Filters

| Parameter | Meaning |
|---|---|
| `q` | A search term, as above |
| `method` | The method, byte for byte; `post` does not match `POST` |
| `since`, `until` | Time of arrival in RFC 3339, `since` included, `until` not |
| `body_min`, `body_max` | Real size of the body in bytes, both included |
| `finding`, `anomaly` | A code the analysis stored for the request |
| `ja4` | The JA4 fingerprint of the ClientHello, exactly, such as `t13d1516h2_8daaf6152771_e5627efa2ab1`. Requests without a fingerprint never match. |
| `client` | The client address as Skopos believed it when the request arrived (`client_addr`): what a trusted proxy reported, otherwise the peer. Any spelling of an IP address finds the canonical one (`2001:DB8:0::1` finds `2001:db8::1`, `::ffff:192.0.2.1` finds `192.0.2.1`). Requests whose trusted proxy reported no client never match. |

Every condition that is set must hold. Each parameter may appear once, and an unknown parameter is refused, so that a typo never widens a list unnoticed.
