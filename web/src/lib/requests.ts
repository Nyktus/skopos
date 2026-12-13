// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import type { Anomaly, BodyPart, CapturedRequest, RequestSummary, Span } from '../api/client';
import { bodyPath } from '../api/client';
import type { GalleyLine, MarginNote, MarkKind, RequestDetail, RequestSlip } from '../model';
import { segments, size } from './bytes';

// Turning answers of the API into what the request views show. Captured
// values stay bytes; the notes are Skopos's own words and never contain
// captured data.

// The length of a page of the list of requests.
export const pageSize = 100;

// The most requests one list request asks for, the limit of the API; a
// check of the requests the list holds covers at most this many.
export const maxHeldCheck = 1000;

// The preview of a body: no more is loaded for the detail of a request.
export const previewBytes = 64 * 1024;

// The words for each anomaly the API reports. title is short; text explains.
const anomalyWords: Record<string, { kind: MarkKind; title: string; text: (a: Anomaly) => string }> = {
  head_incomplete: { kind: 'cut', title: 'Head incomplete.', text: () => 'The head ended before its empty line; everything that was read is shown.' },
  leading_empty_lines: {
    kind: 'differs',
    title: 'Empty lines first.',
    text: (a) => `${a.count} empty ${a.count === 1 ? 'line' : 'lines'} before the request line; servers differ in whether they skip them.`,
  },
  bare_lf: { kind: 'conflict', title: 'Bare line feed.', text: () => 'The line ends with LF alone, not CR LF.' },
  obs_fold: { kind: 'differs', title: 'Folded field.', text: () => 'The value goes on in an indented line (obsolete line folding); servers join or refuse it.' },
  field_without_colon: { kind: 'differs', title: 'No colon.', text: () => 'The line has no colon, so it is not a valid field.' },
  space_before_colon: { kind: 'differs', title: 'White space before the colon.', text: () => 'Servers disagree whether it belongs to the name; many refuse the request.' },
  fields_dropped: { kind: 'cut', title: 'Fields not read.', text: (a) => `${a.count} ${a.count === 1 ? 'field' : 'fields'} beyond the limit of the parser; Raw shows every byte.` },
  duplicate_host: { kind: 'duplicate', title: 'Host sent twice.', text: () => 'Servers and proxies may each take a different one.' },
  duplicate_content_length: { kind: 'duplicate', title: 'Content-Length sent twice.', text: () => 'Servers and proxies may each take a different one.' },
  duplicate_transfer_encoding: { kind: 'duplicate', title: 'Transfer-Encoding sent twice.', text: () => 'Servers and proxies may combine or pick them differently.' },
  content_length_with_transfer_encoding: {
    kind: 'conflict',
    title: 'Both framings sent.',
    text: () => 'Content-Length together with Transfer-Encoding; the chunked framing wins.',
  },
  transfer_encoding_ignored: { kind: 'differs', title: 'Transfer-Encoding ignored.', text: () => 'Before HTTP/1.1, the body is framed by Content-Length.' },
  chunk_extension: { kind: 'differs', title: 'Chunk extensions.', text: (a) => `${a.count} chunk size ${a.count === 1 ? 'line carries' : 'lines carry'} an extension.` },
  chunked_trailer_fields: { kind: 'differs', title: 'Trailer fields.', text: (a) => `${a.count} ${a.count === 1 ? 'field' : 'fields'} after the last chunk.` },
  chunked_malformed: { kind: 'conflict', title: 'Chunked framing broken.', text: () => 'The decoded view ends where the framing broke.' },
  body_truncated: { kind: 'cut', title: 'Body cut.', text: () => 'Only part of the body was stored.' },
  trailing_bytes: { kind: 'differs', title: 'Bytes after the request.', text: () => 'More bytes arrived after the request; Raw shows them.' },
};

// What the codes of a recorded request mean that Skopos could not read whole.
const parseErrorWords: Record<string, string> = {
  head_unparsed: 'The HTTP server accepted a head whose end the parser of Skopos did not find.',
  parser_panic: 'The parser of Skopos failed on this request; it was assigned to a group by what the HTTP server read.',
  chunked_malformed: 'The body broke the chunked framing; every byte after the head counts as body.',
  body_rejected: 'The HTTP server refused the framing of the body, which Skopos accepted.',
  body_incomplete: 'The connection ended or timed out before the body was complete.',
  framing_mismatch: 'The HTTP server and Skopos disagree about where the body ends.',
};

function wordsOf(code: string) {
  return anomalyWords[code] ?? { kind: 'differs' as MarkKind, title: 'Structural oddity.', text: () => `Reported as ${code}.` };
}

// at writes where ranges in the body are, for notes without a line.
function at(ranges: Span[], count: number): string {
  if (ranges.length === 0) return '';
  const shown = ranges.slice(0, 5).map((r) => r[0]);
  const more = count > shown.length ? `, and ${count - shown.length} more` : '';
  return ` At byte ${shown.join(', ')} of the body${more}.`;
}

