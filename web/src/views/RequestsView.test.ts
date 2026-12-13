// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { flushPromises, mount } from '@vue/test-utils';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { createMemoryHistory, type Router } from 'vue-router';
import App from '../App.vue';
import { createAppRouter } from '../router';
import { status } from '../stores/status';
import { apiDetail, apiGroup, apiStatus, apiSummary, bytesAnswer, fakeApi, json, type Answer, type Call } from '../testing/api';
import { fakeEvents, FakeEventSource } from '../testing/events';

const cp = (...xs: number[]) => String.fromCodePoint(...xs);
const markup = '<img src=x onerror=alert(1)>';
const enc = new TextEncoder();
const b64 = (b: Uint8Array) => btoa(String.fromCharCode(...b));

type Summary = ReturnType<typeof apiSummary>;
type Handler = (c: Call) => Answer | Promise<Answer> | undefined;

// A server with requests in memory, newest last in the array. It answers
// lists with the filter and bounds of the API.
function server(state: { requests: Summary[]; details?: Record<number, unknown>; special?: Handler }) {
  return fakeApi((c) => {
    const own = state.special?.(c);
    if (own) return own;
    const url = new URL(c.url, 'http://ui.test');
    if (url.pathname === '/api/groups') return json(200, { groups: [apiGroup({ id: 1, path_prefix: '/hooks' }), apiGroup({ id: 2, path_prefix: '/', running: false, window: null })] });
    if (url.pathname === '/api/status') return json(200, apiStatus([{ reason: 'malformed', group_id: null, count: 4, last_at: '2026-12-12T14:00:00.000000Z' }]));
    if (url.pathname === '/api/requests') {
      const q = url.searchParams;
      const limit = Number(q.get('limit') ?? 100);
      const group = q.get('group');
      const before = q.get('before');
      const after = q.get('after');
      const list = [...state.requests]
        .reverse()
        .filter((r) => (group === null || r.group_id === Number(group)) && (before === null || r.id < Number(before)) && (after === null || r.id > Number(after)));
      const page = list.slice(0, limit);
      return json(200, { requests: page, next_before: page.length === limit ? (page.at(-1)?.id ?? null) : null });
    }
    const m = /^\/api\/requests\/(\d+)$/.exec(url.pathname);
    if (m) {
      const d = state.details?.[Number(m[1])];
      return d ? json(200, d) : json(404, { error: { code: 'not_found', message: 'not found' } });
    }
    return json(500, { error: { code: 'internal', message: 'internal error' } });
  });
}

function summaries(n: number, group = 1, from = 1) {
  return Array.from({ length: n }, (_, i) => apiSummary({ id: from + i, group_id: group, target: b64(enc.encode(`/hooks/${from + i}`)) }));
}

let router: Router;

async function open(path: string) {
  router = createAppRouter(createMemoryHistory());
  await router.push(path);
  const w = mount(App, { global: { plugins: [router] }, attachTo: document.body });
  await flushPromises();
  return w;
}

function slipTexts(w: ReturnType<typeof mount>) {
  return w.findAll('.slip .slip__target').map((s) => s.text());
}

function key(k: string) {
  window.dispatchEvent(new KeyboardEvent('keydown', { key: k }));
}

beforeEach(() => {
  Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'visible' });
});

afterEach(() => {
  document.body.replaceChildren();
  status.value = null;
});

