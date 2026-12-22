-- SPDX-FileCopyrightText: The Skopos Authors
-- SPDX-License-Identifier: Apache-2.0

-- Conventions:
-- * Everything that comes from a captured request is a BLOB, stored as
--   received. TEXT holds only values that Skopos created or checked.
-- * Times are microseconds since the Unix epoch, UTC.
-- * Structure derived from the raw bytes (header list, query, cookies) is not
--   stored; it is computed from requests.head when it is read.

-- A group runs while it has an open capture window; there is no separate
-- state column that could disagree with the windows.
CREATE TABLE groups (
    id               INTEGER PRIMARY KEY,
    position         INTEGER NOT NULL UNIQUE CHECK (position >= 0),
    path_prefix      TEXT    NOT NULL CHECK (length(path_prefix) BETWEEN 1 AND 1024),
    host             TEXT    NOT NULL DEFAULT '' CHECK (length(host) <= 260),
    capture_limit    INTEGER NOT NULL CHECK (capture_limit BETWEEN 1 AND 10000),
    -- The kinds of responders are checked in Go: SQLite changes a CHECK
    -- only by building the table anew, and more kinds will follow.
    responder        TEXT    NOT NULL DEFAULT 'static' CHECK (length(responder) BETWEEN 1 AND 32 AND responder NOT GLOB '*[^a-z0-9_]*'),
    response_status  INTEGER NOT NULL DEFAULT 200 CHECK (response_status BETWEEN 200 AND 599),
    -- JSON array of [name, value] pairs: keeps order and duplicates.
    response_headers TEXT    NOT NULL DEFAULT '[]',
    response_body    BLOB    NOT NULL DEFAULT x'' CHECK (length(response_body) <= 65536),
    created_at       INTEGER NOT NULL,
    -- A second group with the same host and prefix could never match.
    UNIQUE (host, path_prefix)
) STRICT;

CREATE TABLE capture_windows (
    id            INTEGER PRIMARY KEY,
    group_id      INTEGER NOT NULL REFERENCES groups (id) ON DELETE CASCADE,
    started_at    INTEGER NOT NULL,
    stopped_at    INTEGER,
    -- The reasons are checked in Go, so that a new one needs no new table.
    stop_reason   TEXT CHECK (length(stop_reason) BETWEEN 1 AND 32 AND stop_reason NOT GLOB '*[^a-z0-9_]*'),
    -- The limit of the group when the window started.
    capture_limit INTEGER NOT NULL CHECK (capture_limit BETWEEN 1 AND 10000),
    captured      INTEGER NOT NULL DEFAULT 0 CHECK (captured BETWEEN 0 AND capture_limit),
    CHECK ((stopped_at IS NULL) = (stop_reason IS NULL)),
    UNIQUE (id, group_id)
) STRICT;

-- At most one open window per group.
CREATE UNIQUE INDEX capture_windows_open ON capture_windows (group_id) WHERE stopped_at IS NULL;
CREATE INDEX capture_windows_group ON capture_windows (group_id);

