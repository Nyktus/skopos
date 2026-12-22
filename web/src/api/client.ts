// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// The client of the API under /api. Every answer is read field by field into
// the types below: an answer of another shape is an error, not a page that
// shows undefined. Paths are relative, so the browser sends the request to
// the origin of the page with the Basic credentials it already holds; the
// client never sets an Authorization header of its own.

export interface Header {
  name: string;
  value: string;
}

export interface Response {
  responder: string;
  status: number;
  headers: Header[];
  body: Uint8Array;
}

export interface CaptureWindow {
  id: number;
  startedAt: string;
  limit: number;
  captured: number;
}

export interface Group {
  id: number;
  position: number;
  pathPrefix: string;
  host: string;
  limit: number;
  response: Response;
  createdAt: string;
  running: boolean;
  // The open capture window, or null while the group is stopped.
  window: CaptureWindow | null;
  // The newest capture window while the group is stopped, so that it still
  // shows what it captured; null while it runs or if it never ran.
  lastWindow: CaptureWindow | null;
  // Why the last window ended: 'manual', 'limit', or null.
  lastStop: string | null;
  requests: number;
}

export interface Drop {
  reason: string;
  groupId: number | null;
  count: number;
  lastAt: string;
}

export interface Status {
  storage: { stored: number; pending: number | null; limit: number };
  drops: Drop[];
  // Requests that wait for the analysis the search and the filters use;
  // null when the server does not run it.
  index: { pending: number } | null;
}

// A captured request in a list. Values from the request are bytes; null
// means that Skopos could not read the value.
export interface RequestSummary {
  id: number;
  groupId: number;
  windowId: number;
  receivedAt: string;
  peerAddr: string;
  // The client as Skopos believed it: what a trusted proxy reported,
  // otherwise the peer; null when a trusted proxy reported none.
  clientAddr: string | null;
  // What a trusted proxy reported; null when the peer was not one, and every
  // forwarding header is data only.
  proxy: ProxyReport | null;
  method: Uint8Array | null;
  target: Uint8Array | null;
  proto: Uint8Array | null;
  path: Uint8Array | null;
  host: Uint8Array | null;
  // The list cut one of the values above; the full request has them whole.
  shortened: boolean;
  headSize: number;
  bodySize: number;
  bodySizeExact: boolean;
  bodyStored: number;
  trailingSize: number;
  parseError: string;
  responseStatus: number;
  // The TLS connection the request arrived on; null for plain HTTP.
  tls: TLSInfo | null;
  // The analysis has run: findings and anomalies hold its codes, and the
  // search and the filters by code can find the request.
  analyzed: boolean;
  findings: string[];
  anomalies: string[];
  // The IDs of the tags of the stored codes, in the order of the server;
  // empty until the analysis reached the request.
  tags: string[];
}

// The TLS connection of a request. The names come from the server; the
// server name is bytes as the client sent them, null if it sent none. ja4 is
// the fingerprint of the ClientHello, which the server computed; null when
// the setting was off.
export interface TLSInfo {
  version: number;
  versionName: string;
  cipherSuite: number;
  cipherSuiteName: string;
  serverName: Uint8Array | null;
  ja4: string | null;
}

// What a trusted proxy reported. Every value is written by the server: the
// header is the configured field name, problem a code, proto http or https,
// and host was checked to be a host name or address with a port.
export interface ProxyReport {
  header: string;
  problem: string | null;
  proto: 'http' | 'https' | null;
  host: string | null;
}

// A code point of a TLS registry with the name the server knows for it,
// null for one it does not. grease marks the values that clients send at
// random (RFC 8701), which JA4 ignores.
export interface TLSCode {
  code: number;
  name: string | null;
  grease: boolean;
}

// What a request kept of its ClientHello beyond the fingerprint: the other
// forms of JA4 and the lists in the order of the client.
export interface ClientHello {
  ja4R: string;
  ja4O: string;
  ja4RO: string;
  cipherSuites: TLSCode[];
  extensions: TLSCode[];
  signatureSchemes: TLSCode[];
}

export interface RequestPage {
  requests: RequestSummary[];
  // The ID to pass as before for the next page, or null at the end.
  nextBefore: number | null;
}

// Offsets [start, end) into captured bytes.
export type Span = [number, number];

export interface Field {
  line: Span;
  name: Span;
  // null when the value is not a piece of the head; joined then holds a
  // folded value.
  value: Span | null;
  noColon: boolean;
  folded: boolean;
  joined: Uint8Array | null;
}