describe('RequestsView', () => {
  it('lists the requests newest first, with group names and the count of what was not recorded', async () => {
    server({ requests: [...summaries(2), apiSummary({ id: 3, group_id: 2, target: b64(enc.encode('/other')) })] });
    const w = await open('/');
    expect(slipTexts(w)).toEqual(['/other', '/hooks/2', '/hooks/1']);
    expect(w.findAll('.slip__group').map((g) => g.text())).toEqual(['/ (catch-all)', '/hooks', '/hooks']);
    expect(w.find('.band__total').text()).toBe('4');
    expect(w.find('.desk__hint').text()).toContain('Select a request');
  });

  it('shows hostile targets as text and keeps invisible characters visible', async () => {
    const targets = [
      enc.encode(`/${markup}`),
      enc.encode(`/a${cp(0x202e)}gpj.exe`),
      enc.encode('javascript:alert(1)'),
      new Uint8Array([0x2f, 0x00, 0x61]),
      new Uint8Array([0x2f, 0xff, 0xc0, 0xaf]),
      enc.encode(`/${'x'.repeat(5000)}`),
    ];
    server({ requests: targets.map((t, i) => apiSummary({ id: i + 1, target: b64(t) })) });
    const w = await open('/');
    expect(w.find('img').exists()).toBe(false);
    expect(w.findAll('a').every((a) => !(a.attributes('href') ?? '').startsWith('javascript'))).toBe(true);
    expect(w.text()).toContain(markup);
    expect(w.text()).toContain('RLO');
    expect(w.text()).toContain('NUL');
    expect(w.text()).toContain('\\xFF');
    expect(w.text()).toContain('more');
    expect(w.text()).not.toContain(cp(0x202e));
  });

  it('holds new requests behind a button until asked, then shows them under fresh ink', async () => {
    const events = fakeEvents();
    const state = { requests: summaries(2) };
    const { calls } = server(state);
    const w = await open('/');
    events.current().open();
    await flushPromises();
    state.requests.push(...summaries(2, 1, 3));
    events.current().send('["requests"]');
    await flushPromises();
    expect(calls.some((c) => c.url === '/api/requests?after=2&limit=100')).toBe(true);
    expect(slipTexts(w)).toEqual(['/hooks/2', '/hooks/1']);
    const button = w.find('.slips__waiting');
    expect(button.text()).toBe('2 new requests');
    await button.trigger('click');
    expect(slipTexts(w)).toEqual(['/hooks/4', '/hooks/3', '/hooks/2', '/hooks/1']);
    expect(w.findAll('.slip--fresh')).toHaveLength(2);
    expect(w.find('.slips__waiting').exists()).toBe(false);
  });

  it('says when more arrived than were counted and starts the list again at the top', async () => {
    const events = fakeEvents();
    const state = { requests: summaries(1) };
    server(state);
    const w = await open('/');
    state.requests.push(...summaries(150, 1, 2));
    events.current().send('["requests"]');
    await flushPromises();
    expect(w.find('.slips__waiting').text()).toBe('100+ new requests');
    await w.find('.slips__waiting').trigger('click');
    await flushPromises();
    expect(slipTexts(w)[0]).toBe('/hooks/151');
    expect(w.findAll('.slip')).toHaveLength(100);
  });

  it('drops the list after "100+" when the filter changed before it arrived', async () => {
    const events = fakeEvents();
    const state = { requests: summaries(1) };
    const held: (() => void)[] = [];
    let wantHold = false;
    server({
      get requests() {
        return state.requests;
      },
      special: (c) => {
        if (wantHold && c.url === '/api/requests?limit=100') {
          return new Promise((resolve) => {
            held.push(() => resolve(json(200, { requests: [...state.requests].reverse().slice(0, 100), next_before: 100 })));
          });
        }
        return undefined;
      },
    });
    const w = await open('/');
    state.requests.push(...summaries(150, 2, 2));
    events.current().send('["requests"]');
    await flushPromises();
    wantHold = true;
    await w.find('.slips__waiting').trigger('click');
    await flushPromises();
    await w.findAll('.band .tile')[0]?.trigger('click');
    await flushPromises();
    held[0]?.();
    await flushPromises();
    expect(router.currentRoute.value.fullPath).toBe('/?group=1');
    expect(slipTexts(w)).toEqual(['/hooks/1']);
  });

  it('shows requests at once in an empty list, where nothing can move', async () => {
    const events = fakeEvents();
    const state = { requests: [] as Summary[] };
    server(state);
    const w = await open('/');
    expect(w.find('.slips__empty').text()).toContain('No requests captured yet');
    state.requests.push(...summaries(1));
    events.current().send('["requests"]');
    await flushPromises();
    expect(slipTexts(w)).toEqual(['/hooks/1']);
    expect(w.findAll('.slip--fresh')).toHaveLength(1);
  });

  it('drops requests a deleted group took with it, without adding new ones', async () => {
    const events = fakeEvents();
    const state = { requests: [...summaries(2), apiSummary({ id: 3, group_id: 2 })] };
    server(state);
    const w = await open('/');
    state.requests = state.requests.filter((r) => r.group_id !== 2);
    state.requests.push(...summaries(1, 1, 4));
    events.current().send('["groups","requests","status"]');
    await flushPromises();
    expect(slipTexts(w)).toEqual(['/hooks/2', '/hooks/1']);
    expect(w.find('.slips__waiting').text()).toBe('1 new request');
  });

  it('starts and stops a group from its tile in the band, and says so', async () => {
    const stoppedHooks = apiGroup({ id: 1, path_prefix: '/hooks', running: false, window: null, last_stop: 'manual', last_window: { id: 7, started_at: '2026-12-12T13:58:02.114207Z', stopped_at: '2026-12-12T14:00:00.000000Z', stop_reason: 'manual', limit: 25, captured: 3 } });
    let stopped = false;
    const { calls } = server({
      requests: [],
      special: (c) => {
        if (c.method === 'POST' && c.url === '/api/groups/1/stop') {
          stopped = true;
          return json(200, { group: stoppedHooks, capture_updated: false });
        }
        if (c.method === 'POST' && c.url === '/api/groups/2/start') return json(404, { error: { code: 'not_found', message: 'not found' } });
        if (c.url === '/api/groups' && stopped) return json(200, { groups: [stoppedHooks, apiGroup({ id: 2, path_prefix: '/', running: false, window: null })] });
        return undefined;
      },
    });
    const w = await open('/');
    const buttons = w.findAll('.band__run');
    expect(buttons.map((b) => b.attributes('aria-label'))).toEqual(['Stop /hooks', 'Start /']);
    await buttons[0]?.trigger('click');
    await flushPromises();
    expect(calls.some((c) => c.method === 'POST' && c.url === '/api/groups/1/stop' && c.headers['content-type'] === 'application/json')).toBe(true);
    expect(w.findAll('.band .tile')[0]?.text()).toContain('3/25');
    expect(w.findAll('.band .tile')[0]?.text()).toContain('Stopped');
    expect(w.find('.desk__note').text()).toContain('capturing did not take the change over');
    expect(w.findAll('[role="status"]').map((s) => s.text()).join(' ')).toContain('/hooks stopped.');
    // The filter stays as it was.
    expect(router.currentRoute.value.fullPath).toBe('/');
    await w.findAll('.band__run')[1]?.trigger('click');
    await flushPromises();
    expect(w.find('.desk__error').text()).toBe('The group no longer exists.');
  });

  it('shows the limit reached on a tile with the count of its last window', async () => {
    server({
      requests: [],
      special: (c) =>
        c.url === '/api/groups'
          ? json(200, { groups: [apiGroup({ id: 1, running: false, window: null, last_stop: 'limit', last_window: { id: 7, started_at: '2026-12-12T13:58:02.114207Z', stopped_at: '2026-12-12T14:00:00.000000Z', stop_reason: 'limit', limit: 25, captured: 25 } })] })
          : undefined,
    });
    const w = await open('/');
    const tile = w.find('.band .tile');
    expect(tile.text()).toContain('25/25');
    expect(tile.text()).toContain('Limit reached');
    expect(tile.attributes('aria-label')).toContain('25 of 25 captured in the last window');
  });

  it('puts the first step with J from the bare list into the history', async () => {
    server({ requests: summaries(2), details: { 2: apiDetail('GET / HTTP/1.1\r\n\r\n') } });
    await open('/');
    const push = vi.spyOn(router, 'push');
    key('j');
    await flushPromises();
    expect(push).toHaveBeenCalledTimes(1);
    router.back();
    await flushPromises();
    expect(router.currentRoute.value.fullPath).toBe('/');
  });

  it('puts a clicked request into the history and replaces it when stepping with J and K', async () => {
    server({ requests: summaries(3), details: { 1: apiDetail('GET /hooks/1 HTTP/1.1\r\n\r\n'), 2: apiDetail('GET /hooks/2 HTTP/1.1\r\n\r\n'), 3: apiDetail('GET /hooks/3 HTTP/1.1\r\n\r\n') } });
    const w = await open('/');
    const push = vi.spyOn(router, 'push');
    const replace = vi.spyOn(router, 'replace');
    await w.findAll('.slip')[0]?.trigger('click');
    await flushPromises();
    expect(router.currentRoute.value.fullPath).toBe('/requests/3');
    expect(push).toHaveBeenCalledTimes(1);
    key('j');
    await flushPromises();
    expect(router.currentRoute.value.fullPath).toBe('/requests/2');
    expect(replace).toHaveBeenCalledTimes(1);
    expect(w.find('.slip[aria-current="true"] .slip__target').text()).toBe('/hooks/2');
    key('k');
    await flushPromises();
    expect(router.currentRoute.value.fullPath).toBe('/requests/3');
    router.back();
    await flushPromises();
    expect(router.currentRoute.value.fullPath).toBe('/');
  });

  it('loads older requests at the end of the list, also when J goes past the last', async () => {
    const { calls } = server({ requests: summaries(150) });
    const w = await open('/');
    expect(w.findAll('.slip')).toHaveLength(100);
    await router.replace('/requests/51');
    await flushPromises();
    key('j');
    await flushPromises();
    expect(calls.some((c) => c.url === '/api/requests?before=51&limit=100')).toBe(true);
    expect(w.findAll('.slip')).toHaveLength(150);
    expect(router.currentRoute.value.fullPath).toBe('/requests/50');
    expect(w.find('.slips__end').text()).toBe('No older requests.');
  });

  it('filters by the group of a tile, with the filter in the address', async () => {
    const { calls } = server({ requests: [...summaries(2), apiSummary({ id: 3, group_id: 2 })] });
    const w = await open('/');
    await w.findAll('.band .tile')[0]?.trigger('click');
    await flushPromises();
    expect(router.currentRoute.value.fullPath).toBe('/?group=1');
    expect(calls.at(-1)?.url).toBe('/api/requests?group=1&limit=100');
    expect(slipTexts(w)).toEqual(['/hooks/2', '/hooks/1']);
    expect(w.find('.desk__filterbar').text()).toContain('Showing /hooks only.');
    await w.find('.desk__clear').trigger('click');
    await flushPromises();
    expect(router.currentRoute.value.fullPath).toBe('/');
    expect(w.find('.desk__filterbar').exists()).toBe(false);
  });

  it('keeps the filter in sight while a request is open', async () => {
    server({ requests: summaries(1), details: { 1: apiDetail('GET /hooks/1 HTTP/1.1\r\n\r\n') } });
    const w = await open('/requests/1?group=1');
    expect(w.find('.desk__filterbar').text()).toContain('Showing /hooks only.');
  });

  it('says why an empty list may stay empty', async () => {
    server({
      requests: [],
      special: (c) => (c.url === '/api/groups' ? json(200, { groups: [apiGroup({ id: 1, running: false, window: null })] }) : undefined),
    });
    const w = await open('/');
    expect(w.find('.slips__empty').text()).toBe('No requests captured yet. No group is running, so nothing is recorded; start one on the Groups page.');
    expect(w.find('.desk__hint').text()).not.toContain('press');
    await router.push('/?group=1');
    await flushPromises();
    expect(w.find('.slips__empty').text()).toContain('The group is stopped');
  });

  it('marks where the day changes, in UTC', async () => {
    server({
      requests: [
        apiSummary({ id: 1, received_at: '2026-12-11T23:59:59.000000Z' }),
        apiSummary({ id: 2, received_at: '2026-12-12T00:00:01.000000Z' }),
        apiSummary({ id: 3, received_at: '2026-12-12T10:00:00.000000Z' }),
      ],
    });
    const w = await open('/');
    expect(w.findAll('.slips__day').map((d) => d.text())).toEqual(['2026-12-12 UTC', '2026-12-11 UTC']);
  });

  it('moves the focus to the newest arrival when they are taken in, and announces arrivals and steps without captured bytes', async () => {
    const events = fakeEvents();
    const state = { requests: [apiSummary({ id: 1, target: b64(enc.encode(`/${markup}`)) })], details: { 1: apiDetail('GET / HTTP/1.1\r\n\r\n'), 2: apiDetail('GET / HTTP/1.1\r\n\r\n') } };
    server(state);
    const w = await open('/');
    state.requests.push(apiSummary({ id: 2, target: b64(enc.encode(`/${markup}`)) }));
    events.current().send('["requests"]');
    await flushPromises();
    const status = () => w.findAll('[role="status"]').map((s) => s.text()).join(' ');
    expect(status()).toContain('1 new request waiting above the list.');
    await w.find('.slips__waiting').trigger('click');
    await flushPromises();
    expect(document.activeElement?.getAttribute('href')).toBe('/requests/2');
    key('J');
    await flushPromises();
    expect(router.currentRoute.value.fullPath).toBe('/requests/2');
    expect(status()).toContain('Request 2, 14:06:58.208 UTC, /hooks.');
    expect(status()).not.toContain(markup);
  });

  it('pauses the band while a group is started, so that an answer from before cannot land after it', async () => {
    let release = () => {};
    let groupsCalls = 0;
    server({
      requests: [],
      special: (c) => {
        if (c.method === 'POST' && c.url === '/api/groups/2/start') {
          return new Promise((resolve) => {
            release = () => resolve(json(200, { group: apiGroup({ id: 2, path_prefix: '/' }), capture_updated: true }));
          });
        }
        if (c.url === '/api/groups') groupsCalls++;
        return undefined;
      },
    });
    const events = fakeEvents();
    const w = await open('/');
    await w.findAll('.band__run')[1]?.trigger('click');
    const before = groupsCalls;
    events.current().send('["groups"]');
    await flushPromises();
    expect(groupsCalls).toBe(before);
    release();
    await flushPromises();
    expect(groupsCalls).toBe(before + 1);
  });

  it('keeps the filter in the link of a slip, for a request opened in a new tab', async () => {
    server({ requests: summaries(1) });
    const w = await open('/?group=1');
    expect(w.find('.slip').attributes('href')).toBe('/requests/1?group=1');
  });

  it('does not show taken requests twice when a load from before lands after them', async () => {
    const events = fakeEvents();
    const state = { requests: summaries(2) };
    const held: (() => void)[] = [];
    server({
      get requests() {
        return state.requests;
      },
      special: (c) => {
        // The second count above 2 waits until the test lets it answer.
        if (c.url === '/api/requests?after=2&limit=100' && state.requests.length === 4) {
          return new Promise((resolve) => {
            held.push(() => resolve(json(200, { requests: [...state.requests].reverse().filter((r) => r.id > 2), next_before: null })));
          });
        }
        return undefined;
      },
    });
    const w = await open('/');
    state.requests.push(...summaries(1, 1, 3));
    events.current().send('["requests"]');
    await flushPromises();
    expect(w.find('.slips__waiting').text()).toBe('1 new request');
    state.requests.push(...summaries(1, 1, 4));
    events.current().send('["requests"]');
    await flushPromises();
    expect(held).toHaveLength(1);
    // Request 3 is taken in while the count from before it is on its way.
    await w.find('.slips__waiting').trigger('click');
    held[0]?.();
    await flushPromises();
    const ids = w.findAll('.slip').map((x) => x.attributes('href'));
    expect(new Set(ids).size).toBe(ids.length);
    expect(ids).toEqual(['/requests/3', '/requests/2', '/requests/1']);
    expect(w.find('.slips__waiting').text()).toBe('1 new request');
  });

  it('keeps requests beyond the part a check of the groups covers', async () => {
    const events = fakeEvents();
    const state = { requests: summaries(1100) };
    server(state);
    const w = await open('/');
    for (let i = 0; i < 10; i++) {
      await w.find('.slips__end .button').trigger('click');
      await flushPromises();
    }
    expect(w.findAll('.slip')).toHaveLength(1100);
    events.current().send('["groups"]');
    await flushPromises();
    expect(w.findAll('.slip')).toHaveLength(1100);
  });

  it('loads older requests from the button without changing the request that is open', async () => {
    server({ requests: summaries(150), details: { 120: apiDetail('GET / HTTP/1.1\r\n\r\n') } });
    const w = await open('/requests/120');
    await w.find('.slips__end .button').trigger('click');
    await flushPromises();
    expect(w.findAll('.slip')).toHaveLength(150);
    expect(router.currentRoute.value.fullPath).toBe('/requests/120');
  });

  it.each(['1 OR 1=1', '0x10', '1e3', ' 5', '05', '9007199254740993'])('ignores the filter %j in the address, which is not an ID', async (g) => {
    const { calls } = server({ requests: summaries(1) });
    await open(`/?group=${encodeURIComponent(g)}`);
    expect(calls.filter((c) => c.url.startsWith('/api/requests'))[0]?.url).toBe('/api/requests?limit=100');
  });
});

