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
  const o = obj(await call('DELETE', groupPath(id), signal));
  return { value: int(o.deleted_requests), captureUpdated: bool(o.capture_updated) };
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

export async function getStatus(signal?: AbortSignal): Promise<Status> {
  return readStatus(await call('GET', '/api/status', signal));
}

// The hint for a change the capture role did not take over.
export const captureStaleNote = 'Saved, but capturing did not take the change over. The server log says why; the next change of a group tries again.';
