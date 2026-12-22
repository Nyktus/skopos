// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { vi } from 'vitest';

// A stand-in for the API in tests: it records every call and answers with
// what the test decides. No test reaches a network.

export interface Call {
  method: string;
  url: string;
  headers: Record<string, string>;
  body: string | null;
  credentials: RequestCredentials | undefined;
}

export interface Answer {
  status: number;
  body?: string;
  // Bytes instead of text, for downloads.
  raw?: Uint8Array;
  type?: string;
  headers?: Record<string, string>;
}

export function json(status: number, data: unknown): Answer {
  return { status, body: JSON.stringify(data), type: 'application/json' };
}

export function text(status: number, body: string): Answer {
  return { status, body, type: 'text/plain; charset=utf-8' };
}

export function fakeApi(answer: (call: Call) => Answer | Promise<Answer>) {
  const calls: Call[] = [];
  const fetch = vi.fn(async (input: RequestInfo | URL, init: RequestInit = {}) => {
    const headers: Record<string, string> = {};
    // Names in lower case, as HTTP compares them; the Headers of the test
    // environment keep the case they were given.
    new Headers(init.headers).forEach((v, k) => {
      headers[k.toLowerCase()] = v;
    });
    const call: Call = {
      method: init.method ?? 'GET',
      url: String(input),
      headers,
      body: typeof init.body === 'string' ? init.body : null,
      credentials: init.credentials,
    };
    calls.push(call);
    const signal = init.signal;
    const aborted = () => new DOMException('The operation was aborted.', 'AbortError');
    if (signal?.aborted) throw aborted();
    const a = await Promise.race([
      Promise.resolve(answer(call)),
      new Promise<never>((_, reject) => signal?.addEventListener('abort', () => reject(aborted()))),
    ]);
    const out: Record<string, string> = { ...(a.headers ?? {}) };
    if (a.type) out['Content-Type'] = a.type;
    const body: BodyInit | null = a.raw ? new Blob([a.raw.slice()]) : (a.body ?? null);
    return new Response(body, { status: a.status, headers: out });
  });
  vi.stubGlobal('fetch', fetch);
  return { calls, fetch };
}

// A group as the API writes it.
export function apiGroup(over: Record<string, unknown> = {}) {
  return {
    id: 1,
    position: 0,
    path_prefix: '/hooks',
    host: '',
    limit: 25,
    response: { responder: 'static', status: 200, headers: [], body: '' },
    created_at: '2026-12-12T10:00:00.000000Z',
    running: true,
    window: { id: 7, started_at: '2026-12-12T13:58:02.114207Z', stopped_at: null, stop_reason: null, limit: 25, captured: 3 },
    last_stop: null,
    last_window: null,
    requests: 3,
    ...over,
  };
}

export function apiStatus(drops: unknown[] = [], index: { pending: number } | null = { pending: 0 }) {
  return { storage: { stored: 2048, pending: 0, limit: 1024 ** 3 }, drops, index };
}

const encoder = new TextEncoder();

function b64(bytes: Uint8Array): string {
  let bin = '';
  for (const b of bytes) bin += String.fromCharCode(b);
  return btoa(bin);
}

function bytesOf(v: string | Uint8Array): Uint8Array {
  return typeof v === 'string' ? encoder.encode(v) : v;
}

// A captured request in a list, as the API writes it.
export function apiSummary(over: Record<string, unknown> = {}) {
  return {
    id: 1,
    group_id: 1,
    window_id: 7,
    received_at: '2026-12-12T14:06:58.208311Z',
    peer_addr: '192.0.2.10:51544',
    client_addr: '192.0.2.10',
    proxy: null,
    method: b64(bytesOf('GET')),
    target: b64(bytesOf('/x')),
    proto: b64(bytesOf('HTTP/1.1')),
    path: b64(bytesOf('/x')),
    host: b64(bytesOf('a.example.net')),
    shortened: false,
    head_size: 40,
    body_size: 0,
    body_size_exact: true,
    body_stored: 0,
    trailing_size: 0,
    parse_error: '',
    response_status: 200,
    tls: null,
    analyzed: true,
    findings: [],
    anomalies: [],
    tags: [],
    ...over,
  };
}

// The detail of a captured request with the given head, as the API writes
// it. The request line is found the way the server finds it; fields are
// left out, because the views take lines from the head itself.
export function apiDetail(head: string | Uint8Array, over: { request?: Record<string, unknown>; anomalies?: unknown[]; findings?: unknown[]; findingsDropped?: number; body?: Record<string, unknown>; trailing?: Uint8Array; alpn?: Uint8Array[] | null; clientHello?: Record<string, unknown> | null; export?: Record<string, unknown> } = {}) {
  const h = bytesOf(head);
  let lineEnd = h.indexOf(0x0a);
  if (lineEnd < 0) lineEnd = h.length;
  const lineStop = lineEnd > 0 && h[lineEnd - 1] === 0x0d ? lineEnd - 1 : lineEnd;
  const first = h.indexOf(0x20);
  const last = h.subarray(0, lineStop).lastIndexOf(0x20);
  const complete = (() => {
    for (let i = 0; i + 3 < h.length; i++) if (h[i] === 13 && h[i + 1] === 10 && h[i + 2] === 13 && h[i + 3] === 10) return i + 4;
    return 0;
  })();
  const spans =
    first > 0 && last > first && last < lineStop
      ? { method: [0, first], target: [first + 1, last], proto: [last + 1, lineStop] }
      : { method: null, target: null, proto: null };
  return {
    request: apiSummary({ head_size: h.length, ...over.request }),
    head: b64(h),
    trailing: b64(over.trailing ?? new Uint8Array()),
    alpn: over.alpn ? over.alpn.map(b64) : null,
    client_hello: over.clientHello ?? null,
    parsed: {
      complete: complete > 0,
      end: complete,
      leading_empty_lines: 0,
      bare_lf: false,
      fields_dropped: 0,
      ...spans,
      fields: [],
      query: [],
      query_dropped: 0,
      cookies: [],
      cookies_dropped: 0,
    },
    body: { framing: 'none', chunks: null, chunks_dropped: 0, decoded_size: null, decode: null, error_at: null, trailer_fields: null, trailers_dropped: 0, decompressed: null, ...over.body },
    anomalies: over.anomalies ?? [],
    findings: over.findings ?? [],
    findings_dropped: over.findingsDropped ?? 0,
    export: over.export ?? {
      curl: { command: null, refused: { code: 'unreadable', in: 'head', field: null }, notes: [], body_file: null },
      har: { refused: null, notes: [] },
    },
  };
}

// bytes answers with raw bytes, as the body endpoints do.
export function bytesAnswer(status: number, body: Uint8Array, headers: Record<string, string> = {}): Answer {
  return { status, raw: body, headers, type: 'application/octet-stream' };
}
