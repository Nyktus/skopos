// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// The shapes the components show. They are made for display: captured values
// stay bytes until ByteText shows them, and nothing here is markup.

import type { BodyMode, ClientHello } from './api/client';

export type GroupState = 'running' | 'stopped' | 'limit';

export interface GroupView {
  id: number;
  pathPrefix: string;
  // Empty means every host.
  host: string;
  state: GroupState;
  // Captured in the open capture window, or in the last one while the group
  // is stopped; null for a group that never ran.
  captured: number | null;
  limit: number;
  // When the open capture window started, RFC 3339; null while stopped.
  windowStarted: string | null;
  stored: number;
  notRecorded: { reason: string; count: number }[];
}

// Kinds of notes in the margin of the galley. Each has a mark of its own
// shape, so that it reads without colour.
// 'recognized' is a pattern the analysis knows, such as an encoding or a
// hash; 'attack' is the marker of a known attack or a scanner.
export type MarkKind = 'differs' | 'conflict' | 'duplicate' | 'invisible' | 'untrusted' | 'cut' | 'recognized' | 'attack';

// The kinds that mean something differs or is hostile: proof red.
export const alarmKinds: readonly MarkKind[] = ['differs', 'conflict', 'duplicate', 'attack'];

export interface MarginNote {
  kind: MarkKind;
  title: string;
  text: string;
  // Offsets [start, end) in the raw bytes of what the note is about, when it
  // is a part of the line; the galley marks exactly that part.
  range?: [number, number];
  // More parts of the same line that the note is about, marked without a
  // leader of their own.
  more?: [number, number][];
  // Bytes that Skopos decoded, shown as captured bytes under the note.
  decoded?: Uint8Array;
  // The note is about the decoded bytes of the note before it.
  inner?: boolean;
}

// A part of the bytes of a view that a note is about.
export interface ByteMark {
  range: [number, number];
  alarm: boolean;
}

export interface GalleyLine {
  // Offsets [start, end) of the line, without its terminator, in the raw bytes.
  start: number;
  end: number;
  terminator: 'crlf' | 'lf' | 'none';
  notes: MarginNote[];
}

export interface RequestSlip {
  id: string;
  received: string;
  group: string;
  // null when the request did not parse far enough to have one.
  method: Uint8Array | null;
  target: Uint8Array | null;
  size: number;
  // The IDs of the tags of the request, in the order of the server.
  tags: string[];
}

export interface RequestDetail {
  id: string;
  received: string;
  peer: string;
  // The client as Skopos believed it: what a trusted proxy reported,
  // otherwise the peer's address; null when a trusted proxy reported none.
  client: string | null;
  // What a trusted proxy reported, written by the server; null when the
  // peer was not one.
  proxy: {
    header: string;
    problem: string | null;
    proto: string | null;
    host: string | null;
  } | null;
  // The TLS connection: version and cipher suite as the server names them,
  // the server name and the offered protocols as the client sent them, and
  // the JA4 fingerprint with what the ClientHello offered, which the server
  // computed; both null when the setting was off. null for plain HTTP.
  tls: {
    version: string;
    cipher: string;
    serverName: Uint8Array | null;
    alpn: Uint8Array[] | null;
    ja4: string | null;
    clientHello: ClientHello | null;
  } | null;
  group: string;
  // The IDs of the tags of the request, in the order of the server.
  tags: string[];
  method: Uint8Array | null;
  target: Uint8Array | null;
  version: Uint8Array | null;
  // The percent-decoded path the request was matched by, when it differs
  // from the path in the target; derived, not as received.
  decodedPath: Uint8Array | null;
  // The head and as much of the body as is shown, as received.
  raw: Uint8Array;
  headEnd: number;
  lines: GalleyLine[];
  // The body as the body view shows it: as received, decoded from its
  // chunked framing, or decompressed; at most the preview.
  body: Uint8Array;
  // What the findings mark in the body as the body view shows it, and in
  // the raw bytes for the hex view.
  bodyMarks: ByteMark[];
  rawMarks: ByteMark[];
  // The search term of the list and where the server found it: how many
  // places, how many it listed, and those in the raw bytes and in the body as
  // the body view shows it. null without a search.
  search: { term: string; count: number; listed: number } | null;
  rawMatches: [number, number][];
  bodyMatches: [number, number][];
  malformed: boolean;
  // Notes about the request as a whole, its body, or what was cut, which
  // belong to no line of the head.
  notes: MarginNote[];
  // Bytes that arrived after the request.
  trailing: Uint8Array;
  sizes: {
    head: number;
    // The body on the connection; a lower bound when bodyExact is false.
    body: number;
    bodyExact: boolean;
    bodyStored: number;
    trailing: number;
  };
  // What the content codings of the body are and how far they were undone,
  // in words of the UI; null without any.
  compression: { facts: string; reason: string } | null;
  bodyView: {
    // The form the body view shows, and the forms there are.
    mode: BodyMode;
    modes: BodyMode[];
    // The size of the body in that form.
    total: number;
    // Where the full body is downloaded; null for the pattern page.
    download: string | null;
  };
  // The exports of the request, in words. Paths are null on the pattern
  // page.
  exports: {
    // The curl command; null when there is none, and curlRefused says why.
    curl: Uint8Array | null;
    curlRefused: string | null;
    curlNotes: string[];
    // The body download the command reads its body from.
    curlBodyFile: string | null;
    // Where the HAR file is downloaded; null when there is none.
    har: string | null;
    harRefused: string | null;
    harNotes: string[];
    // Where every byte of the request is downloaded as it arrived.
    raw: string | null;
  };
}

export interface CaptureStatus {
  stored: number;
  // null when the server cannot tell, which differs from nothing pending.
  pending: number | null;
  limit: number;
}
