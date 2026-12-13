// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import type { CapturedRequest, RequestSummary } from '../api/client';
import { utf8 } from './bytes';
import { detailOf, galleyLines, slipOf } from './requests';

const markup = '<img src=x onerror=alert(1)>';

function summary(over: Partial<RequestSummary> = {}): RequestSummary {
  return {
    id: 5,
    groupId: 1,
    windowId: 1,
    receivedAt: '2026-12-12T14:06:58.208311Z',
    peerAddr: '192.0.2.1:1',
    method: utf8('GET'),
    target: utf8('/'),
    proto: utf8('HTTP/1.1'),
    path: utf8('/'),
    host: null,
    shortened: false,
    headSize: 10,
    bodySize: 0,
    bodySizeExact: true,
    bodyStored: 0,
    trailingSize: 0,
    parseError: '',
    responseStatus: 200,
    ...over,
  };
}

function captured(head: Uint8Array, over: Partial<CapturedRequest> = {}, sum: Partial<RequestSummary> = {}): CapturedRequest {
  return {
    request: summary({ headSize: head.length, ...sum }),
    head,
    trailing: new Uint8Array(),
    parsed: {
      complete: true,
      end: head.length,
      leadingEmptyLines: 0,
      bareLF: false,
      fieldsDropped: 0,
      method: [0, 3],
      target: [4, 5],
      proto: [6, 14],
      fields: [],
      query: [],
      queryDropped: 0,
      cookies: [],
      cookiesDropped: 0,
    },
    body: { framing: 'none', chunks: null, chunksDropped: 0, decodedSize: null, decode: null, errorAt: null, trailerFields: null, trailersDropped: 0 },
    anomalies: [],
    ...over,
  };
}

const empty = { bytes: new Uint8Array(), total: 0 };

describe('galleyLines', () => {
  it('breaks the head at line feeds and names each ending', () => {
    const head = utf8('GET / HTTP/1.1\r\nA: 1\nB: 2\r\n\r\n');
    const { lines } = galleyLines(head, head.length, []);
    expect(lines.map((l) => [l.start, l.end, l.terminator])).toEqual([
      [0, 14, 'crlf'],
      [16, 20, 'lf'],
      [21, 25, 'crlf'],
      [27, 27, 'crlf'],
    ]);
  });

  it('keeps an incomplete last line without an ending', () => {
    const head = utf8('GET / HTTP/1.1\r\nHost: a');
    const { lines } = galleyLines(head, 0, []);
    expect(lines.at(-1)).toMatchObject({ start: 16, end: 23, terminator: 'none' });
  });

  it('puts notes beside the lines their ranges start in, and marks only a part of a line', () => {
    const head = utf8('GET / HTTP/1.1\r\nA: 1\nContent-Length: 1\r\nContent-Length: 2\r\n\r\n');
    const { lines, rest } = galleyLines(head, head.length, [
      { code: 'bare_lf', in: 'head', ranges: [[20, 21]], count: 1 },
      {
        code: 'duplicate_content_length',
        in: 'head',
        ranges: [
          [21, 40],
          [40, 59],
        ],
        count: 2,
      },
      { code: 'space_before_colon', in: 'head', ranges: [[21, 35]], count: 1 },
    ]);
    expect(lines[1]?.notes.map((n) => n.title)).toEqual(['Bare line feed.']);
    expect(lines[1]?.notes[0]?.range).toBeUndefined();
    expect(lines[2]?.notes.map((n) => n.kind)).toEqual(['duplicate', 'differs']);
    // The whole line is no range; the part is.
    expect(lines[2]?.notes[0]?.range).toBeUndefined();
    expect(lines[2]?.notes[1]?.range).toEqual([21, 35]);
    expect(lines[3]?.notes.map((n) => n.kind)).toEqual(['duplicate']);
    expect(rest).toEqual([]);
  });

  it('says how many were not marked when the server sent fewer ranges than it counted', () => {
    const head = utf8('GET / HTTP/1.1\nA: 1\r\n\r\n');
    const { rest } = galleyLines(head, head.length, [{ code: 'bare_lf', in: 'head', ranges: [[14, 15]], count: 150 }]);
    expect(rest[0]?.text).toContain('149 more not marked.');
  });

  it('names an unknown code without taking it for text of a request', () => {
    const head = utf8('GET / HTTP/1.1\r\n\r\n');
    const { lines } = galleyLines(head, head.length, [{ code: 'new_code', in: 'head', ranges: [[0, 3]], count: 1 }]);
    expect(lines[0]?.notes[0]).toMatchObject({ title: 'Structural oddity.', text: 'Reported as new_code.' });
  });
});