export interface Param {
  name: Span | null;
  value: Span | null;
  hasValue: boolean;
  rawName: Uint8Array | null;
  rawValue: Uint8Array | null;
  decodedName: Uint8Array | null;
  decodedValue: Uint8Array | null;
  valid: boolean;
}

export interface Chunk {
  sizeLine: Span;
  data: Span;
  extension: boolean;
  short: boolean;
}

export interface Anomaly {
  code: string;
  // 'head', 'body', or '' when the anomaly has no place in the bytes.
  in: string;
  ranges: Span[];
  count: number;
}

// A pattern the analysis recognized. range counts in the part named by in:
// 'head', 'body' (as stored), 'body_decoded' (decoded from the chunked
// framing), 'body_decompressed' (without its content codings), 'decoded' (the decoded bytes of the finding at parent), or ''
// with range null for a finding without a place. decoded holds what the
// bytes decode to, at most a limit; null when nothing was decoded or the
// server kept no more for this request.
export interface Finding {
  code: string;
  variant: string;
  in: string;
  range: Span | null;
  parent: number | null;
  decoded: Uint8Array | null;
  decodedSize: number;
  truncated: boolean;
}

// Why a request cannot be exported in a form. field is the index of a
// header field in parsed.fields when in is 'field', null otherwise.
export interface ExportRefusal {
  code: string;
  in: string;
  field: number | null;
}

// What the request exports to. The curl command is made by the server; it
// is null when refused says why. bodyFile names the body download the
// command reads its body from: 'body' or 'body_decoded'. Notes are codes of
// what an export leaves out or changes.
export interface RequestExport {
  curl: { command: Uint8Array | null; refused: ExportRefusal | null; notes: string[]; bodyFile: string | null };
  har: { refused: ExportRefusal | null; notes: string[] };
}

export interface CapturedRequest {
  request: RequestSummary;
  head: Uint8Array;
  trailing: Uint8Array;
  // The application protocols the client offered (ALPN), in its order;
  // null without TLS or without the extension.
  alpn: Uint8Array[] | null;
  // null when the fingerprint was not computed.
  clientHello: ClientHello | null;
  parsed: {
    complete: boolean;
    end: number;
    leadingEmptyLines: number;
    bareLF: boolean;
    fieldsDropped: number;
    method: Span | null;
    target: Span | null;
    proto: Span | null;
    fields: Field[];
    query: Param[];
    queryDropped: number;
    cookies: Param[];
    cookiesDropped: number;
  };
  body: {
    framing: string;
    chunks: Chunk[] | null;
    chunksDropped: number;
    decodedSize: number | null;
    decode: string | null;
    errorAt: number | null;
    trailerFields: Field[] | null;
    trailersDropped: number;
    // null without a body or a Content-Encoding.
    decompressed: Decompressed | null;
  };
  anomalies: Anomaly[];
  findings: Finding[];
  findingsDropped: number;
  export: RequestExport;
}

// The body without its content codings, as far as the server got. Codings,
// forms and the reason come from fixed lists of the server.
export interface Decompressed {
  // The codings that were undone, the outermost first; the last one may
  // have failed. form is 'zlib' or 'raw' for deflate.
  stages: { coding: string; form: string | null; in: number; out: number }[];
  // The number of stages whose output the download holds, and its size.
  undone: number;
  size: number;
  // The largest output to the compressed bytes it was made from.
  ratio: number | null;
  // Why this is not the whole body without any coding; null when it is.
  reason: string | null;
}

// The forms a body can be loaded in: as stored, decoded from its chunked
// framing, or without its content codings.
export type BodyMode = 'received' | 'decoded' | 'decompressed';

// The first bytes of a body and how many there are in all.
export interface BodyPart {
  bytes: Uint8Array;
  total: number;
}

export interface GroupSettings {
  pathPrefix: string;
  host: string;
  limit: number;
  response: Response;
}

// A change the store accepted. captureUpdated false means that the capture
// role in the process did not take it over: the change stays, and the log of
// the server says why.
export interface Changed<T = undefined> {
  value: T;
  captureUpdated: boolean;
}

export type ErrorKind = 'http' | 'network' | 'aborted' | 'invalid';

// message is a sentence to show. detail is the message of the server as it
// sent it, a fixed lowercase phrase such as "path prefix must start with /",
// for callers that put it into a sentence of their own.
export class ApiError extends Error {
  constructor(
    readonly kind: ErrorKind,
    message: string,
    readonly status = 0,
    readonly code = '',
    readonly detail = '',
  ) {
    super(message);
    this.name = 'ApiError';
  }
}

export function isAborted(err: unknown): boolean {
  return err instanceof ApiError && err.kind === 'aborted';
}

