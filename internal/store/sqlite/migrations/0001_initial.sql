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
    responder        TEXT    NOT NULL DEFAULT 'static' CHECK (responder IN ('static')),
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
    stop_reason   TEXT CHECK (stop_reason IN ('manual', 'limit')),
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
    -- The window must belong to the group.
    FOREIGN KEY (window_id, group_id) REFERENCES capture_windows (id, group_id) ON DELETE CASCADE
) STRICT;

CREATE INDEX requests_group ON requests (group_id, id);
CREATE INDEX requests_window ON requests (window_id);

-- Bodies and trailing bytes live apart, so that lists of requests never read
-- them. A row exists when either is not empty.
CREATE TABLE request_bodies (
    request_id INTEGER PRIMARY KEY REFERENCES requests (id) ON DELETE CASCADE,
    body       BLOB NOT NULL,
    trailing   BLOB NOT NULL DEFAULT x'' CHECK (length(trailing) <= 4096)
) STRICT;

-- Requests that were not recorded, by reason and group.
CREATE TABLE drop_counters (
    reason   TEXT    NOT NULL CHECK (reason IN ('queue_full', 'storage_full', 'group_stopped', 'limit_reached', 'no_group',
                                                'connection_limit', 'malformed', 'incomplete', 'store_error')),
    group_id INTEGER REFERENCES groups (id) ON DELETE CASCADE,
    count    INTEGER NOT NULL CHECK (count > 0),
    last_at  INTEGER NOT NULL,
    CHECK (reason NOT IN ('group_stopped', 'limit_reached', 'store_error') OR group_id IS NOT NULL),
    -- These arise before a request is matched to a group, or for none.
    CHECK (reason NOT IN ('no_group', 'connection_limit', 'malformed', 'incomplete') OR group_id IS NULL)
) STRICT;

CREATE UNIQUE INDEX drop_counters_key ON drop_counters (reason, coalesce(group_id, 0));
CREATE INDEX drop_counters_group ON drop_counters (group_id);