describe('RequestsView detail', () => {
  const hostileHead = new Uint8Array([
    ...enc.encode(`GET /${markup} HTTP/1.1\r\n`),
    ...enc.encode(`Referer: javascript:alert(1)\r\n`),
    ...enc.encode(`X-Name: a${cp(0x202e)}b${cp(0x200b)}c\r\n`),
    ...enc.encode('X-Raw: '),
    0x00,
    0xff,
    0xfe,
    0x1b,
    ...enc.encode('[31m\r\n'),
    ...enc.encode(`X-Long: ${'A'.repeat(3000)}\n`),
    ...enc.encode('\r\n'),
  ]);

  it('shows every captured value as text, with markers, and the anomalies beside their lines', async () => {
    server({
      requests: summaries(1),
      details: { 1: apiDetail(hostileHead, { anomalies: [{ code: 'bare_lf', in: 'head', ranges: [[hostileHead.length - 3, hostileHead.length - 2]], count: 1 }] }) },
    });
    const w = await open('/requests/1');
    expect(w.find('img').exists()).toBe(false);
    expect(w.findAll('a').every((a) => !(a.attributes('href') ?? '').startsWith('javascript'))).toBe(true);
    expect(w.find('.detail__title').text()).toContain(markup);
    const galley = w.find('.galley');
    expect(galley.text()).toContain('javascript:alert(1)');
    for (const m of ['RLO', 'ZWSP', 'NUL', '\\xFF', '\\xFE', 'ESC']) expect(galley.text()).toContain(m);
    expect(galley.text()).not.toContain(cp(0x202e));
    expect(galley.text()).toContain('more');
    expect(w.findAll('.galley__ending--bare')).toHaveLength(1);
    expect(w.find('.galley__note').text()).toContain('Bare line feed.');
    // No captured value reaches an attribute that a browser would follow.
    for (const el of w.findAll('*')) {
      for (const attr of ['href', 'src', 'style']) expect(el.attributes(attr) ?? '').not.toContain('javascript');
    }
  });

  it('shows findings beside their lines with decoded bytes as text, never as markup or a link', async () => {
    const head = 'GET / HTTP/1.1\r\nX-Data: PHNjcmlwdD4=\r\nUser-Agent: sqlmap\r\n\r\n';
    const decoded = enc.encode(`${markup} http://evil.example/`);
    server({
      requests: summaries(1),
      details: {
        1: apiDetail(head, {
          findings: [
            { code: 'base64', variant: 'text', in: 'head', range: [24, 36], parent: null, decoded: b64(decoded), decoded_size: decoded.length, truncated: false },
            { code: 'xss', in: 'decoded', range: [0, 4], parent: 0, decoded: null, decoded_size: 0, truncated: false },
            { code: 'scanner_user_agent', variant: 'sqlmap', in: 'head', range: [50, 56], parent: null, decoded: null, decoded_size: 0, truncated: false },
          ],
        }),
      },
    });
    const w = await open('/requests/1');
    const rows = w.findAll('.galley__row');
    expect(rows[1]?.find('.galley__hit').text()).toBe('PHNjcmlwdD4=');
    expect(rows[1]?.find('.note-decoded').text()).toBe(`${markup} http://evil.example/`);
    expect(rows[1]?.findAll('.galley__note')[1]?.classes()).toContain('galley__note--inner');
    expect(rows[2]?.find('.galley__hit--alarm').text()).toBe('sqlmap');
    expect(rows[2]?.find('.galley__note').text()).toContain('The User-Agent names sqlmap.');
    expect(w.find('img').exists()).toBe(false);
    expect(w.findAll('a').every((a) => !(a.attributes('href') ?? '').includes('evil'))).toBe(true);
  });

  it('shows the decoded path when escapes hide what it holds, and notes it beside the request line', async () => {
    const head = 'GET /hook/%E2%80%AEgpj.exe?a=1 HTTP/1.1\r\nHost: a\r\n\r\n';
    const path = new Uint8Array([...enc.encode('/hook/'), 0xe2, 0x80, 0xae, ...enc.encode('gpj.exe')]);
    server({ requests: summaries(1), details: { 1: apiDetail(head, { request: { path: b64(path) } }) } });
    const w = await open('/requests/1');
    const meta = w.find('.detail__meta').text();
    expect(meta).toContain('Path, decoded');
    expect(meta).toContain('RLO');
    expect(meta).not.toContain(cp(0x202e));
    expect(w.find('.galley__note').text()).toContain('Hidden in the escapes.');
    expect(w.find('.galley__hit').text()).toBe('/hook/%E2%80%AEgpj.exe?a=1');
  });

  it('leaves the decoded path out when it is the path of the target', async () => {
    server({ requests: summaries(1), details: { 1: apiDetail('GET /x?a=%41 HTTP/1.1\r\n\r\n') } });
    const w = await open('/requests/1');
    expect(w.find('.detail__meta').text()).not.toContain('Path, decoded');
  });

  it('copies the head with escapes when it holds invisible characters', async () => {
    const writeText = vi.fn(async () => {});
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } });
    server({ requests: summaries(1), details: { 1: apiDetail(hostileHead) } });
    const w = await open('/requests/1');
    await w.findAll('.detail__actions .button')[0]?.trigger('click');
    await flushPromises();
    const copied = String(writeText.mock.calls[0]?.at(0) ?? '');
    expect(copied).toContain('\\u{0}');
    expect(copied).toContain('\\xff');
    expect(copied).toContain('\\u{202E}');
    expect(copied).not.toContain(cp(0x202e));
    expect(w.find('.detail__copied').text()).toContain('with escapes');
  });

  it('loads only the first 64 KiB of a body, with a range, and says how much more there is', async () => {
    const head = 'POST /hooks/1 HTTP/1.1\r\nContent-Length: 200000\r\n\r\n';
    const { calls } = server({
      requests: summaries(1),
      details: { 1: apiDetail(head, { request: { body_size: 200000, body_stored: 200000 } }) },
      special: (c) => (c.url === '/api/requests/1/body' ? bytesAnswer(206, new Uint8Array(65536).fill(0x41), { 'Content-Range': 'bytes 0-65535/200000' }) : undefined),
    });
    const w = await open('/requests/1');
    const body = calls.find((c) => c.url === '/api/requests/1/body');
    expect(body?.headers.range).toBe('bytes=0-65535');
    await w.findAll('[role="tab"]')[3]?.trigger('click');
    expect(w.find('.detail__more').text()).toBe('Showing the first 64.0 KiB of 195 KiB. Download the body for the rest.');
    // The notice stands above the body, not after 64 KiB of it.
    expect(w.find('.detail__more + .detail__body').exists()).toBe(true);
    expect(w.find('a[href="/api/requests/1/body"]').text()).toContain('Download body');
    expect(w.find('.detail__actions').text()).toContain('Copy first 64.0 KiB');
  });

  it('switches a chunked body between the bytes as received and the decoded data', async () => {
    const head = 'POST /hooks/1 HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n';
    const { calls } = server({
      requests: summaries(1),
      details: {
        1: apiDetail(head, {
          request: { body_size: 13, body_stored: 13 },
          body: { framing: 'chunked', chunks: [], decoded_size: 3, decode: 'complete', trailer_fields: [] },
        }),
      },
      special: (c) => {
        if (c.url === '/api/requests/1/body') return bytesAnswer(206, enc.encode('3\r\n<b>\r\n0\r\n\r\n'), { 'Content-Range': 'bytes 0-12/13' });
        if (c.url === '/api/requests/1/body/decoded') return bytesAnswer(206, enc.encode('<b>'), { 'Content-Range': 'bytes 0-2/3' });
        return undefined;
      },
    });
    const w = await open('/requests/1');
    await w.findAll('[role="tab"]')[3]?.trigger('click');
    expect(w.find('.detail__body').text()).toContain('CR');
    const [received, decoded] = w.findAll('.detail__mode');
    expect(received?.attributes('aria-pressed')).toBe('true');
    await decoded?.trigger('click');
    await flushPromises();
    expect(calls.find((c) => c.url === '/api/requests/1/body/decoded')?.headers.range).toBe('bytes=0-65535');
    expect(w.find('.detail__body').text()).toBe('<b>');
    expect(w.find('b').exists()).toBe(false);
    expect(w.text()).toContain('Decoded from the chunked framing');
    expect(w.find('a[href="/api/requests/1/body/decoded"]').exists()).toBe(true);
  });

  it('shows an empty decoded body as empty, without asking for it', async () => {
    const { calls } = server({
      requests: summaries(1),
      details: { 1: apiDetail('POST / HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n', { request: { body_size: 5, body_stored: 5 }, body: { framing: 'chunked', chunks: [], decoded_size: 0, decode: 'complete', trailer_fields: [] } }) },
      special: (c) => (c.url === '/api/requests/1/body' ? bytesAnswer(206, enc.encode('0\r\n\r\n'), { 'Content-Range': 'bytes 0-4/5' }) : undefined),
    });
    const w = await open('/requests/1');
    await w.findAll('[role="tab"]')[3]?.trigger('click');
    await w.findAll('.detail__mode')[1]?.trigger('click');
    await flushPromises();
    expect(calls.some((c) => c.url.endsWith('/body/decoded'))).toBe(false);
    expect(w.find('.detail__body').text()).toBe('The decoded body is empty.');
  });

  it('says when a request no longer exists and leads back to the list', async () => {
    server({ requests: summaries(1) });
    const w = await open('/requests/1?group=1');
    expect(w.find('.pane__error').text()).toBe('This request no longer exists. Its group may have been deleted.');
    expect(w.find('.pane__state').text()).not.toContain('Try again');
    await w.find('.pane__back').trigger('click');
    await flushPromises();
    expect(router.currentRoute.value.fullPath).toBe('/?group=1');
  });

  it('offers to try again when loading failed for another reason', async () => {
    let fail = true;
    const { calls } = server({
      requests: summaries(1),
      details: { 1: apiDetail('GET / HTTP/1.1\r\n\r\n') },
      special: (c) => (c.url === '/api/requests/1' && fail ? json(500, { error: { code: 'internal', message: 'internal error' } }) : undefined),
    });
    const w = await open('/requests/1');
    expect(w.find('.pane__error').text()).toContain('Its log says why.');
    fail = false;
    await w.find('.pane__state .button').trigger('click');
    await flushPromises();
    expect(calls.filter((c) => c.url === '/api/requests/1')).toHaveLength(2);
    expect(w.find('.detail').exists()).toBe(true);
  });

  it('copies the body as the view shows it, decoded or as received, and says which', async () => {
    const writeText = vi.fn(async () => {});
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } });
    server({
      requests: summaries(1),
      details: { 1: apiDetail('POST / HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n', { request: { body_size: 13, body_stored: 13 }, body: { framing: 'chunked', chunks: [], decoded_size: 3, decode: 'complete', trailer_fields: [] } }) },
      special: (c) => {
        if (c.url === '/api/requests/1/body') return bytesAnswer(206, enc.encode('3\r\nabc\r\n0\r\n\r\n'), { 'Content-Range': 'bytes 0-12/13' });
        if (c.url === '/api/requests/1/body/decoded') return bytesAnswer(206, enc.encode('abc'), { 'Content-Range': 'bytes 0-2/3' });
        return undefined;
      },
    });
    const w = await open('/requests/1');
    const bodyButton = () => w.findAll('.detail__actions .button')[1];
    expect(bodyButton()?.text()).toBe('Copy body as received');
    await w.findAll('[role="tab"]')[3]?.trigger('click');
    await w.findAll('.detail__mode')[1]?.trigger('click');
    await flushPromises();
    expect(bodyButton()?.text()).toBe('Copy decoded body');
    await bodyButton()?.trigger('click');
    await flushPromises();
    expect(writeText.mock.calls.at(-1)?.at(0)).toBe('abc');
    expect(w.find('.detail__copied').text()).toBe('Copied the decoded body, 3 B.');
  });

  it('copies the focused line of the galley with C', async () => {
    const writeText = vi.fn(async () => {});
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } });
    server({ requests: summaries(1), details: { 1: apiDetail('GET / HTTP/1.1\r\nHost: a\r\n\r\n') } });
    const w = await open('/requests/1');
    await w.findAll('.galley__row')[1]?.trigger('keydown', { key: 'c' });
    await flushPromises();
    expect(writeText.mock.calls.at(-1)?.at(0)).toBe('Host: a');
    expect(w.find('.detail__copied').text()).toContain('line 2');
  });

  it('shows what was readable of a malformed request, and not read for the rest', async () => {
    server({ requests: summaries(1), details: { 1: apiDetail(new Uint8Array([0x47, 0x00, 0xff, 0x0a])) } });
    const w = await open('/requests/1');
    expect(w.find('.detail__title').text()).toBe('Malformed request');
    expect(w.find('[role="tab"][aria-selected="true"]').text()).toBe('Raw');
    expect(w.find('.detail__raw').text()).toContain('NUL');
  });

  it('opens no second stream for the detail', async () => {
    fakeEvents();
    server({ requests: summaries(1), details: { 1: apiDetail('GET / HTTP/1.1\r\n\r\n') } });
    await open('/requests/1');
    expect(FakeEventSource.open()).toHaveLength(1);
  });
});
