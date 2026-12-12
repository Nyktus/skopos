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
  type?: string;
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
    return new Response(a.body ?? null, { status: a.status, headers: a.type ? { 'Content-Type': a.type } : {} });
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
    requests: 3,
    ...over,
  };
}

export function apiStatus(drops: unknown[] = []) {
  return { storage: { stored: 2048, pending: 0, limit: 1024 ** 3 }, drops };
}