// What a status without a JSON answer means. Sign-in and the host check of
// the server answer in plain text; the sentences here are the UI's own.
function plainMessage(status: number): string {
  switch (status) {
    case 401:
      return 'Sign-in is required or failed. Reload the page to sign in again.';
    case 403:
      return 'The server refused the request: the host name or the origin of the page is not allowed.';
    case 502:
    case 503:
    case 504:
      return 'The server cannot be reached right now.';
    default:
      return `The server answered with status ${status}.`;
  }
}

async function call(method: string, path: string, signal?: AbortSignal, body?: unknown): Promise<unknown> {
  const init: RequestInit = {
    method,
    credentials: 'same-origin',
    headers: { Accept: 'application/json' },
    signal,
  };
  if (method !== 'GET') {
    // The server refuses a change without this type, which an HTML form
    // cannot send; an action without data sends an empty object.
    init.headers = { Accept: 'application/json', 'Content-Type': 'application/json' };
    init.body = JSON.stringify(body ?? {});
  }
  let res: globalThis.Response;
  try {
    res = await fetch(path, init);
  } catch (err) {
    if (signal?.aborted || (err instanceof DOMException && err.name === 'AbortError')) {
      throw new ApiError('aborted', 'The request was cancelled.');
    }
    throw new ApiError('network', 'The server cannot be reached. Check the connection.');
  }
  let data: unknown = undefined;
  if (/^application\/json\b/i.test(res.headers.get('Content-Type') ?? '')) {
    try {
      data = await res.json();
    } catch {
      // A broken error answer falls back to the meaning of its status.
      if (signal?.aborted) throw new ApiError('aborted', 'The request was cancelled.');
      if (res.ok) throw new ApiError('invalid', 'The server sent an answer that is not valid JSON.', res.status);
    }
  }
  if (!res.ok) {
    const e = errorOf(data);
    if (e) throw new ApiError('http', sentenceOf(e.code, e.message), res.status, e.code, e.message);
    throw new ApiError('http', plainMessage(res.status), res.status);
  }
  if (data === undefined) throw new ApiError('invalid', 'The server sent an answer that is not JSON.', res.status);
  return data;
}

// sentenceOf turns the phrase of the server into a sentence. An internal
// error says nothing useful in its phrase; the log of the server has the
// cause.
function sentenceOf(code: string, phrase: string): string {
  if (code === 'internal') return 'The server failed to handle the request. Its log says why.';
  if (code === 'not_found') return 'The server does not know this item. It may have been deleted.';
  const text = phrase.trim();
  if (text === '') return 'The server refused the request.';
  const first = text.charAt(0).toUpperCase() + text.slice(1);
  return /[.!?]$/.test(first) ? first : `${first}.`;
}

function errorOf(data: unknown): { code: string; message: string } | null {
  if (!isObject(data) || !isObject(data.error)) return null;
  const { code, message } = data.error;
  if (typeof code !== 'string' || typeof message !== 'string') return null;
  return { code, message };
}

// Reading answers. Each reader takes the value of one member and refuses
// anything of another type.

function isObject(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null && !Array.isArray(v);
}

function shape(): never {
  throw new ApiError('invalid', 'The server sent an answer of an unexpected shape.');
}

function obj(v: unknown): Record<string, unknown> {
  return isObject(v) ? v : shape();
}

function str(v: unknown): string {
  return typeof v === 'string' ? v : shape();
}

function int(v: unknown): number {
  return typeof v === 'number' && Number.isSafeInteger(v) ? v : shape();
}

function bool(v: unknown): boolean {
  return typeof v === 'boolean' ? v : shape();
}

function list<T>(v: unknown, item: (x: unknown) => T): T[] {
  return Array.isArray(v) ? v.map(item) : shape();
}

function nullable<T>(v: unknown, read: (x: unknown) => T): T | null {
  return v === null ? null : read(v);
}

