// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { flushPromises, mount } from '@vue/test-utils';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { createMemoryHistory, type Router } from 'vue-router';
import App from '../App.vue';
import { createAppRouter } from '../router';
import { status } from '../stores/status';
import { apiDetail, apiGroup, apiStatus, apiSummary, fakeApi, json, type Call } from '../testing/api';
import { fakeEvents } from '../testing/events';

const enc = new TextEncoder();
const b64 = (b: Uint8Array) => btoa(String.fromCharCode(...b));

// A server that records the lists asked for and answers them from a fixed
// list, whatever the filter: if the page filtered by itself, a request
// that does not contain the term would vanish.
function server(state: { requests: ReturnType<typeof apiSummary>[]; pending?: number; matches?: unknown; refuse?: boolean; detail?: Record<string, unknown> }) {
  const lists: URLSearchParams[] = [];
  const calls: Call[] = [];
  fakeApi((c) => {
    calls.push(c);
    const url = new URL(c.url, 'http://ui.test');
    if (url.pathname === '/api/groups') return json(200, { groups: [apiGroup({ id: 1, path_prefix: '/hooks' })] });
    if (url.pathname === '/api/status') return json(200, apiStatus([], { pending: state.pending ?? 0 }));
    if (url.pathname === '/api/requests') {
      lists.push(url.searchParams);
      if (state.refuse && url.searchParams.has('q')) {
        return json(400, { error: { code: 'invalid', message: 'the search term must have at least 3 characters' } });
      }
      const after = url.searchParams.get('after');
      const list = after === null ? [...state.requests].reverse() : [];
      return json(200, { requests: list, next_before: null });
    }
    if (/^\/api\/requests\/\d+\/matches$/.test(url.pathname)) return json(200, state.matches ?? { matches: [], count: 0 });
    const m = /^\/api\/requests\/(\d+)$/.exec(url.pathname);
    if (m) return json(200, apiDetail('GET /?q=union+select HTTP/1.1\r\nHost: a\r\n\r\n', { request: { id: Number(m[1]), ...state.detail } }));
    return json(404, { error: { code: 'not_found', message: 'not found' } });
  });
  return { lists, calls };
}

let router: Router;

async function open(path: string) {
  router = createAppRouter(createMemoryHistory());
  await router.push(path);
  const w = mount(App, { global: { plugins: [router] }, attachTo: document.body });
  await flushPromises();
  return w;
}

beforeEach(() => {
  Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'visible' });
});

afterEach(() => {
  document.body.replaceChildren();
  status.value = null;
});

