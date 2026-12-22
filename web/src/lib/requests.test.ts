// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import type { CapturedRequest, Field, Finding, ProxyReport, RequestSummary } from '../api/client';
import { utf8 } from './bytes';
import { anomalyChoices, anomalyTitle, compressionOf, detailOf, findingChoices, findingMarks, findingTitle, findingWords, forwardingFields, galleyLines, placeFindings, slipOf, tagClass, tagInfo, tagList } from './requests';
import forwarding from './testdata/forwarding-fields.json';
import sharedTags from './testdata/tags.json';

const markup = '<img src=x onerror=alert(1)>';

function summary(over: Partial<RequestSummary> = {}): RequestSummary {
  return {
    id: 5,
    groupId: 1,
    windowId: 1,
    receivedAt: '2026-12-12T14:06:58.208311Z',
    peerAddr: '192.0.2.1:1',
    clientAddr: '192.0.2.1',
    proxy: null,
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
    tls: null,
    analyzed: true,
    findings: [],
    anomalies: [],
    tags: [],
    ...over,
  };
}

function captured(head: Uint8Array, over: Partial<CapturedRequest> = {}, sum: Partial<RequestSummary> = {}): CapturedRequest {
  return {
    request: summary({ headSize: head.length, ...sum }),
    head,
    trailing: new Uint8Array(),
    alpn: null,
    clientHello: null,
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
    body: { framing: 'none', chunks: null, chunksDropped: 0, decodedSize: null, decode: null, errorAt: null, trailerFields: null, trailersDropped: 0, decompressed: null },
    anomalies: [],
    findings: [],
    findingsDropped: 0,
    export: { curl: { command: null, refused: { code: 'unreadable', in: 'head', field: null }, notes: [], bodyFile: null }, har: { refused: null, notes: [] } },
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
  it('words the exports and links their downloads by the ID alone', () => {
    const head = utf8('GET / HTTP/1.1\r\n\r\n');
    const c = captured(head, {
      export: {
        curl: { command: utf8("curl --url 'http://a/'"), refused: null, notes: ['body_file'], bodyFile: 'body_decoded' },
        har: { refused: { code: 'not_utf8', in: 'target', field: null }, notes: [] },
      },
    }, { id: 9 });
    const x = detailOf(c, '/', empty, { part: empty, mode: 'received' }).exports;
    expect(x.curl).toEqual(utf8("curl --url 'http://a/'"));
    expect(x.curlNotes).toHaveLength(1);
    expect(x.curlBodyFile).toBe('/api/requests/9/body/decoded');
    expect(x.har).toBeNull();
    expect(x.harRefused).toBe('No HAR file: the target is not UTF-8, which HAR cannot carry as text. Download it raw.');
    expect(x.raw).toBe('/api/requests/9/raw');
    const ok = detailOf(captured(head, {}, { id: 9 }), '/', empty, { part: empty, mode: 'received' }).exports;
    expect(ok.har).toBe('/api/requests/9/har');
    expect(ok.curl).toBeNull();
    expect(ok.curlRefused).toBe('No curl command: the head is incomplete or has no request line.');
  });

  it('takes method, target and protocol from the head by their offsets', () => {
    const head = utf8(`GET /${markup} HTTP/1.1\r\n\r\n`);
    const c = captured(head);
    c.parsed.target = [4, 5 + markup.length];
    c.parsed.proto = [6 + markup.length, 14 + markup.length];
    const d = detailOf(c, '/ (catch-all)', empty, { part: empty, mode: 'received' });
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
    const d = detailOf(c, 'g', empty, { part: empty, mode: 'received' });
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
    const d = detailOf(c, 'g', body, { part: body, mode: 'received' });
    expect(d.notes.map((n) => n.title)).toEqual(['Not read whole.', 'Chunked framing broken.', 'Body cut.', 'Bytes after the request.']);
    expect(d.notes[0]?.text).toContain('timed out before the body was complete');
    expect(d.notes[1]?.text).toContain('At byte 7 of the body.');
    expect(d.notes[2]?.text).toBe('64.0 KiB of at least 68.4 KiB stored; the rest is not kept.');
    expect(d.notes[3]?.text).toContain('the first 5 B are kept');
    expect(d.raw.length).toBe(head.length + 100);
    expect(d.bodyView.download).toBe('/api/requests/5/body');
  });

  it('says what the HTTP server answered to a rejected request, and how much of a long head is kept', () => {
    const head = utf8('GET / HTTP/1.1\r\nX: aaaa');
    const c = captured(
      head,
      { anomalies: [{ code: 'head_incomplete', in: '', ranges: [], count: 1 }] },
      { headSize: 70000, parseError: 'request_rejected', responseStatus: 431 },
    );
    c.parsed.complete = false;
    c.parsed.end = 0;
    const empty = { bytes: new Uint8Array(), total: 0 };
    const d = detailOf(c, 'g', empty, { part: empty, mode: 'received' });
    expect(d.notes.map((n) => n.title)).toEqual(['Not read whole.', 'Head incomplete.']);
    expect(d.notes[0]?.text).toContain('answered it itself with 431;');
    expect(d.notes[1]?.text).toBe('The head ended before its empty line; 23 B of 68.4 KiB are kept.');

    const whole = detailOf(captured(head, { anomalies: [{ code: 'head_incomplete', in: '', ranges: [], count: 1 }] }, { parseError: 'request_rejected', responseStatus: 0 }), 'g', empty, { part: empty, mode: 'received' });
    expect(whole.notes[0]?.text).toContain('answered it itself;');
    expect(whole.notes[1]?.text).toBe('The head ended before its empty line; everything that was read is shown.');
  });

  it('points the download at the decoded body when the view shows it', () => {
    const head = utf8('POST / HTTP/1.1\r\n\r\n');
    const c = captured(head, { body: { framing: 'chunked', chunks: [], chunksDropped: 0, decodedSize: 3, decode: 'complete', errorAt: null, trailerFields: [], trailersDropped: 0, decompressed: null } }, { bodyStored: 10, bodySize: 10 });
    const d = detailOf(c, 'g', { bytes: utf8('3\r\nabc\r\n0\r\n'), total: 10 }, { part: { bytes: utf8('abc'), total: 3 }, mode: 'decoded' });
    expect(d.bodyView).toEqual({ mode: 'decoded', modes: ['received', 'decoded'], total: 3, download: '/api/requests/5/body/decoded' });
    expect(new TextDecoder().decode(d.body)).toBe('abc');
  });
});

