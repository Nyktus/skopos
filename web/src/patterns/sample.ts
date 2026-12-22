// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Synthetic sample data for the pattern page, which exists in development
// builds only. Addresses come from the documentation ranges (RFC 5737) and
// host names from example.net. Hostile values are part of the sample on
// purpose: the page is where the design is checked against them.

import { utf8 } from '../lib/bytes';
import { exportNotes, exportRefusal } from '../lib/export';
import type { CaptureStatus, GalleyLine, GroupView, MarginNote, RequestDetail, RequestSlip } from '../model';

const cp = (...xs: number[]) => String.fromCodePoint(...xs);
const ZWSP = cp(0x200b);
const NBSP = cp(0xa0);
const RLO = cp(0x202e);

export const status: CaptureStatus = { stored: 19293798, pending: 0, limit: 1024 ** 3 };

export const groups: GroupView[] = [
  { id: 1, pathPrefix: '/hooks/github', host: 'hooks.example.net', state: 'running', captured: 12, limit: 25, windowStarted: '2026-12-12T13:58:02.114207Z', stored: 41, notRecorded: [] },
  { id: 2, pathPrefix: '/api', host: 'api.example.net', state: 'running', captured: 7, limit: 25, windowStarted: '2026-12-12T14:01:40.000000Z', stored: 7, notRecorded: [] },
  {
    id: 3,
    pathPrefix: '/hooks/stripe',
    host: '',
    state: 'limit',
    captured: null,
    limit: 25,
    windowStarted: null,
    stored: 25,
    notRecorded: [{ reason: 'limit_reached', count: 37 }],
  },
  {
    id: 4,
    pathPrefix: '/',
    host: '',
    state: 'stopped',
    captured: null,
    limit: 25,
    windowStarted: null,
    stored: 112,
    notRecorded: [{ reason: 'group_stopped', count: 18 }],
  },
];

export const globalNotRecorded = [
  { reason: 'malformed', count: 3 },
  { reason: 'incomplete', count: 2 },
  { reason: 'tls_handshake', count: 5 },
  { reason: 'queue_full', count: 0 },
];

export const notRecordedRows = [
  { reason: 'limit_reached', count: 37, group: '/hooks/stripe' },
  { reason: 'group_stopped', count: 18, group: '/ (catch-all)' },
  ...globalNotRecorded,
];

// head joins lines into the bytes of a head and returns the galley lines
// with their offsets; a line given as [text, 'lf'] ends with a bare LF.
// A note given with range 'value' marks the field value of its line,
// everything after ': '.
type SampleNote = Omit<MarginNote, 'range'> & { range?: 'value' };

function head(lines: (string | [string, 'lf'])[], notes: Record<number, SampleNote[]>) {
  const parts: number[] = [];
  const galley: GalleyLine[] = [];
  lines.forEach((l, i) => {
    const [text, end] = typeof l === 'string' ? [l, 'crlf' as const] : l;
    const bytes = utf8(text);
    const start = parts.length;
    parts.push(...bytes);
    const valueStart = start + text.indexOf(': ') + 2;
    const lineNotes = (notes[i] ?? []).map(({ range, ...n }): MarginNote =>
      range === 'value' ? { ...n, range: [valueStart, start + bytes.length] } : n,
    );
    galley.push({ start, end: start + bytes.length, terminator: end, notes: lineNotes });
    parts.push(...(end === 'crlf' ? [0x0d, 0x0a] : [0x0a]));
  });
  return { bytes: new Uint8Array(parts), lines: galley };
}

const json = '{"user":"admin","password":"correct-horse"}';
const chunked = `${json.length.toString(16)}\r\n${json}\r\n0\r\n\r\n`;
const cookie = `session=eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.${'eyJzdWIiOiI0MiIsInJvbGUiOiJhZG1pbiJ9'.repeat(30)}.sig`;

