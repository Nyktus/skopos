// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// The shapes the components show. They are made for display: captured values
// stay bytes until ByteText shows them, and nothing here is markup.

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
export type MarkKind = 'differs' | 'conflict' | 'duplicate' | 'invisible' | 'untrusted' | 'cut';

export interface MarginNote {
  kind: MarkKind;
  title: string;
  text: string;
  // Offsets [start, end) in the raw bytes of what the note is about, when it
  // is a part of the line; the galley marks exactly that part.
  range?: [number, number];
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
  marks: MarkKind[];
}

export interface RequestDetail {
  id: string;
  received: string;
  peer: string;
  group: string;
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
  // The body as the body view shows it: as received, or decoded from its
  // chunked framing; at most the preview.
  body: Uint8Array;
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
  bodyView: {
    // The body view shows the decoded data of a chunked body.
    decoded: boolean;
    // The body is chunked, so a decoded view exists.
    chunked: boolean;
    // The size of the body in the view, as stored or decoded.
    total: number;
    // Where the full body is downloaded; null for the pattern page.
    download: string | null;
  };
}

export interface CaptureStatus {
  stored: number;
  // null when the server cannot tell, which differs from nothing pending.
  pending: number | null;
  limit: number;
}