describe('decompressed bodies', () => {
  const gzip = { coding: 'gzip', form: null, in: 100, out: 1180 };
  const body = (decompressed: CapturedRequest['body']['decompressed'], framing = 'none'): CapturedRequest['body'] => ({
    framing, chunks: null, chunksDropped: 0, decodedSize: framing === 'chunked' ? 100 : null, decode: null, errorAt: null, trailerFields: null, trailersDropped: 0, decompressed,
  });

  it('says what was undone, how much it grew and why it is not all', () => {
    expect(compressionOf(null)).toBeNull();
    expect(compressionOf({ stages: [gzip], undone: 1, size: 1180, ratio: 11.8, reason: null })).toEqual({ facts: 'gzip · 100 B to 1.2 KiB · 12:1', reason: '' });
    // A ratio below 1 keeps two digits, so that it never reads as 0:1.
    expect(compressionOf({ stages: [gzip], undone: 1, size: 1, ratio: 0.01, reason: null })?.facts).toBe('gzip · 100 B to 1 B · 0.01:1');
    const two = { stages: [{ coding: 'deflate', form: 'raw', in: 10, out: 20 }, { coding: 'br', form: null, in: 20, out: 45 }], undone: 2, size: 45, ratio: 4.5 };
    expect(compressionOf({ ...two, reason: 'truncated' })).toEqual({ facts: 'deflate (raw), then br · 10 B to 45 B · 4.5:1', reason: 'The compressed data ends early.' });
    expect(compressionOf({ ...two, undone: 1, size: 20, reason: 'malformed' })).toEqual({
      facts: 'deflate (raw) · 10 B to 20 B · 4.5:1',
      reason: 'The data breaks the format, or its checksum is wrong. What is shown still has that coding.',
    });
    expect(compressionOf({ stages: [], undone: 0, size: 0, ratio: null, reason: 'unknown_coding' })).toEqual({
      facts: 'not decompressed', reason: 'Content-Encoding names a coding that Skopos does not undo.',
    });
  });

  it('has words for every reason the server sends', () => {
    for (const reason of ['output_limit', 'input_limit', 'body_cut', 'truncated', 'malformed', 'trailing_data', 'failed', 'unknown_coding', 'too_many_codings', 'window_too_large', 'dictionary_needed']) {
      expect(compressionOf({ stages: [gzip], undone: 1, size: 1, ratio: 1, reason })?.reason, reason).not.toContain('Reported as');
    }
  });

  it('offers the forms there are, and marks and frames what is in the one shown', () => {
    const head = utf8('POST / HTTP/1.1\r\n\r\n');
    const part = { bytes: utf8('<script>'), total: 8 };
    const c = captured(
      head,
      {
        body: body({ stages: [gzip], undone: 1, size: 8, ratio: 0.1, reason: null }, 'chunked'),
        findings: [
          finding({ code: 'xss', in: 'body_decompressed', range: [0, 7] }),
          finding({ code: 'compression_ratio', in: 'body', range: [0, 100] }),
          finding({ code: 'analysis_partial', in: 'body_decompressed', range: [8, 8] }),
        ],
      },
      { id: 5, bodyStored: 100, bodySize: 100 },
    );
    const matches = { matches: [{ in: 'body_decompressed' as const, range: [1, 4] as [number, number] }, { in: 'body' as const, range: [0, 3] as [number, number] }], count: 2 };
    const d = detailOf(c, 'g', { bytes: utf8('raw'), total: 100 }, { part, mode: 'decompressed' }, { term: 'scr', matches });
    expect(d.bodyView).toEqual({ mode: 'decompressed', modes: ['received', 'decoded', 'decompressed'], total: 8, download: '/api/requests/5/body/decompressed' });
    expect(d.bodyMarks).toEqual([{ range: [0, 7], alarm: true }]);
    expect(d.bodyMatches).toEqual([[1, 4]]);
    // A finding about the body as a whole marks none of its bytes.
    expect(d.rawMarks).toEqual([]);
    const texts = d.notes.map((n) => `${n.title} ${n.text}`);
    expect(texts.find((t) => t.startsWith('Script injection'))).toContain('At byte 0 of the decompressed body.');
    expect(texts.find((t) => t.startsWith('Compression bomb.'))).not.toContain('At byte');
    expect(texts.find((t) => t.startsWith('Analyzed in part.'))).toContain('decompressed only up to the limit');
  });

  it('offers no decompressed form when nothing came out, and says why the data is broken', () => {
    const c = captured(utf8('POST / HTTP/1.1\r\n\r\n'), {
      body: body({ stages: [{ ...gzip, out: 0 }], undone: 0, size: 0, ratio: null, reason: 'malformed' }),
      anomalies: [{ code: 'content_encoding_malformed', in: '', ranges: [], count: 1 }],
    }, { bodyStored: 100, bodySize: 100 });
    const d = detailOf(c, 'g', empty, { part: empty, mode: 'received' });
    expect(d.bodyView.modes).toEqual(['received']);
    expect(d.notes[0]).toMatchObject({ kind: 'conflict', title: 'Compressed data broken.', text: 'The data breaks the format, or its checksum is wrong.' });
  });
});