const built = head(
  [
    'POST /api/v1/login HTTP/1.1',
    'Host: api.example.net',
    'user-agent: sqlmap/1.8.11#stable (https://sqlmap.org)',
    'Content-Type: application/json',
    'Content-Length: 61',
    'Transfer-Encoding: chunked',
    'X-Forwarded-For: 10.0.0.4',
    `X-Debug: on${ZWSP}e${NBSP}two`,
    `Cookie: ${cookie}`,
    ['Connection: keep-alive', 'lf'],
    '',
  ],
  {
    2: [{ kind: 'attack', title: 'Scanner.', text: 'The User-Agent names sqlmap.', range: 'value' }],
    4: [{ kind: 'differs', title: 'Length differs.', text: `61 declared, ${json.length} decoded; the chunked framing wins.`, range: 'value' }],
    5: [{ kind: 'conflict', title: 'Both framings sent.', text: 'Content-Length together with Transfer-Encoding.', range: 'value' }],
    6: [{ kind: 'untrusted', title: 'Not believed.', text: 'The peer is no trusted proxy; shown as data only.', range: 'value' }],
    7: [{ kind: 'invisible', title: 'Invisible characters.', text: 'U+200B and U+00A0 in the value.', range: 'value' }],
    8: [
      { kind: 'cut', title: 'Cut for display.', text: `${cookie.length + 8} bytes in full; Raw and Hex show every byte.` },
      { kind: 'recognized', title: 'JSON Web Token.', text: 'Header and payload follow, decoded. Skopos never checks the signature.' },
      { kind: 'recognized', title: 'Token payload.', text: 'Decoded from Base64url.', decoded: utf8('{"sub":"42","role":"admin"}') },
      { kind: 'attack', title: 'SQL injection marker.', text: 'Quotes, comments or keywords that break out of an SQL statement. At byte 9 of the decoded bytes above.', inner: true },
    ],
    9: [{ kind: 'conflict', title: 'Bare line feed.', text: 'The line ends with LF alone, not CR LF.' }],
  },
);

const login = built;

const loginBody = utf8(chunked);
const loginRaw = new Uint8Array(login.bytes.length + loginBody.length);
loginRaw.set(login.bytes);
loginRaw.set(loginBody, login.bytes.length);

export const detail: RequestDetail = {
  id: '1042',
  received: '2026-12-12T14:06:58.208311Z',
  peer: '198.51.100.23:51544',
  client: '198.51.100.23',
  proxy: null,
  tls: {
    version: 'TLS 1.3',
    cipher: 'TLS_AES_128_GCM_SHA256',
    serverName: utf8('shop.example.net'),
    alpn: [utf8('h2'), utf8('http/1.1')],
    // The example of the JA4 specification.
    ja4: 't13d1516h2_8daaf6152771_e5627efa2ab1',
    clientHello: {
      ja4R:
        't13d1516h2_002f,0035,009c,009d,1301,1302,1303,c013,c014,c02b,c02c,c02f,c030,cca8,cca9_' +
        '0005,000a,000b,000d,0012,0015,0017,001b,0023,002b,002d,0033,4469,ff01_0403,0804,0401,0503,0805,0501,0806,0601',
      ja4O: 't13d1516h2_acb858a92679_18f69afefd3d',
      ja4RO:
        't13d1516h2_1301,1302,1303,c02b,c02f,c02c,c030,cca9,cca8,c013,c014,009c,009d,002f,0035_' +
        '0000,0017,ff01,000a,000b,0023,0010,0005,000d,0012,0033,002d,002b,001b,4469,0015_0403,0804,0401,0503,0805,0501,0806,0601',
      cipherSuites: [
        { code: 0x1a1a, name: null, grease: true },
        { code: 0x1301, name: 'TLS_AES_128_GCM_SHA256', grease: false },
        { code: 0x1302, name: 'TLS_AES_256_GCM_SHA384', grease: false },
        { code: 0x1303, name: 'TLS_CHACHA20_POLY1305_SHA256', grease: false },
        { code: 0xc02b, name: 'TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256', grease: false },
        { code: 0x009c, name: 'TLS_RSA_WITH_AES_128_GCM_SHA256', grease: false },
        { code: 0x002f, name: 'TLS_RSA_WITH_AES_128_CBC_SHA', grease: false },
      ],
      extensions: [
        { code: 0x2a2a, name: null, grease: true },
        { code: 0x0000, name: 'server_name', grease: false },
        { code: 0x0017, name: 'extended_master_secret', grease: false },
        { code: 0x0010, name: 'application_layer_protocol_negotiation', grease: false },
        { code: 0x4469, name: null, grease: false },
      ],
      signatureSchemes: [
        { code: 0x0403, name: 'ecdsa_secp256r1_sha256', grease: false },
        { code: 0x0804, name: 'rsa_pss_rsae_sha256', grease: false },
      ],
    },
  },
  group: '/api',
  tags: ['injection', 'header_spoofing', 'smuggling', 'malformed', 'encoded'],
  method: utf8('POST'),
  target: utf8('/api/v1/login'),
  version: utf8('HTTP/1.1'),
  decodedPath: null,
  raw: loginRaw,
  headEnd: login.bytes.length,
  lines: login.lines,
  body: loginBody,
  bodyMarks: [{ range: [13, 18], alarm: false }],
  rawMarks: [],
  search: null,
  rawMatches: [],
  bodyMatches: [],
  malformed: false,
  notes: [{ kind: 'differs', title: 'Bytes after the request.', text: '9 B arrived after the request. Raw shows them.' }],
  trailing: utf8('GET / HTT'),
  sizes: { head: login.bytes.length, body: loginBody.length, bodyExact: true, bodyStored: loginBody.length, trailing: 9 },
  compression: null, bodyView: { mode: 'received', modes: ['received', 'decoded'], total: loginBody.length, download: null },
  exports: {
    curl: null,
    curlRefused: exportRefusal({ code: 'unsafe', in: 'field', field: 6 }, 'curl'),
    curlNotes: [],
    curlBodyFile: null,
    har: null,
    harRefused: null,
    harNotes: exportNotes(['body_decoded', 'trailing_dropped'], 'har'),
    raw: null,
  },
};

