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
  // Captured in the capture window; null while the group is stopped, when
  // there is no window to count.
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
  window: { captured: number; limit: number } | null;
  method: Uint8Array | null;
  target: Uint8Array | null;
  version: Uint8Array | null;
  raw: Uint8Array;
  headEnd: number;
  lines: GalleyLine[];
  body: Uint8Array;
  malformed: boolean;
}

export interface CaptureStatus {
  stored: number;
  // null when the server cannot tell, which differs from nothing pending.
  pending: number | null;
  limit: number;
}