function finding(over: Partial<Finding>): Finding {
  return { code: 'xss', variant: '', in: 'head', range: null, parent: null, decoded: null, decodedSize: 0, truncated: false, ...over };
}

describe('findingWords', () => {
  it('has fixed words for every code the server sends, red marks only for attacks', () => {
    const recognized = ['base64', 'percent_encoding', 'hex', 'hash', 'jwt', 'jwt_header', 'jwt_payload', 'high_entropy'];
    const attacks = ['scanner_user_agent', 'oast_domain', 'path_traversal', 'sql_injection', 'xss', 'template_injection', 'log4shell', 'crlf_injection', 'shell_injection', 'probe_path', 'compression_ratio'];
    for (const code of recognized) expect(findingWords(finding({ code })).kind, code).toBe('recognized');
    for (const code of attacks) expect(findingWords(finding({ code })).kind, code).toBe('attack');
    expect(findingWords(finding({ code: 'analysis_partial' })).kind).toBe('cut');
    expect(findingWords(finding({ code: 'analysis_failed' })).kind).toBe('conflict');
    expect(findingWords(finding({ code: 'jwt', variant: 'alg_none' }))).toMatchObject({ kind: 'attack', title: 'Unsigned JSON Web Token.' });
    expect(findingWords(finding({ code: 'hash', variant: 'sha256' })).text).toBe('64 hex digits, the length of a SHA-256 hash.');
    expect(findingWords(finding({ code: 'scanner_user_agent', variant: 'nmap' })).text).toBe('The User-Agent names Nmap.');
  });

  it('never writes an unknown variant or code into a sentence as more than the code of the server', () => {
    expect(findingWords(finding({ code: 'scanner_user_agent', variant: markup })).text).toBe('The User-Agent names a known scanner.');
    expect(findingWords(finding({ code: 'hash', variant: markup })).text).toBe('The form of a hash.');
    expect(findingWords(finding({ code: 'oast_domain', variant: markup })).text).not.toContain(markup);
    expect(findingWords(finding({ code: 'new_code' }))).toMatchObject({ kind: 'recognized', title: 'Pattern.', text: 'Reported as new_code.' });
  });
});