-- AUTOINCREMENT: the ID of a deleted request is never given to another one,
-- so that a link or an export never points to a different request.
CREATE TABLE requests (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    group_id        INTEGER NOT NULL,
    window_id       INTEGER NOT NULL,
    received_at     INTEGER NOT NULL,
    peer_addr       TEXT    NOT NULL,
    -- The IP address of the client as Skopos believed it: what a trusted
    -- proxy reported, otherwise the peer. NULL when a trusted proxy
    -- reported none, or the peer had no IP address.
    client_addr     TEXT    CHECK (length(client_addr) BETWEEN 2 AND 39 AND client_addr NOT GLOB '*[^0-9a-f.:]*'),
    -- What a trusted proxy reported, all NULL when the peer was not one:
    -- the field that was believed, why it gave no client, and the scheme
    -- and host it named. Each is written by Skopos; the host is checked to
    -- be a host name or address with a port. The problems are checked in
    -- Go, so that a new one needs no new table.
    proxy_header    TEXT    CHECK (length(proxy_header) BETWEEN 1 AND 64 AND proxy_header NOT GLOB '*[^a-z0-9!#$%&''*+.^_`|~-]*'),
    proxy_problem   TEXT    CHECK (length(proxy_problem) BETWEEN 1 AND 32 AND proxy_problem NOT GLOB '*[^a-z0-9_]*'),
    proxy_proto     TEXT    CHECK (proxy_proto IN ('http', 'https')),
    proxy_host      TEXT    CHECK (length(proxy_host) BETWEEN 1 AND 259 AND proxy_host NOT GLOB '*[^]0-9A-Za-z._:[-]*'),
    -- NULL: Skopos could not read the value; an empty BLOB is an empty value.
    proto           BLOB,
    method          BLOB,
    target          BLOB,
    -- The path the request was matched by: decoded from target, not cleaned.
    path            BLOB,
    host            BLOB,
    head            BLOB    NOT NULL,
    head_size       INTEGER NOT NULL CHECK (head_size >= length(head)),
    body_size       INTEGER NOT NULL CHECK (body_size >= 0),
    body_size_exact INTEGER NOT NULL CHECK (body_size_exact IN (0, 1)),
    body_stored     INTEGER NOT NULL CHECK (body_stored BETWEEN 0 AND body_size),
    -- Bytes after the end of the request; the first of them are kept in
    -- request_bodies.trailing.
    trailing_size   INTEGER NOT NULL DEFAULT 0 CHECK (trailing_size >= 0),
    parse_error     TEXT    CHECK (length(parse_error) BETWEEN 1 AND 64),
    response_status INTEGER CHECK (response_status BETWEEN 100 AND 599),
    -- The TLS connection, NULL without TLS: the code points of the version
    -- and cipher suite crypto/tls negotiated, the server name (SNI) as
    -- received, NULL without one, and the application protocols the client
    -- offered (ALPN), each with the byte of its length as in the
    -- ClientHello, NULL without the extension.
    tls_version     INTEGER CHECK (tls_version BETWEEN 0 AND 65535),
    tls_cipher      INTEGER CHECK (tls_cipher BETWEEN 0 AND 65535),
    tls_server_name BLOB    CHECK (length(tls_server_name) >= 1),
    tls_alpn        BLOB    CHECK (length(tls_alpn) >= 2),
    -- The JA4 fingerprint of the ClientHello and the lists it is computed
    -- from: cipher suites, extensions and signature algorithms, each value
    -- as two bytes in network order, in the order the client sent them,
    -- GREASE values included. All NULL when the fingerprint was not
    -- computed; a list can be empty.
    tls_ja4               TEXT CHECK (length(tls_ja4) = 36 AND tls_ja4 NOT GLOB '*[^0-9A-Za-z_]*'),
    tls_cipher_suites     BLOB CHECK (length(tls_cipher_suites) % 2 = 0),
    tls_extensions        BLOB CHECK (length(tls_extensions) % 2 = 0),
    tls_signature_schemes BLOB CHECK (length(tls_signature_schemes) % 2 = 0),
    CHECK (proxy_header IS NOT NULL OR (proxy_problem IS NULL AND proxy_proto IS NULL AND proxy_host IS NULL)),
    CHECK (proxy_header IS NULL OR (proxy_problem IS NULL) = (client_addr IS NOT NULL)),
    CHECK ((tls_version IS NULL) = (tls_cipher IS NULL)),
    CHECK (tls_version IS NOT NULL OR (tls_server_name IS NULL AND tls_alpn IS NULL AND tls_ja4 IS NULL)),
    CHECK ((tls_ja4 IS NULL) = (tls_cipher_suites IS NULL) AND (tls_ja4 IS NULL) = (tls_extensions IS NULL)
           AND (tls_ja4 IS NULL) = (tls_signature_schemes IS NULL)),
    CHECK (coalesce(length(tls_server_name), 0) + coalesce(length(tls_alpn), 0) + coalesce(length(tls_ja4), 0)
           + coalesce(length(tls_cipher_suites), 0) + coalesce(length(tls_extensions), 0)
           + coalesce(length(tls_signature_schemes), 0) <= 65536),
    -- The window must belong to the group.
    FOREIGN KEY (window_id, group_id) REFERENCES capture_windows (id, group_id) ON DELETE CASCADE
) STRICT;