const malformedRaw = new Uint8Array([
  ...utf8('GE'),
  0x00,
  ...utf8('T /admin HTTP/1.1\r\nHost: '),
  0xff,
  0xfe,
  ...utf8('\r\nX-Hdr : spaced\n'),
]);

export const malformed: RequestDetail = {
  id: '1037',
  received: '2026-12-12T14:04:02.660004Z',
  peer: '203.0.113.4:40122',
  client: '203.0.113.4',
  proxy: null,
  tls: null,
  group: 'not matched',
  tags: ['malformed', 'incomplete'],
  method: null,
  target: null,
  version: null,
  decodedPath: null,
  raw: malformedRaw,
  headEnd: malformedRaw.length,
  lines: [],
  body: new Uint8Array(),
  bodyMarks: [],
  rawMarks: [],
  search: null,
  rawMatches: [],
  bodyMatches: [],
  malformed: true,
  notes: [{ kind: 'cut', title: 'Head incomplete.', text: 'The head ended before its empty line; everything that was read is shown.' }],
  trailing: new Uint8Array(),
  sizes: { head: malformedRaw.length, body: 0, bodyExact: true, bodyStored: 0, trailing: 0 },
  compression: null, bodyView: { mode: 'received', modes: ['received'], total: 0, download: null },
  exports: {
    curl: null,
    curlRefused: exportRefusal({ code: 'unreadable', in: 'head', field: null }, 'curl'),
    curlNotes: [],
    curlBodyFile: null,
    har: null,
    harRefused: exportRefusal({ code: 'unreadable', in: 'head', field: null }, 'har'),
    harNotes: [],
    raw: null,
  },
};

const slip = (
  id: string,
  received: string,
  group: string,
  method: Uint8Array | null,
  target: Uint8Array | null,
  size: number,
  tags: RequestSlip['tags'] = [],
): RequestSlip => ({ id, received, group, method, target, size, tags });

export const slips: RequestSlip[] = [
  slip('1046', '2026-12-12T14:07:53.412000Z', '/hooks/github', utf8('POST'), utf8('/hooks/github'), 3174, ['credentials', 'encoded']),
  slip('1045', '2026-12-12T14:07:41.009000Z', '/ catch-all', utf8('GET'), utf8('/.env'), 412, ['path_probe', 'scanner']),
  slip('1044', '2026-12-12T14:07:12.551000Z', '/ catch-all', utf8('GET'), utf8(`/files/${RLO}gpj.exe`), 377, ['hidden_text']),
  slip('1043', '2026-12-12T14:07:02.118000Z', '/ catch-all', utf8('GET'), utf8('/search?q=<img src=x onerror=alert(1)>'), 451, ['injection', 'weak_tls']),
  slip('1042', '2026-12-12T14:06:58.208311Z', '/api', utf8('POST'), utf8('/api/v1/login'), loginRaw.length, ['injection', 'header_spoofing', 'smuggling', 'malformed', 'encoded']),
  slip('1041', '2026-12-12T14:06:12.775000Z', '/ catch-all', utf8('GET'), utf8('/wp-login.php'), 288),
  slip('1040', '2026-12-12T14:05:30.101000Z', '/hooks/stripe', utf8('PUT'), utf8('/hooks/stripe'), 1843, ['smuggling', 'compression']),
  slip(
    '1039',
    '2026-12-12T14:05:02.904000Z',
    '/ catch-all',
    utf8('GET'),
    utf8(`/${'..%2f'.repeat(40)}etc/passwd`),
    642,
    ['path_probe', 'obfuscated'],
  ),
  slip('1038', '2026-12-12T14:04:40.330000Z', '/ catch-all', utf8('PROPFIND'), new Uint8Array([0x2f, 0x78, 0xff, 0xc0, 0xaf]), 230, ['obfuscated', 'incomplete', 'experimental_tag']),
  slip('1037', '2026-12-12T14:04:02.660004Z', 'not matched', null, null, malformedRaw.length, ['malformed', 'incomplete']),
  slip('1036', '2026-12-12T14:03:47.031000Z', '/hooks/github', utf8('POST'), utf8('/hooks/github'), 2961),
  slip('1035', '2026-12-12T14:02:11.884000Z', '/ catch-all', utf8('OPTIONS'), utf8('*'), 203),
];