describe('placeFindings', () => {
  const head = utf8('GET /a/../../b HTTP/1.1\r\nX-Data: aGVsbG8=\r\n\r\n');
  const lines = () => galleyLines(head, head.length, []).lines;

  it('puts a finding beside its line, joins one kind on a line, and puts the findings in decoded bytes after their parent', () => {
    const ls = lines();
    const rest = placeFindings(
      ls,
      [
        finding({ code: 'path_traversal', range: [6, 9] }),
        finding({ code: 'path_traversal', range: [9, 12] }),
        finding({ code: 'base64', variant: 'text', range: [33, 41], decoded: utf8(markup), decodedSize: 60, truncated: true }),
        finding({ code: 'xss', in: 'decoded', range: [0, 5], parent: 2 }),
      ],
      0,
    );
    expect(rest).toEqual([]);
    const first = ls[0]?.notes[0];
    expect(first).toMatchObject({ kind: 'attack', title: 'Path traversal.', range: [6, 9], more: [[9, 12]] });
    expect(first?.text).toContain('Found 2 times on this line.');
    const [b64, inner] = ls[1]?.notes ?? [];
    expect(b64).toMatchObject({ kind: 'recognized', range: [33, 41] });
    expect(new TextDecoder().decode(b64?.decoded)).toBe(markup);
    expect(b64?.text).toContain(`Showing the first ${markup.length} B of 60 B decoded.`);
    expect(inner).toMatchObject({ kind: 'attack', inner: true });
    expect(inner?.text).toContain('At byte 0 of the decoded bytes above.');
  });

  it('writes notes about the body with where they are, joins one kind, and says what was dropped', () => {
    const rest = placeFindings(
      lines(),
      [
        finding({ code: 'path_traversal', in: 'body', range: [4, 7] }),
        finding({ code: 'path_traversal', in: 'body', range: [7, 10] }),
        finding({ code: 'path_traversal', in: 'body', range: [10, 13] }),
        finding({ code: 'xss', in: 'body_decoded', range: [9, 20], decoded: utf8('<script>') }),
        finding({ code: 'high_entropy', variant: 'body', in: 'body', range: [0, 300] }),
        finding({ code: 'analysis_partial', in: 'body', range: [1048576, 2000000] }),
        finding({ code: 'base64', in: 'body', range: [0, 20], decoded: null, decodedSize: 15, truncated: true }),
        finding({ code: 'analysis_failed', in: '' }),
      ],
      3,
    );
    expect(rest.map((n) => n.title)).toEqual([
      'Path traversal.',
      'Script injection marker.',
      'Compressed or encrypted.',
      'Analyzed in part.',
      'Base64.',
      'Analysis failed.',
      'More findings.',
    ]);
    expect(rest[0]?.text).toContain('Found 3 times in the body, first at byte 4.');
    expect(rest[1]?.text).toContain('It shows once the value is percent-decoded. At byte 9 of the decoded body.');
    expect(rest[4]?.text).toContain('15 B decoded, not shown: the request holds too many decoded bytes.');
    expect(rest[6]?.text).toBe('3 more findings are not shown; the analysis reports at most 200 for a request.');
  });

  it('keeps a note of its own for each finding that shows decoded bytes', () => {
    const rest = placeFindings(
      lines(),
      [
        finding({ code: 'xss', in: 'body', range: [0, 9], decoded: utf8('<script>') }),
        finding({ code: 'xss', in: 'body', range: [20, 29], decoded: utf8('<svg>') }),
      ],
      0,
    );
    expect(rest.map((n) => new TextDecoder().decode(n.decoded))).toEqual(['<script>', '<svg>']);
  });
});