// galleyLines breaks the head into its lines where line feeds are, and
// puts every note about a part of the head beside the line it starts in.
export function galleyLines(head: Uint8Array, end: number, anomalies: Anomaly[]): { lines: GalleyLine[]; rest: MarginNote[] } {
  const stop = end > 0 ? Math.min(end, head.length) : head.length;
  const lines: GalleyLine[] = [];
  let start = 0;
  for (let i = 0; i < stop; i++) {
    if (head[i] === 0x0a) {
      const cr = i > start && head[i - 1] === 0x0d;
      lines.push({ start, end: cr ? i - 1 : i, terminator: cr ? 'crlf' : 'lf', notes: [] });
      start = i + 1;
    }
  }
  if (start < stop) lines.push({ start, end: stop, terminator: 'none', notes: [] });

  const rest: MarginNote[] = [];
  const lineOf = (offset: number) => lines.findIndex((l) => offset >= l.start && offset <= l.end + (l.terminator === 'crlf' ? 1 : 0));
  for (const a of anomalies) {
    if (a.in !== 'head') continue;
    const w = wordsOf(a.code);
    const placed = new Set<number>();
    for (const r of a.ranges) {
      const i = lineOf(r[0]);
      const line = lines[i];
      if (!line || placed.has(i)) continue;
      placed.add(i);
      const from = Math.max(r[0], line.start);
      const to = Math.min(r[1], line.end);
      // A note about a part of a line marks that part; one about the whole
      // line, or its ending, marks the line.
      const part = from < to && (from > line.start || to < line.end);
      line.notes.push({ kind: w.kind, title: w.title, text: w.text(a), ...(part ? { range: [from, to] as [number, number] } : {}) });
    }
    if (placed.size === 0 || a.count > a.ranges.length) {
      const more = placed.size === 0 ? '' : ` ${a.count - a.ranges.length} more not marked.`;
      rest.push({ kind: w.kind, title: w.title, text: `${w.text(a)}${more}` });
    }
  }
  return { lines, rest };
}

// detailOf builds the detail of a captured request. body is the preview as
// received; shown is the part the body view shows, decoded or as received.
export function detailOf(c: CapturedRequest, group: string, body: BodyPart, shown: { part: BodyPart; decoded: boolean }): RequestDetail {
  const r = c.request;
  const headEnd = c.head.length;
  const { lines, rest } = galleyLines(c.head, c.parsed.end, c.anomalies);
  const notes: MarginNote[] = [];
  if (r.parseError) {
    notes.push({ kind: 'conflict', title: 'Not read whole.', text: parseErrorWords[r.parseError] ?? `Reported as ${r.parseError}.` });
  }
  notes.push(...rest);
  for (const a of c.anomalies) {
    if (a.in === 'head') continue;
    const w = wordsOf(a.code);
    let text = w.text(a);
    if (a.code === 'body_truncated') {
      text = `${size(r.bodyStored)} of ${r.bodySizeExact ? '' : 'at least '}${size(r.bodySize)} stored; the rest is not kept.`;
    } else if (a.code === 'trailing_bytes') {
      text = `${size(r.trailingSize)} arrived after the request${c.trailing.length < r.trailingSize ? `; the first ${size(c.trailing.length)} are kept` : ''}. Raw shows them.`;
    }
    notes.push({ kind: w.kind, title: w.title, text: text + (a.in === 'body' ? at(a.ranges, a.count) : '') });
  }
  // The path as the request was matched: percent escapes decoded. It can
  // hide what the escapes spell, such as a right-to-left override, so it is
  // shown when it differs from the target and noted when it holds anything
  // a reader cannot see.
  const target = c.parsed.target ? c.head.subarray(c.parsed.target[0], c.parsed.target[1]) : null;
  const q = target ? target.indexOf(0x3f) : -1;
  const targetPath = target && q >= 0 ? target.subarray(0, q) : target;
  const decodedPath = r.path && targetPath && !sameBytes(r.path, targetPath) ? r.path : null;
  if (decodedPath && hidden(decodedPath) && c.parsed.target) {
    const t = c.parsed.target;
    const line = lines.find((l) => t[0] >= l.start && t[0] <= l.end);
    line?.notes.push({
      kind: 'invisible',
      title: 'Hidden in the escapes.',
      text: 'Percent-decoded, the path holds characters a reader cannot see; the facts above show it decoded.',
      range: [t[0], Math.min(t[1], line.end)],
    });
  }
  const raw = new Uint8Array(headEnd + body.bytes.length);
  raw.set(c.head);
  raw.set(body.bytes, headEnd);
  const span = (s: Span | null) => (s ? c.head.slice(s[0], s[1]) : null);
  return {
    id: String(r.id),
    received: r.receivedAt,
    peer: r.peerAddr,
    group,
    method: span(c.parsed.method),
    target: span(c.parsed.target),
    version: span(c.parsed.proto),
    decodedPath,
    raw,
    headEnd,
    lines,
    body: shown.part.bytes,
    malformed: c.parsed.method === null,
    notes,
    trailing: c.trailing,
    sizes: { head: r.headSize, body: r.bodySize, bodyExact: r.bodySizeExact, bodyStored: r.bodyStored, trailing: r.trailingSize },
    bodyView: {
      decoded: shown.decoded,
      chunked: c.body.framing === 'chunked',
      total: shown.part.total,
      download: r.bodyStored > 0 ? bodyPath(r.id, shown.decoded) : null,
    },
  };
}

function sameBytes(a: Uint8Array, b: Uint8Array): boolean {
  return a.length === b.length && a.every((x, i) => x === b[i]);
}

// hidden tells whether bytes hold anything a reader could not see, which
// the slip marks.
function hidden(b: Uint8Array | null): boolean {
  return b !== null && segments(b).some((s) => s.kind === 'mark');
}

export function slipOf(r: RequestSummary, group: string): RequestSlip {
  const marks: MarkKind[] = [];
  if (r.parseError) marks.push('conflict');
  if (hidden(r.method) || hidden(r.target) || hidden(r.path)) marks.push('invisible');
  if (r.shortened || r.bodyStored < r.bodySize || !r.bodySizeExact) marks.push('cut');
  return {
    id: String(r.id),
    received: r.receivedAt,
    group,
    method: r.method,
    target: r.target,
    size: r.headSize + r.bodySize + r.trailingSize,
    marks,
  };
}