export const arrivals: RequestSlip[] = [
  slip('1049', '2026-12-12T14:08:20.017000Z', '/api', utf8('GET'), utf8('/api/v1/me'), 318),
  slip('1048', '2026-12-12T14:08:11.442000Z', '/hooks/github', utf8('POST'), utf8('/hooks/github'), 3302),
  slip('1047', '2026-12-12T14:08:02.090000Z', '/ catch-all', utf8('HEAD'), utf8('/'), 141),
];

// Values that must stay text and stay inside their box, shown one by one.
export const hostileValues: { label: string; bytes: Uint8Array }[] = [
  { label: 'Markup', bytes: utf8('"><script>alert(document.cookie)</script>') },
  { label: 'Right-to-left override', bytes: utf8(`invoice${RLO}fdp.exe`) },
  { label: 'Zero width and no-break space', bytes: utf8(`ad${ZWSP}min${NBSP}panel`) },
  { label: 'Tag characters', bytes: utf8(`ok${cp(0xe0069, 0xe0067, 0xe006e, 0xe006f, 0xe0072, 0xe0065)}`) },
  { label: 'Invalid UTF-8', bytes: new Uint8Array([0x61, 0xff, 0x62, 0xc0, 0xaf, 0xed, 0xa0, 0x80]) },
  { label: 'Control characters', bytes: new Uint8Array([0x6f, 0x6b, 0x00, 0x1b, 0x5b, 0x33, 0x31, 0x6d, 0x07, 0x7f]) },
  { label: 'One long word', bytes: utf8('A'.repeat(600)) },
];

// detailFor makes a plain detail for a slip that has no sample of its own: a
// request line, a Host field and nothing else.
export function detailFor(s: RequestSlip): RequestDetail {
  if (s.id === detail.id) return detail;
  if (s.id === malformed.id) return malformed;
  const line = new Uint8Array([...(s.method ?? []), 0x20, ...(s.target ?? []), ...utf8(' HTTP/1.1')]);
  // Behind the trusted proxy of the sample, with the fields it believed.
  const built = head(['', 'Host: example.net', 'X-Forwarded-For: 203.0.113.77', 'X-Forwarded-Proto: https', 'X-Forwarded-Host: shop.example.net', ''], {});
  const raw = new Uint8Array([...line, ...built.bytes.subarray(0)]);
  // The first line of the template was empty; it becomes the request line.
  const lines = built.lines.map((l, i) =>
    i === 0 ? { ...l, start: 0, end: line.length } : { ...l, start: l.start + line.length, end: l.end + line.length },
  );
  return {
    id: s.id,
    received: s.received,
    // Behind a trusted proxy that ended TLS.
    peer: '10.0.0.5:52210',
    client: '203.0.113.77',
    proxy: { header: 'x-forwarded-for', problem: null, proto: 'https', host: 'shop.example.net' },
    tls: null,
    group: s.group,
    tags: s.tags,
    method: s.method,
    target: s.target,
    version: utf8('HTTP/1.1'),
    decodedPath: null,
    raw,
    headEnd: raw.length,
    lines,
    body: new Uint8Array(),
    bodyMarks: [],
    rawMarks: [],
    search: null,
    rawMatches: [],
    bodyMatches: [],
    malformed: false,
    notes: [],
    trailing: new Uint8Array(),
    sizes: { head: raw.length, body: 0, bodyExact: true, bodyStored: 0, trailing: 0 },
    compression: null, bodyView: { mode: 'received', modes: ['received'], total: 0, download: null },
    exports: {
      curl: utf8(`curl --http1.1 -X 'GET' --globoff --request-target '/' -H 'User-Agent:' -H 'Accept:' --url 'http://shop.example/'`),
      curlRefused: null,
      curlNotes: [],
      curlBodyFile: null,
      har: null,
      harRefused: null,
      harNotes: [],
      raw: null,
    },
  };
}