CREATE INDEX requests_group ON requests (group_id, id);
CREATE INDEX requests_window ON requests (window_id);
CREATE INDEX requests_ja4 ON requests (tls_ja4, id) WHERE tls_ja4 IS NOT NULL;
CREATE INDEX requests_client ON requests (client_addr, id) WHERE client_addr IS NOT NULL;

-- Bodies and trailing bytes live apart, so that lists of requests never read
-- them. A row exists when either is not empty.
CREATE TABLE request_bodies (
    request_id INTEGER PRIMARY KEY REFERENCES requests (id) ON DELETE CASCADE,
    body       BLOB NOT NULL,
    trailing   BLOB NOT NULL DEFAULT x'' CHECK (length(trailing) <= 4096)
) STRICT;

-- The analysis runs after writing, apart from the writer: version says which
-- analysis the codes and the search text of a request come from, so that a
-- newer one replaces them.
CREATE TABLE request_index (
    request_id INTEGER PRIMARY KEY REFERENCES requests (id) ON DELETE CASCADE,
    version    INTEGER NOT NULL CHECK (version > 0)
) STRICT;

-- The codes of findings and anomalies of each request, for the filters of the
-- list. Codes come from Skopos, never from a request.
CREATE TABLE request_codes (
    request_id INTEGER NOT NULL REFERENCES request_index (request_id) ON DELETE CASCADE,
    kind       TEXT    NOT NULL CHECK (kind IN ('finding', 'anomaly')),
    code       TEXT    NOT NULL CHECK (length(code) BETWEEN 1 AND 64 AND code NOT GLOB '*[^a-z0-9_]*'),
    PRIMARY KEY (request_id, kind, code)
) STRICT, WITHOUT ROWID;

CREATE INDEX request_codes_code ON request_codes (kind, code, request_id);

-- The search: text of the head, of the body, of the decoded data of a chunked
-- body and of the body without its content codings, as package search derives
-- it, indexed by sequences of three characters. The text itself is not kept
-- (content=''); the trigger removes the entry with its request, also when a
-- group takes its requests along.
CREATE VIRTUAL TABLE request_text USING fts5 (
    head, body, body_decoded, body_decompressed,
    tokenize = 'trigram case_sensitive 1',
    content = '',
    contentless_delete = 1
);

CREATE TRIGGER request_text_delete AFTER DELETE ON requests BEGIN
    DELETE FROM request_text WHERE rowid = old.id;
END;

-- Requests that were not recorded, by reason and group. The reasons are
-- checked in Go, so that a new one needs no new table; the rules about the
-- group hold for the reasons they name.
CREATE TABLE drop_counters (
    reason   TEXT    NOT NULL CHECK (length(reason) BETWEEN 1 AND 64 AND reason NOT GLOB '*[^a-z0-9_]*'),
    group_id INTEGER REFERENCES groups (id) ON DELETE CASCADE,
    count    INTEGER NOT NULL CHECK (count > 0),
    last_at  INTEGER NOT NULL,
    CHECK (reason NOT IN ('group_stopped', 'limit_reached', 'store_error') OR group_id IS NOT NULL),
    -- These arise before a request is matched to a group, or for none.
    CHECK (reason NOT IN ('no_group', 'connection_limit', 'malformed', 'incomplete', 'tls_handshake') OR group_id IS NULL)
) STRICT;

CREATE UNIQUE INDEX drop_counters_key ON drop_counters (reason, coalesce(group_id, 0));
CREATE INDEX drop_counters_group ON drop_counters (group_id);

-- The settings of the instance: one row, one typed column per setting.
CREATE TABLE settings (
    id  INTEGER PRIMARY KEY CHECK (id = 1),
    ja4 INTEGER NOT NULL DEFAULT 1 CHECK (ja4 IN (0, 1))
) STRICT;

INSERT INTO settings (id) VALUES (1);