describe('detailOf', () => {
  it('takes method, target and protocol from the head by their offsets', () => {
    const head = utf8(`GET /${markup} HTTP/1.1\r\n\r\n`);
    const c = captured(head);
    c.parsed.target = [4, 5 + markup.length];
    c.parsed.proto = [6 + markup.length, 14 + markup.length];
    const d = detailOf(c, '/ (catch-all)', empty, { part: empty, decoded: false });
    expect(new TextDecoder().decode(d.target ?? new Uint8Array())).toBe(`/${markup}`);
    expect(d.malformed).toBe(false);
    expect(d.group).toBe('/ (catch-all)');
  });

  it('calls a request without a method malformed', () => {
    const head = new Uint8Array([0x00, 0xff, 0x0a]);
    const c = captured(head, {}, {});
    c.parsed.method = null;
    c.parsed.target = null;
    c.parsed.proto = null;
    c.parsed.complete = false;
    c.parsed.end = 0;
    const d = detailOf(c, 'g', empty, { part: empty, decoded: false });
    expect(d.malformed).toBe(true);
    expect(d.method).toBeNull();
  });

  it('writes notes about the body, what was cut and what followed, with sizes', () => {
    const head = utf8('POST / HTTP/1.1\r\n\r\n');
    const c = captured(
      head,
      {
        anomalies: [
          { code: 'chunked_malformed', in: 'body', ranges: [[7, 8]], count: 1 },
          { code: 'body_truncated', in: '', ranges: [], count: 1 },
          { code: 'trailing_bytes', in: '', ranges: [], count: 1 },
        ],
        trailing: utf8('GET /'),
      },
      { bodySize: 70000, bodySizeExact: false, bodyStored: 65536, trailingSize: 9000, parseError: 'body_incomplete' },
    );
    const body = { bytes: new Uint8Array(100), total: 65536 };
    const d = detailOf(c, 'g', body, { part: body, decoded: false });
    expect(d.notes.map((n) => n.title)).toEqual(['Not read whole.', 'Chunked framing broken.', 'Body cut.', 'Bytes after the request.']);
    expect(d.notes[0]?.text).toContain('timed out before the body was complete');
    expect(d.notes[1]?.text).toContain('At byte 7 of the body.');
    expect(d.notes[2]?.text).toBe('64.0 KiB of at least 68.4 KiB stored; the rest is not kept.');
    expect(d.notes[3]?.text).toContain('the first 5 B are kept');
    expect(d.raw.length).toBe(head.length + 100);
    expect(d.bodyView.download).toBe('/api/requests/5/body');
  });

  it('points the download at the decoded body when the view shows it', () => {
    const head = utf8('POST / HTTP/1.1\r\n\r\n');
    const c = captured(head, { body: { framing: 'chunked', chunks: [], chunksDropped: 0, decodedSize: 3, decode: 'complete', errorAt: null, trailerFields: [], trailersDropped: 0 } }, { bodyStored: 10, bodySize: 10 });
    const d = detailOf(c, 'g', { bytes: utf8('3\r\nabc\r\n0\r\n'), total: 10 }, { part: { bytes: utf8('abc'), total: 3 }, decoded: true });
    expect(d.bodyView).toEqual({ decoded: true, chunked: true, total: 3, download: '/api/requests/5/body/decoded' });
    expect(new TextDecoder().decode(d.body)).toBe('abc');
  });
});

describe('slipOf', () => {
  it('marks invisible characters, what was cut and what could not be read', () => {
    expect(slipOf(summary(), 'g').marks).toEqual([]);
    expect(slipOf(summary({ target: utf8('/a‮b') }), 'g').marks).toEqual(['invisible']);
    expect(slipOf(summary({ target: new Uint8Array([0x2f, 0xff]) }), 'g').marks).toEqual(['invisible']);
    expect(slipOf(summary({ bodySize: 10, bodyStored: 5 }), 'g').marks).toEqual(['cut']);
    expect(slipOf(summary({ shortened: true }), 'g').marks).toEqual(['cut']);
    expect(slipOf(summary({ parseError: 'head_unparsed' }), 'g').marks).toEqual(['conflict']);
    expect(slipOf(summary({ headSize: 10, bodySize: 20, trailingSize: 3 }), 'g').size).toBe(33);
  });
});