describe('findingMarks', () => {
  it('shifts and cuts the ranges of one part, and marks nothing for a finding about a whole body', () => {
    const fs = [
      finding({ code: 'xss', in: 'body', range: [2, 8] }),
      finding({ code: 'base64', in: 'body', range: [9, 400] }),
      finding({ code: 'hash', in: 'head', range: [0, 4] }),
      finding({ code: 'high_entropy', variant: 'body', in: 'body', range: [0, 400] }),
      finding({ code: 'xss', in: 'body', range: [500, 510] }),
    ];
    expect(findingMarks(fs, 'body', 10, 100)).toEqual([
      { range: [12, 18], alarm: true },
      { range: [19, 100], alarm: false },
    ]);
  });

  it('marks the body view by the part it shows', () => {
    const head = utf8('POST / HTTP/1.1\r\n\r\n');
    const c = captured(head, {
      body: { framing: 'chunked', chunks: [], chunksDropped: 0, decodedSize: 3, decode: 'complete', errorAt: null, trailerFields: [], trailersDropped: 0, decompressed: null },
      findings: [finding({ code: 'xss', in: 'body_decoded', range: [0, 3] }), finding({ code: 'hex', in: 'body', range: [3, 5] })],
    });
    const asReceived = { bytes: utf8('3\r\nabc\r\n0\r\n'), total: 10 };
    const decoded = detailOf(c, 'g', asReceived, { part: { bytes: utf8('abc'), total: 3 }, mode: 'decoded' });
    expect(decoded.bodyMarks).toEqual([{ range: [0, 3], alarm: true }]);
    const raw = detailOf(c, 'g', asReceived, { part: asReceived, mode: 'received' });
    expect(raw.bodyMarks).toEqual([{ range: [3, 5], alarm: false }]);
    expect(raw.rawMarks).toEqual([{ range: [head.length + 3, head.length + 5], alarm: false }]);
  });
});

describe('slipOf', () => {
  it('carries the tags of the request and its size', () => {
    expect(slipOf(summary(), 'g').tags).toEqual([]);
    expect(slipOf(summary({ tags: ['injection', 'future_tag'] }), 'g').tags).toEqual(['injection', 'future_tag']);
    expect(slipOf(summary({ headSize: 10, bodySize: 20, trailingSize: 3 }), 'g').size).toBe(33);
  });
});

describe('choices of the filters', () => {
  it('offers every finding a request can be filtered by with its title, and none that only stands inside another', () => {
    const codes = findingChoices.map((c) => c.code);
    expect(codes).toContain('sql_injection');
    expect(codes).toContain('jwt');
    expect(codes).not.toContain('jwt_header');
    expect(findingChoices.every((c) => c.title !== '' && !c.title.endsWith('.') && !c.title.startsWith('Pattern'))).toBe(true);
    expect(findingTitle('xss')).toBe('Script injection marker');
    expect(findingTitle('nope')).toBe('nope');
    expect(anomalyChoices.map((c) => c.code)).toContain('content_length_with_transfer_encoding');
    expect(anomalyTitle('bare_lf')).toBe('Bare line feed');
  });
});