// Base64 as the API writes it: the standard alphabet with padding.
export function fromBase64(s: string): Uint8Array {
  if (s.length % 4 !== 0 || !/^[A-Za-z0-9+/]*={0,2}$/.test(s)) shape();
  const bin = atob(s);
  const out = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

export function toBase64(bytes: Uint8Array): string {
  let bin = '';
  const step = 0x8000;
  for (let i = 0; i < bytes.length; i += step) {
    bin += String.fromCharCode(...bytes.subarray(i, i + step));
  }
  return btoa(bin);
}

function span(v: unknown): Span {
  if (!Array.isArray(v) || v.length !== 2) shape();
  const a = int(v[0]);
  const b = int(v[1]);
  if (a < 0 || b < a) shape();
  return [a, b];
}

function bytesOf(v: unknown): Uint8Array {
  return fromBase64(str(v));
}

function readSummary(v: unknown): RequestSummary {
  const o = obj(v);
  return {
    id: int(o.id),
    groupId: int(o.group_id),
    windowId: int(o.window_id),
    receivedAt: str(o.received_at),
    peerAddr: str(o.peer_addr),
    clientAddr: nullable(o.client_addr, addrOf),
    proxy: nullable(o.proxy, readProxy),
    method: nullable(o.method, bytesOf),
    target: nullable(o.target, bytesOf),
    proto: nullable(o.proto, bytesOf),
    path: nullable(o.path, bytesOf),
    host: nullable(o.host, bytesOf),
    shortened: bool(o.shortened),
    headSize: int(o.head_size),
    bodySize: int(o.body_size),
    bodySizeExact: bool(o.body_size_exact),
    bodyStored: int(o.body_stored),
    trailingSize: int(o.trailing_size),
    parseError: str(o.parse_error),
    responseStatus: int(o.response_status),
    tls: nullable(o.tls, readTLS),
    analyzed: bool(o.analyzed),
    findings: list(o.findings, str),
    anomalies: list(o.anomalies, str),
    tags: list(o.tags, str),
  };
}

// The forms the server writes; anything else is not from it. They are
// shown as text, and an address goes into the query of a filter link.
const addrForm = /^[0-9a-f.:]{2,39}$/;
const fieldNameForm = /^[a-z0-9!#$%&'*+.^_`|~-]{1,64}$/;
const proxyHostForm = /^[0-9A-Za-z._:[\]-]{1,259}$/;
const proxyProblems = ['missing', 'invalid', 'hidden', 'repeated', 'too_many', 'incomplete'];

function addrOf(v: unknown): string {
  const s = str(v);
  if (!addrForm.test(s)) shape();
  return s;
}

function readProxy(v: unknown): ProxyReport {
  const o = obj(v);
  const header = str(o.header);
  const problem = nullable(o.problem, str);
  const proto = nullable(o.proto, str);
  const host = nullable(o.host, str);
  if (!fieldNameForm.test(header) || (problem !== null && !proxyProblems.includes(problem)) ||
    (proto !== null && proto !== 'http' && proto !== 'https') || (host !== null && !proxyHostForm.test(host))) {
    shape();
  }
  return { header, problem, proto: proto as ProxyReport['proto'], host };
}

function readTLS(v: unknown): TLSInfo {
  const o = obj(v);
  return {
    version: int(o.version),
    versionName: str(o.version_name),
    cipherSuite: int(o.cipher_suite),
    cipherSuiteName: str(o.cipher_suite_name),
    serverName: nullable(o.server_name, bytesOf),
    ja4: nullable(o.ja4, ja4Of),
  };
}

// A fingerprint is computed by the server, never captured text, and has a
// fixed form; anything else is not one.
const ja4Form = /^[tqd][0-9a-z]{2}[di]\d{4}[0-9A-Za-z]{2}_[0-9a-f]{12}_[0-9a-f]{12}$/;

export function isJA4(s: string): boolean {
  return ja4Form.test(s);
}

function ja4Of(v: unknown): string {
  const s = str(v);
  if (!isJA4(s)) shape();
  return s;
}

function readTLSCode(v: unknown): TLSCode {
  const o = obj(v);
  const code = int(o.code);
  if (code > 0xffff) shape();
  return { code, name: nullable(o.name, str), grease: bool(o.grease) };
}

function readClientHello(v: unknown): ClientHello {
  const o = obj(v);
  return {
    ja4R: str(o.ja4_r),
    ja4O: str(o.ja4_o),
    ja4RO: str(o.ja4_ro),
    cipherSuites: list(o.cipher_suites, readTLSCode),
    extensions: list(o.extensions, readTLSCode),
    signatureSchemes: list(o.signature_schemes, readTLSCode),
  };
}

function readField(v: unknown): Field {
  const o = obj(v);
  return {
    line: span(o.line),
    name: span(o.name),
    value: nullable(o.value, span),
    noColon: bool(o.no_colon),
    folded: bool(o.folded),
    joined: nullable(o.joined, bytesOf),
  };
}

function readParam(v: unknown): Param {
  const o = obj(v);
  return {
    name: nullable(o.name, span),
    value: nullable(o.value, span),
    hasValue: bool(o.has_value),
    rawName: nullable(o.raw_name, bytesOf),
    rawValue: nullable(o.raw_value, bytesOf),
    decodedName: nullable(o.decoded_name, bytesOf),
    decodedValue: nullable(o.decoded_value, bytesOf),
    valid: bool(o.valid),
  };
}

function readCaptured(v: unknown): CapturedRequest {
  const o = obj(v);
  const p = obj(o.parsed);
  const b = obj(o.body);
  return {
    request: readSummary(o.request),
    head: bytesOf(o.head),
    trailing: bytesOf(o.trailing),
    alpn: nullable(o.alpn, (a) => list(a, bytesOf)),
    clientHello: nullable(o.client_hello, readClientHello),
    parsed: {
      complete: bool(p.complete),
      end: int(p.end),
      leadingEmptyLines: int(p.leading_empty_lines),
      bareLF: bool(p.bare_lf),
      fieldsDropped: int(p.fields_dropped),
      method: nullable(p.method, span),
      target: nullable(p.target, span),
      proto: nullable(p.proto, span),
      fields: list(p.fields, readField),
      query: list(p.query, readParam),
      queryDropped: int(p.query_dropped),
      cookies: list(p.cookies, readParam),
      cookiesDropped: int(p.cookies_dropped),
    },
    body: {
      framing: str(b.framing),
      chunks: nullable(b.chunks, (x) =>
        list(x, (c) => {
          const y = obj(c);
          return { sizeLine: span(y.size_line), data: span(y.data), extension: bool(y.extension), short: bool(y.short) };
        }),
      ),
      chunksDropped: int(b.chunks_dropped),
      decodedSize: nullable(b.decoded_size, int),
      decode: nullable(b.decode, str),
      errorAt: nullable(b.error_at, int),
      trailerFields: nullable(b.trailer_fields, (x) => list(x, readField)),
      trailersDropped: int(b.trailers_dropped),
      decompressed: nullable(b.decompressed, readDecompressed),
    },
    anomalies: list(o.anomalies, (a) => {
      const x = obj(a);
      return { code: str(x.code), in: x.in === undefined ? '' : str(x.in), ranges: list(x.ranges, span), count: int(x.count) };
    }),
    findings: list(o.findings, readFinding),
    findingsDropped: int(o.findings_dropped),
    export: readExport(o.export),
  };
}

function readDecompressed(v: unknown): Decompressed {
  const o = obj(v);
  const ratio = nullable(o.ratio, (x) => (typeof x === 'number' && Number.isFinite(x) && x >= 0 ? x : shape()));
  return {
    stages: list(o.stages, (s) => {
      const x = obj(s);
      return { coding: str(x.coding), form: nullable(x.form, str), in: int(x.in), out: int(x.out) };
    }),
    undone: int(o.undone),
    size: int(o.size),
    ratio,
    reason: nullable(o.reason, str),
  };
}

function readRefusal(v: unknown): ExportRefusal {
  const o = obj(v);
  return { code: str(o.code), in: str(o.in), field: nullable(o.field, int) };
}

function readExport(v: unknown): RequestExport {
  const o = obj(v);
  const c = obj(o.curl);
  const h = obj(o.har);
  return {
    curl: {
      command: nullable(c.command, bytesOf),
      refused: nullable(c.refused, readRefusal),
      notes: list(c.notes, str),
      bodyFile: nullable(c.body_file, str),
    },
    har: { refused: nullable(h.refused, readRefusal), notes: list(h.notes, str) },
  };
}

function readFinding(v: unknown): Finding {
  const x = obj(v);
  return {
    code: str(x.code),
    variant: x.variant === undefined ? '' : str(x.variant),
    in: x.in === undefined ? '' : str(x.in),
    range: nullable(x.range, span),
    parent: nullable(x.parent, int),
    decoded: nullable(x.decoded, bytesOf),
    decodedSize: int(x.decoded_size),
    truncated: bool(x.truncated),
  };
}

function readResponse(v: unknown): Response {
  const o = obj(v);
  return {
    responder: str(o.responder),
    status: int(o.status),
    headers: list(o.headers, (h) => {
      const x = obj(h);
      return { name: str(x.name), value: str(x.value) };
    }),
    body: fromBase64(str(o.body)),
  };
}

function readWindow(v: unknown): CaptureWindow {
  const o = obj(v);
  return { id: int(o.id), startedAt: str(o.started_at), limit: int(o.limit), captured: int(o.captured) };
}

export function readGroup(v: unknown): Group {
  const o = obj(v);
  return {
    id: int(o.id),
    position: int(o.position),
    pathPrefix: str(o.path_prefix),
    host: str(o.host),
    limit: int(o.limit),
    response: readResponse(o.response),
    createdAt: str(o.created_at),
    running: bool(o.running),
    window: nullable(o.window, readWindow),
    lastWindow: o.last_window === undefined ? null : nullable(o.last_window, readWindow),
    lastStop: nullable(o.last_stop, str),
    requests: int(o.requests),
  };
}

function readStatus(v: unknown): Status {
  const o = obj(v);
  const s = obj(o.storage);
  return {
    storage: { stored: int(s.stored), pending: nullable(s.pending, int), limit: int(s.limit) },
    drops: list(o.drops, (d) => {
      const x = obj(d);
      return { reason: str(x.reason), groupId: nullable(x.group_id, int), count: int(x.count), lastAt: str(x.last_at) };
    }),
    index: nullable(o.index, (v) => ({ pending: int(obj(v).pending) })),
  };
}

function settingsJSON(s: GroupSettings) {
  return {
    path_prefix: s.pathPrefix,
    host: s.host,
    limit: s.limit,
    response: {
      responder: s.response.responder,
      status: s.response.status,
      headers: s.response.headers.map((h) => ({ name: h.name, value: h.value })),
      body: toBase64(s.response.body),
    },
  };
}

function changedGroup(v: unknown): Changed<Group> {
  const o = obj(v);
  return { value: readGroup(o.group), captureUpdated: bool(o.capture_updated) };
}

function changed(v: unknown): Changed {
  return { value: undefined, captureUpdated: bool(obj(v).capture_updated) };
}

// IDs go into paths only as the numbers the API sent.
function groupPath(id: number, action = ''): string {
  if (!Number.isSafeInteger(id) || id < 1) throw new ApiError('invalid', 'This is not the ID of a group.');
  return `/api/groups/${id}${action}`;
}

export async function listGroups(signal?: AbortSignal): Promise<Group[]> {
  return list(obj(await call('GET', '/api/groups', signal)).groups, readGroup);
}

export async function getGroup(id: number, signal?: AbortSignal): Promise<Group> {
  return readGroup(await call('GET', groupPath(id), signal));
}

export async function createGroup(s: GroupSettings, signal?: AbortSignal): Promise<Changed<Group>> {
  return changedGroup(await call('POST', '/api/groups', signal, settingsJSON(s)));
}

export async function updateGroup(id: number, s: GroupSettings, signal?: AbortSignal): Promise<Changed<Group>> {
  return changedGroup(await call('PUT', groupPath(id), signal, settingsJSON(s)));
}

export async function deleteGroup(id: number, signal?: AbortSignal): Promise<Changed<number>> {
  return deleted(await call('DELETE', groupPath(id), signal));
}

// Deleting captured requests: a list of IDs is refused here when it is empty
// or longer than the API takes, so that a mistake never costs a round trip.
export const maxDeleteIDs = 1000;

function deleted(v: unknown): Changed<number> {
  const o = obj(v);
  return { value: int(o.deleted_requests), captureUpdated: bool(o.capture_updated) };
}

// The hint for a deletion that capturing did not take over: it may still
// count the bytes of what was deleted against the storage limit.
export const captureStaleDeleteNote = 'Deleted, but capturing did not take the change over, so it may still count the deleted bytes. The server log says why.';

// A request that is already gone is a 404 here; deleteRequests ignores it.
export async function deleteRequest(id: number, signal?: AbortSignal): Promise<Changed<number>> {
  return deleted(await call('DELETE', `/api/requests/${requestID(id)}`, signal));
}

export async function deleteRequests(ids: number[], signal?: AbortSignal): Promise<Changed<number>> {
  if (ids.length === 0 || ids.length > maxDeleteIDs) throw new ApiError('invalid', `Delete between 1 and ${maxDeleteIDs.toLocaleString('en-US')} requests at a time.`);
  return deleted(await call('POST', '/api/requests/delete', signal, { ids: ids.map(requestID) }));
}

// Empties a group: its requests go, the group with its settings, place,
// capture windows and counts stays.
export async function emptyGroup(id: number, signal?: AbortSignal): Promise<Changed<number>> {
  return deleted(await call('DELETE', groupPath(id, '/requests'), signal));
}

export async function reorderGroups(ids: number[], signal?: AbortSignal): Promise<Changed> {
  return changed(await call('PUT', '/api/groups/order', signal, { ids }));
}

export async function startGroup(id: number, signal?: AbortSignal): Promise<Changed<Group>> {
  return changedGroup(await call('POST', groupPath(id, '/start'), signal));
}

export async function stopGroup(id: number, signal?: AbortSignal): Promise<Changed<Group>> {
  return changedGroup(await call('POST', groupPath(id, '/stop'), signal));
}

export async function startAll(signal?: AbortSignal): Promise<Changed> {
  return changed(await call('POST', '/api/groups/start-all', signal));
}

export async function stopAll(signal?: AbortSignal): Promise<Changed> {
  return changed(await call('POST', '/api/groups/stop-all', signal));
}

// IDs go into paths and queries only as the numbers the API sent.
function requestID(id: number): number {
  if (!Number.isSafeInteger(id) || id < 1) throw new ApiError('invalid', 'This is not the ID of a captured request.');
  return id;
}

// The conditions a list of requests can be filtered by, as the API takes
// them. The server checks every value; the search runs there, never here.
export interface RequestFilter {
  group?: number | null;
  // A search term: text that the head or the first 64 KiB of the body
  // contains, A to Z in either case.
  q?: string;
  method?: string;
  // Times in RFC 3339; since is included, until is not.
  since?: string;
  until?: string;
  bodyMin?: number | null;
  bodyMax?: number | null;
  finding?: string;
  anomaly?: string;
  // IDs of tags, each once; a request must carry all of them.
  tags?: string[];
  // A JA4 fingerprint, exactly.
  ja4?: string;
  // The address of the client, as Skopos believed it.
  client?: string;
}

export interface RequestQuery extends RequestFilter {
  before?: number | null;
  after?: number | null;
  limit?: number;
}

export async function listRequests(q: RequestQuery = {}, signal?: AbortSignal): Promise<RequestPage> {
  const params = new URLSearchParams();
  if (q.group != null) params.set('group', String(requestID(q.group)));
  if (q.before != null) params.set('before', String(requestID(q.before)));
  if (q.after != null) params.set('after', String(requestID(q.after)));
  if (q.limit != null) params.set('limit', String(requestID(q.limit)));
  for (const [name, value] of [
    ['q', q.q],
    ['method', q.method],
    ['since', q.since],
    ['until', q.until],
    ['finding', q.finding],
    ['anomaly', q.anomaly],
    ['ja4', q.ja4],
    ['client', q.client],
  ] as const) {
    if (value) params.set(name, value);
  }
  if (q.tags?.length) params.set('tag', q.tags.join(','));
  if (q.bodyMin != null) params.set('body_min', String(q.bodyMin));
  if (q.bodyMax != null) params.set('body_max', String(q.bodyMax));
  const query = params.toString();
  const o = obj(await call('GET', `/api/requests${query ? `?${query}` : ''}`, signal));
  return { requests: list(o.requests, readSummary), nextBefore: nullable(o.next_before, int) };
}

export interface Match {
  in: 'head' | 'body' | 'body_decoded' | 'body_decompressed';
  range: Span;
}

export interface Matches {
  // At most 200 places; count says how many there are.
  matches: Match[];
  count: number;
}

// getMatches asks the server where a search term occurs in a request, so
// that the views mark it without searching captured bytes themselves.
export async function getMatches(id: number, q: string, signal?: AbortSignal): Promise<Matches> {
  const o = obj(await call('GET', `/api/requests/${requestID(id)}/matches?${new URLSearchParams({ q }).toString()}`, signal));
  return {
    matches: list(o.matches, (m) => {
      const x = obj(m);
      const part = str(x.in);
      if (part !== 'head' && part !== 'body' && part !== 'body_decoded' && part !== 'body_decompressed') shape();
      return { in: part, range: span(x.range) };
    }),
    count: int(o.count),
  };
}

export async function getRequest(id: number, signal?: AbortSignal): Promise<CapturedRequest> {
  return readCaptured(await call('GET', `/api/requests/${requestID(id)}`, signal));
}

// The path of the body in one of its forms. The server sends it as a download
// with a name of its own.
export function bodyPath(id: number, mode: BodyMode): string {
  return `/api/requests/${requestID(id)}/body${mode === 'received' ? '' : `/${mode}`}`;
}

// The paths of the downloads of a whole request: every byte as it arrived,
// and a HAR file. The server names the files.
export function rawPath(id: number): string {
  return `/api/requests/${requestID(id)}/raw`;
}

export function harPath(id: number): string {
  return `/api/requests/${requestID(id)}/har`;
}

// getBody reads at most max bytes from the start of a body, with a range, so
// that a large body is never loaded whole. Reading stops at max bytes even
// if the server sends more.
export async function getBody(id: number, mode: BodyMode, max: number, signal?: AbortSignal): Promise<BodyPart> {
  if (!Number.isSafeInteger(max) || max < 1) throw new ApiError('invalid', 'The preview size is not valid.');
  let res: globalThis.Response;
  try {
    res = await fetch(bodyPath(id, mode), {
      method: 'GET',
      credentials: 'same-origin',
      headers: { Accept: 'application/octet-stream', Range: `bytes=0-${max - 1}` },
      signal,
    });
  } catch (err) {
    if (signal?.aborted || (err instanceof DOMException && err.name === 'AbortError')) {
      throw new ApiError('aborted', 'The request was cancelled.');
    }
    throw new ApiError('network', 'The server cannot be reached. Check the connection.');
  }
  // A range of an empty body cannot be satisfied; the server says so with
  // the size 0, which is an empty body, not an error.
  if (res.status === 416 && /^bytes \*\/0$/.test(res.headers.get('Content-Range') ?? '')) {
    return { bytes: new Uint8Array(), total: 0 };
  }
  if (res.status !== 200 && res.status !== 206) {
    let data: unknown;
    if (/^application\/json\b/i.test(res.headers.get('Content-Type') ?? '')) {
      data = await res.json().catch(() => undefined);
    }
    const e = errorOf(data);
    if (e) throw new ApiError('http', sentenceOf(e.code, e.message), res.status, e.code, e.message);
    throw new ApiError('http', plainMessage(res.status), res.status);
  }
  const bytes = await readAtMost(res, max, signal);
  let total = bytes.length;
  if (res.status === 206) {
    const m = /^bytes \d+-\d+\/(\d+)$/.exec(res.headers.get('Content-Range') ?? '');
    if (!m?.[1]) throw new ApiError('invalid', 'The server sent a part of the body without its size.');
    total = Number(m[1]);
    if (!Number.isSafeInteger(total) || total < bytes.length) shape();
  } else {
    const length = Number(res.headers.get('Content-Length') ?? NaN);
    if (Number.isSafeInteger(length) && length >= bytes.length) total = length;
  }
  return { bytes, total };
}

async function readAtMost(res: globalThis.Response, max: number, signal?: AbortSignal): Promise<Uint8Array> {
  const out = new Uint8Array(max);
  let n = 0;
  try {
    const reader = res.body?.getReader();
    if (!reader) {
      const all = new Uint8Array(await res.arrayBuffer());
      return all.slice(0, max);
    }
    while (n < max) {
      const { done, value } = await reader.read();
      if (done) break;
      const take = Math.min(value.length, max - n);
      out.set(value.subarray(0, take), n);
      n += take;
    }
    if (n >= max) await reader.cancel().catch(() => undefined);
  } catch {
    if (signal?.aborted) throw new ApiError('aborted', 'The request was cancelled.');
    throw new ApiError('network', 'The body could not be read completely.');
  }
  return out.slice(0, n);
}

export async function getStatus(signal?: AbortSignal): Promise<Status> {
  return readStatus(await call('GET', '/api/status', signal));
}

// The hint for a change the capture role did not take over.
export const captureStaleNote = 'Saved, but capturing did not take the change over. The server log says why; the next change of a group tries again.';

// The settings of the instance.
export interface Settings {
  // Compute and keep the JA4 fingerprint of each ClientHello.
  ja4: boolean;
  // The trusted proxies of each role, from the environment of the server;
  // shown only. capture is null without the capture role in the process.
  trustedProxies: { capture: ProxyTrust | null; ui: ProxyTrust | null };
}

// The proxies a role believes: address ranges and the header that reports
// the client. No ranges means that no forwarding header is believed.
export interface ProxyTrust {
  ranges: string[];
  header: string;
  // The fields besides the header believed for scheme and host.
  fields: string[];
}

const schemeHostFields = ['x-forwarded-proto', 'x-forwarded-host'];

const rangeForm = /^[0-9a-f.:]{2,39}\/\d{1,3}$/;

function readTrust(v: unknown): ProxyTrust {
  const o = obj(v);
  const ranges = list(o.ranges, str);
  const header = str(o.header);
  const fields = list(o.fields, str);
  if (!ranges.every((r) => rangeForm.test(r)) || !fieldNameForm.test(header) || !fields.every((f) => schemeHostFields.includes(f))) shape();
  return { ranges, header, fields };
}

function readSettings(v: unknown): Settings {
  const o = obj(v);
  const t = obj(o.trusted_proxies);
  return {
    ja4: bool(o.ja4),
    trustedProxies: { capture: nullable(t.capture, readTrust), ui: nullable(t.ui, readTrust) },
  };
}

export async function getSettings(signal?: AbortSignal): Promise<Settings> {
  return readSettings(await call('GET', '/api/settings', signal));
}

// updateSettings sends every setting: the server refuses a change that
// leaves one out.
export async function updateSettings(s: Settings, signal?: AbortSignal): Promise<Changed<Settings>> {
  const o = obj(await call('PUT', '/api/settings', signal, { ja4: s.ja4 }));
  return { value: readSettings(o.settings), captureUpdated: bool(o.capture_updated) };
}