describe('search and filters', () => {
  it('sends the term to the server as typed and shows what the server found, without filtering itself', async () => {
    const term = '(a+)+$ .* [x';
    const { lists } = server({ requests: [apiSummary({ id: 1, target: b64(enc.encode('/nothing-like-it')) })] });
    const w = await open('/');
    await w.find('input[name="q"]').setValue(term);
    await w.find('form.filters').trigger('submit');
    await flushPromises();
    expect(router.currentRoute.value.query.q).toBe(term);
    expect(lists.at(-1)?.get('q')).toBe(term);
    // The server's answer stands, even where the term does not occur.
    expect(w.findAll('.slip__target').map((s) => s.text())).toEqual(['/nothing-like-it']);
  });

  it('puts every filter into the address and the list request, and keeps the group', async () => {
    const { lists } = server({ requests: [] });
    const w = await open('/?group=1');
    await w.find('.filters__toggle').trigger('click');
    await w.find('input[name="method"]').setValue('POST');
    // An empty time field shows no date of its own, which Safari would
    // put there in grey as if it filtered the list.
    expect(w.find('input[name="since"]').classes()).toContain('input--empty');
    await w.find('input[name="since"]').setValue('2026-12-13T10:00');
    expect(w.find('input[name="since"]').classes()).not.toContain('input--empty');
    expect(w.find('input[name="until"]').classes()).toContain('input--empty');
    await w.find('input[name="until"]').setValue('2026-12-13T11:30:15');
    await w.find('input[name="body_min"]').setValue('10');
    await w.find('input[name="body_max"]').setValue('0');
    await w.find('select[name="finding"]').setValue('sql_injection');
    await w.find('select[name="anomaly"]').setValue('bare_lf');
    await w.find('form.filters').trigger('submit');
    await flushPromises();
    expect(router.currentRoute.value.query).toEqual({
      group: '1',
      method: 'POST',
      since: '2026-12-13T10:00:00Z',
      until: '2026-12-13T11:30:15Z',
      body_min: '10',
      body_max: '0',
      finding: 'sql_injection',
      anomaly: 'bare_lf',
    });
    const last = lists.at(-1);
    expect(Object.fromEntries(last?.entries() ?? [])).toEqual({
      group: '1',
      limit: '100',
      method: 'POST',
      since: '2026-12-13T10:00:00Z',
      until: '2026-12-13T11:30:15Z',
      body_min: '10',
      body_max: '0',
      finding: 'sql_injection',
      anomaly: 'bare_lf',
    });
    const bar = w.find('.desk__filterbar').text();
    expect(bar).toContain('method “POST”');
    expect(bar).toContain('finding: SQL injection marker');
    expect(bar).toContain('anomaly: Bare line feed');
    expect(w.find('.slips__empty').text()).toContain('No requests match the filter.');

    // Clearing keeps the group.
    await w.findAll('.desk__clear').find((b) => b.text() === 'Clear filters')?.trigger('click');
    await flushPromises();
    expect(router.currentRoute.value.query).toEqual({ group: '1' });
  });

  it('refuses a short term or a size that is not whole bytes before asking the server', async () => {
    const { lists } = server({ requests: [] });
    const w = await open('/');
    const before = lists.length;
    await w.find('input[name="q"]').setValue('ab');
    await w.find('form.filters').trigger('submit');
    await w.find('input[name="q"]').setValue('abc');
    await w.find('.filters__toggle').trigger('click');
    await w.find('input[name="body_min"]').setValue('1.5');
    await w.find('form.filters').trigger('submit');
    await flushPromises();
    expect(lists.length).toBe(before);
    expect(router.currentRoute.value.query).toEqual({});
    expect(w.find('[role="alert"]').text()).toContain('whole bytes');
  });

  it('refuses a term longer than 256 bytes before asking the server', async () => {
    const { lists } = server({ requests: [] });
    const w = await open('/');
    const before = lists.length;
    await w.find('input[name="q"]').setValue('é'.repeat(129));
    await w.find('form.filters').trigger('submit');
    await flushPromises();
    expect(lists.length).toBe(before);
    expect(w.find('#filters-search-hint').text()).toBe('The term is longer than 256 bytes.');
  });

  it('reads a time with an offset from a link as UTC and keeps it when the search changes', async () => {
    const { lists } = server({ requests: [] });
    const w = await open('/?since=2026-01-01T10:00:00.250%2B02:00&q=foo');
    expect(w.find('.desk__filterbar').text()).toContain('from 2026-01-01 08:00:00.250 UTC');
    expect(lists.at(-1)?.get('since')).toBe('2026-01-01T08:00:00.250Z');
    await w.find('input[name="q"]').setValue('bar');
    await w.find('form.filters').trigger('submit');
    await flushPromises();
    expect(router.currentRoute.value.query).toMatchObject({ q: 'bar', since: '2026-01-01T08:00:00.250Z' });
  });

  it('shows the refusal of the server as the error of the list', async () => {
    server({ requests: [], refuse: true });
    const w = await open('/?q=%E2%80%AEab');
    expect(w.find('.desk__error').text()).toContain('The search term must have at least 3 characters.');
  });

  it('shows the term of a link through the byte text, so that it hides no characters', async () => {
    server({ requests: [] });
    const w = await open(`/?q=${encodeURIComponent('ab\u202ecd')}`);
    const bar = w.find('.desk__filterbar');
    expect(bar.find('.bytes__mark').exists()).toBe(true);
    expect(bar.text()).not.toContain('\u202e');
  });

  it('says how many requests wait for the analysis while a search is active', async () => {
    server({ requests: [], pending: 3 });
    const w = await open('/?q=union');
    expect(w.find('.desk__note').text()).toContain('3 requests wait for the analysis');
    expect(w.find('.slips__empty').text()).toContain('still wait for the analysis');
    const plain = await open('/?method=GET');
    expect(plain.find('.desk__note').exists()).toBe(false);
  });

  it('marks a slip by the codes of the analysis and reads them again once the analysis ran', async () => {
    const events = fakeEvents();
    const state = { requests: [apiSummary({ id: 1, analyzed: false })] };
    const { lists } = server(state);
    const w = await open('/');
    events.current().open();
    await flushPromises();
    const labels = () => w.findAll('.slip .tag-plaque').map((m) => m.text());
    expect(labels()).toEqual([]);
    state.requests = [apiSummary({ id: 1, analyzed: true, findings: ['sql_injection'], anomalies: ['bare_lf'], tags: ['injection', 'malformed'] })];
    const asked = lists.length;
    events.current().send('["requests"]');
    await flushPromises();
    // The part the list holds was read again, because it waited for the
    // analysis.
    expect(lists.slice(asked).some((q) => q.get('before') === '2')).toBe(true);
    expect(labels()).toEqual(['Injection', 'Malformed']);
  });

  it('switches a tag from the bar at once, keeps the search of the address and clears the tags with Clear', async () => {
    const { lists } = server({ requests: [apiSummary({ id: 1 })] });
    const w = await open('/?group=1&q=union');
    const button = (name: string) => w.findAll('.tag-switch').find((b) => b.text() === name);
    const pressed = () => w.findAll('.tag-switch').filter((b) => b.attributes('aria-pressed') === 'true').map((b) => b.text());
    expect(w.findAll('.tag-switch')).toHaveLength(13);
    expect(pressed()).toEqual([]);
    // A term typed but not applied stays out of the filter.
    await w.find('input[name="q"]').setValue('select');
    await button('Scanner')?.trigger('click');
    await flushPromises();
    expect(router.currentRoute.value.query).toEqual({ group: '1', q: 'union', tag: 'scanner' });
    expect(lists.at(-1)?.get('tag')).toBe('scanner');
    expect(lists.at(-1)?.get('q')).toBe('union');
    expect(pressed()).toEqual(['Scanner']);
    await button('Injection')?.trigger('click');
    await flushPromises();
    expect(router.currentRoute.value.query.tag).toBe('injection,scanner');
    expect(pressed()).toEqual(['Injection', 'Scanner']);
    expect(w.text()).toContain('tagged Injection and Scanner');
    await button('Scanner')?.trigger('click');
    await flushPromises();
    expect(router.currentRoute.value.query.tag).toBe('injection');
    // Apply keeps the tags and takes the term.
    await w.find('form.filters').trigger('submit');
    await flushPromises();
    expect(router.currentRoute.value.query).toEqual({ group: '1', q: 'select', tag: 'injection' });
    // Clear empties a term typed but not applied too.
    await w.find('input[name="q"]').setValue('typed');
    await w.findAll('button').find((b) => b.text() === 'Clear')?.trigger('click');
    await flushPromises();
    expect(router.currentRoute.value.query).toEqual({ group: '1' });
    expect(pressed()).toEqual([]);
    expect((w.find('input[name="q"]').element as HTMLInputElement).value).toBe('');
    // Also when nothing was applied, so that the address does not change.
    await w.find('input[name="q"]').setValue('typed');
    await w.findAll('button').find((b) => b.text() === 'Clear')?.trigger('click');
    await flushPromises();
    expect((w.find('input[name="q"]').element as HTMLInputElement).value).toBe('');
    // So does clearing the filter from the bar above the list.
    await router.push('/?group=1&tag=scanner');
    await flushPromises();
    await w.find('input[name="q"]').setValue('typed');
    await w.findAll('button').find((b) => b.text() === 'Clear filters')?.trigger('click');
    await flushPromises();
    expect(router.currentRoute.value.query.tag).toBeUndefined();
    expect((w.find('input[name="q"]').element as HTMLInputElement).value).toBe('');
    // A link with a tag presses its switch.
    await router.push('/?tag=weak_tls');
    await flushPromises();
    expect(pressed()).toEqual(['Weak TLS']);
  });

  it('shows at most three tags on a slip and names the rest', async () => {
    server({ requests: [apiSummary({ id: 1, tags: ['injection', 'scanner', 'hidden_text', 'encoded', 'future_tag'] })] });
    const w = await open('/');
    const plaques = w.findAll('.slip .tag-plaque');
    expect(plaques.map((p) => p.text())).toEqual(['Injection', 'Scanner', 'Hidden text']);
    expect(plaques[0]?.classes()).toContain('tag-color--injection');
    const more = w.find('.slip__more');
    expect(more.text()).toContain('+2');
    expect(more.attributes('title')).toBe('Injection, Scanner, Hidden text, Encoded, future_tag');
    expect(more.find('.visually-hidden').text()).toBe(', also Encoded, future_tag');
  });

  it('links each tag of the detail to the list with that tag', async () => {
    server({ requests: [apiSummary({ id: 5 })], detail: { tags: ['weak_tls', 'future_tag'] } });
    const w = await open('/requests/5');
    const links = w.findAll('.detail__tag');
    expect(links.map((l) => l.text())).toEqual(['Weak TLS', 'future_tag']);
    expect(links[1]?.classes()).toContain('tag-color--unknown');
    await links[0]?.trigger('click');
    await flushPromises();
    expect(router.currentRoute.value.path).toBe('/requests/5');
    expect(router.currentRoute.value.query).toEqual({ tag: 'weak_tls' });
  });

  it('counts new requests and loads older ones with the filter', async () => {
    const events = fakeEvents();
    const { lists } = server({ requests: [apiSummary({ id: 4 })] });
    await open('/?q=union&finding=xss');
    events.current().open();
    await flushPromises();
    const asked = lists.length;
    events.current().send('["requests"]');
    await flushPromises();
    const after = lists.slice(asked).filter((q) => q.has('after'));
    expect(after.length).toBeGreaterThan(0);
    for (const q of after) {
      expect(q.get('q')).toBe('union');
      expect(q.get('finding')).toBe('xss');
    }
  });

  it('frames the places the server found in the detail', async () => {
    server({
      requests: [apiSummary({ id: 1 })],
      matches: { matches: [{ in: 'head', range: [8, 13] }], count: 1 },
    });
    const w = await open('/requests/1?q=union');
    await flushPromises();
    const framed = w.findAll('.galley mark.byte-match');
    expect(framed.map((m) => m.text())).toEqual(['union']);
    expect(w.find('.detail__meta').text()).toContain('1 place, framed.');
  });
});