describe('forwarding fields', () => {
  // A head with every forwarding field, each on its own line after the
  // request line; fields gives their offsets as the server would.
  function forwardingHead(lines: string[]) {
    const text = `GET / HTTP/1.1\r\n${lines.map((l) => `${l}\r\n`).join('')}\r\n`;
    const head = utf8(text);
    const fields: Field[] = [];
    let at = 'GET / HTTP/1.1\r\n'.length;
    for (const l of lines) {
      const colon = l.indexOf(':');
      fields.push({ line: [at, at + l.length + 2], name: [at, at + colon], value: [at + colon + 2, at + l.length], noColon: false, folded: false, joined: null });
      at += l.length + 2;
    }
    return { head, fields };
  }
  const all = ['X-Forwarded-For: 203.0.113.9', 'Forwarded: for=198.51.100.1', 'X-Forwarded-Proto: https', 'X-Real-IP: 192.0.2.7', 'X-Other: 1'];

  function notesOf(proxy: ProxyReport | null) {
    const { head, fields } = forwardingHead(all);
    const c = captured(head, {}, { proxy });
    c.parsed.fields = fields;
    const d = detailOf(c, 'g', empty, { part: empty, mode: 'received' });
    return d.lines.slice(1, 6).map((l) => l.notes.filter((n) => n.kind === 'untrusted').map((n) => n.text));
  }

  it('marks every forwarding field as not believed when the peer is no trusted proxy, once', () => {
    const notes = notesOf(null);
    expect(notes.slice(0, 4).every((n) => n.length === 1 && n[0] === 'The peer is no trusted proxy; shown as data only.')).toBe(true);
    expect(notes[4]).toEqual([]);
    // The finding of the analysis brings the note for its field; the UI
    // adds none of its own there, and still notes the fields whose finding
    // was cut.
    const { head, fields } = forwardingHead(all);
    const name = fields[0]?.name ?? [0, 0];
    const finding: Finding = { code: 'forwarding_untrusted', variant: 'x-forwarded-for', in: 'head', range: name, parent: null, decoded: null, decodedSize: 0, truncated: false };
    const c = captured(head, { findings: [finding] });
    c.parsed.fields = fields;
    const d = detailOf(c, 'g', empty, { part: empty, mode: 'received' });
    expect(d.lines[1]?.notes.map((n) => [n.kind, n.text])).toEqual([['untrusted', 'The peer is no trusted proxy; shown as data only.']]);
    expect(d.lines[2]?.notes.filter((n) => n.kind === 'untrusted')).toHaveLength(1);
  });

  it('marks only the fields Skopos did not believe from a trusted proxy', () => {
    const xff = notesOf({ header: 'x-forwarded-for', problem: null, proto: 'https', host: null });
    expect(xff[0]).toEqual([]);
    expect(xff[2]).toEqual([]);
    expect(xff[1]?.[0]).toContain('Skopos believes only x-forwarded-for, x-forwarded-proto from a trusted proxy');
    expect(xff[3]?.length).toBe(1);
    // Without a scheme in the report, X-Forwarded-Proto was not believed.
    const bare = notesOf({ header: 'x-forwarded-for', problem: null, proto: null, host: null });
    expect(bare[0]).toEqual([]);
    expect(bare[2]?.[0]).toContain('Skopos believes only x-forwarded-for from a trusted proxy');
    const fwd = notesOf({ header: 'forwarded', problem: null, proto: null, host: null });
    expect(fwd[1]).toEqual([]);
    expect([fwd[0], fwd[2], fwd[3]].every((n) => n?.length === 1)).toBe(true);
    // A configured field of its own counts as forwarding, also when its
    // name is in no list of the UI.
    const own = notesOf({ header: 'x-other', problem: 'missing', proto: null, host: null });
    expect(own[4]).toEqual([]);
    expect(own[0]?.length).toBe(1);
  });

  it('carries the client and the report of the proxy into the detail', () => {
    const proxy: ProxyReport = { header: 'x-forwarded-for', problem: null, proto: 'https', host: 'shop.example' };
    const d = detailOf(captured(utf8('GET / HTTP/1.1\r\n\r\n'), {}, { peerAddr: '10.0.0.5:1', clientAddr: '203.0.113.9', proxy }), 'g', empty, { part: empty, mode: 'received' });
    expect(d.peer).toBe('10.0.0.5:1');
    expect(d.client).toBe('203.0.113.9');
    expect(d.proxy).toEqual(proxy);
  });
});

describe('detailOf with a search', () => {
  it('puts the places of the server into the raw bytes and the body view, shifted and cut', () => {
    const head = utf8('GET /union HTTP/1.1\r\n\r\n');
    const body = { bytes: utf8('a union b'), total: 9 };
    const matches = {
      matches: [
        { in: 'head' as const, range: [5, 10] as [number, number] },
        { in: 'body' as const, range: [2, 7] as [number, number] },
        { in: 'body' as const, range: [8, 20] as [number, number] },
        { in: 'body_decoded' as const, range: [0, 3] as [number, number] },
      ],
      count: 7,
    };
    const d = detailOf(captured(head), 'g', body, { part: body, mode: 'received' }, { term: 'union', matches });
    expect(d.search).toEqual({ term: 'union', count: 7, listed: 4 });
    expect(d.rawMatches).toEqual([
      [5, 10],
      [head.length + 2, head.length + 7],
      [head.length + 8, head.length + 9],
    ]);
    expect(d.bodyMatches).toEqual([
      [2, 7],
      [8, 9],
    ]);
    const decoded = detailOf(captured(head), 'g', body, { part: body, mode: 'decoded' }, { term: 'union', matches });
    expect(decoded.bodyMatches).toEqual([[0, 3]]);
    const none = detailOf(captured(head), 'g', body, { part: body, mode: 'received' });
    expect(none.search).toBeNull();
    expect(none.rawMatches).toEqual([]);
  });
});

// The server writes the IDs of its tags into the shared file; the UI must
// know each of them, in the same order, and the forwarding fields of the
// analysis.
describe('tags', () => {
  it('knows the tags of the server in their order', () => {
    expect(tagList.map((t) => t.id)).toEqual(sharedTags.tags);
    for (const t of tagList) {
      expect(t.known).toBe(true);
      expect(t.name).not.toBe('');
      expect(t.text).toMatch(/\.$/);
      expect(tagClass(t.id)).toBe(`tag-color--${t.id}`);
    }
    expect(new Set(tagList.map((t) => t.name)).size).toBe(tagList.length);
  });

  it('shows a tag of a newer server in grey with its ID', () => {
    expect(tagInfo('future_tag')).toEqual({ id: 'future_tag', name: 'future_tag', text: 'A tag of a newer version of Skopos.', known: false });
    expect(tagClass('future_tag')).toBe('tag-color--unknown');
    // An ID never becomes a class of its own unless it is in the list.
    expect(tagClass('x y" onclick')).toBe('tag-color--unknown');
  });

  it('marks the same forwarding fields as the analysis', () => {
    expect(forwardingFields).toEqual(forwarding.fields);
  });
});

describe('words for the new codes', () => {
  it('offers them as choices with a title of their own', () => {
    for (const code of ['tag_characters', 'bidi_control', 'zero_width', 'override_header', 'forwarding_untrusted', 'tls_old_version', 'tls_weak_cipher', 'basic_auth']) {
      expect(findingChoices.map((c) => c.code)).toContain(code);
      expect(findingTitle(code)).not.toBe('Pattern');
    }
    expect(anomalyChoices.map((c) => c.code)).toContain('request_rejected');
  });

  it('marks hidden text by its danger and words every variant without captured bytes', () => {
    const f = (code: string, variant = ''): Finding => ({ code, variant, in: '', range: null, parent: null, decoded: null, decodedSize: 0, truncated: false });
    expect(findingWords(f('tag_characters')).kind).toBe('attack');
    expect(findingWords(f('bidi_control')).kind).toBe('attack');
    expect(findingWords(f('zero_width')).kind).toBe('recognized');
    expect(findingWords(f('forwarding_untrusted', 'x-forwarded-for')).kind).toBe('untrusted');
    expect(findingWords(f('override_header', 'x-original-url')).kind).toBe('recognized');
    expect(findingWords(f('tls_old_version', 'tls1_0')).text).toContain('TLS 1.0');
    for (const v of ['rc4', '3des', 'rsa_kex', 'cbc']) expect(findingWords(f('tls_weak_cipher', v)).text).not.toBe('The negotiated cipher suite is weak.');
    expect(findingWords(f('tls_weak_cipher', '<b>')).text).toBe('The negotiated cipher suite is weak.');
    expect(findingWords(f('tls_old_version', '<b>')).text).not.toContain('<b>');
  });

  it('leaves the anomaly of a request not read whole to the note that says why', () => {
    const c = captured(utf8('GET / HTTP/1.1\r\n\r\n'), { anomalies: [{ code: 'request_rejected', in: '', ranges: [], count: 1 }] }, { parseError: 'body_incomplete' });
    const d = detailOf(c, 'g', empty, { part: empty, mode: 'received' });
    expect(d.notes.filter((n) => n.title === 'Not read whole.')).toHaveLength(1);
  });
});
