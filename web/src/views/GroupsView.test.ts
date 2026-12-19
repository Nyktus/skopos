// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { flushPromises, mount } from '@vue/test-utils';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { createMemoryHistory } from 'vue-router';
import { captureStaleDeleteNote, captureStaleNote } from '../api/client';
import { createAppRouter } from '../router';
import { status } from '../stores/status';
import { apiGroup, apiStatus, fakeApi, json, text, type Answer, type Call } from '../testing/api';
import { fakeEvents } from '../testing/events';
import GroupsView from './GroupsView.vue';

const cp = (...xs: number[]) => String.fromCodePoint(...xs);
const markup = '<img src=x onerror=alert(1)>';

type Handler = (c: Call) => Answer | Promise<Answer> | undefined;

// A server with groups in memory; a test can answer a call differently.
function server(groups: ReturnType<typeof apiGroup>[], drops: unknown[] = [], special: Handler = () => undefined) {
  return fakeApi((c) => {
    const own = special(c);
    if (own) return own;
    if (c.method === 'GET' && c.url === '/api/groups') return json(200, { groups });
    if (c.method === 'GET' && c.url === '/api/status') return json(200, apiStatus(drops));
    return json(500, { error: { code: 'internal', message: 'internal error' } });
  });
}

async function view() {
  const router = createAppRouter(createMemoryHistory());
  await router.push('/groups');
  const w = mount(GroupsView, { global: { plugins: [router] }, attachTo: document.body });
  await flushPromises();
  return w;
}

afterEach(() => {
  document.body.replaceChildren();
  status.value = null;
});

describe('GroupsView', () => {
  it('loads again when the stream says that groups or counts changed, and not on a timer while live', async () => {
    vi.useFakeTimers();
    try {
      const events = fakeEvents();
      const { calls } = server([apiGroup()]);
      await view();
      events.current().open();
      await vi.advanceTimersByTimeAsync(0);
      const before = calls.filter((c) => c.url === '/api/groups').length;
      await vi.advanceTimersByTimeAsync(30000);
      expect(calls.filter((c) => c.url === '/api/groups')).toHaveLength(before);
      events.current().send('["status"]');
      await vi.advanceTimersByTimeAsync(0);
      expect(calls.filter((c) => c.url === '/api/groups')).toHaveLength(before + 1);
    } finally {
      vi.useRealTimers();
    }
  });

  it('shows hostile prefixes, hosts and counts as text', async () => {
    const long = `/${'x'.repeat(5000)}`;
    server(
      [
        apiGroup({ id: 1, path_prefix: `/${markup}`, host: `${markup}.example.net` }),
        apiGroup({ id: 2, path_prefix: `/a${cp(0x202e)}b${cp(0x200b)}`, host: '' }),
        apiGroup({ id: 3, path_prefix: long }),
      ],
      [{ reason: `${markup}`, group_id: 1, count: 2, last_at: '2026-12-12T14:00:00.000000Z' }],
    );
    const w = await view();
    expect(w.find('img').exists()).toBe(false);
    expect(w.text()).toContain(markup);
    expect(w.text()).toContain(long);
    expect(w.find('.dropped').text()).toContain(`/${markup} on ${markup}.example.net`);
  });

  it('explains the catch-all and shows counts without a group', async () => {
    server([apiGroup({ id: 1, path_prefix: '/', host: '' })], [{ reason: 'malformed', group_id: null, count: 5, last_at: '2026-12-12T14:00:00.000000Z' }]);
    const w = await view();
    expect(w.find('.tile').text()).toContain('catch-all');
    expect(w.find('.sheet__lede').text()).toContain('catches every request');
    expect(w.find('.dropped').text()).toMatch(/5\s*malformed/);
    expect(w.find('.dropped').text()).toContain('net/http rejected the request, and the parser of Skopos failed on it');
  });

  it('says there are no groups yet', async () => {
    server([]);
    const w = await view();
    expect(w.text()).toContain('There are no groups yet');
    expect(w.find('.groups__empty a').text()).toBe('Create the first group');
  });

  it('saves a new order with every ID and keeps it', async () => {
    const groups = [apiGroup({ id: 1, path_prefix: '/a' }), apiGroup({ id: 2, path_prefix: '/b' })];
    const { calls } = server(groups, [], (c) => {
      if (c.url === '/api/groups/order') {
        groups.reverse();
        return json(200, { capture_updated: true });
      }
      return undefined;
    });
    const w = await view();
    await w.find('button[aria-label="Move /a down"]').trigger('click');
    await flushPromises();
    const put = calls.find((c) => c.url === '/api/groups/order');
    expect(put?.method).toBe('PUT');
    expect(JSON.parse(put?.body ?? '')).toEqual({ ids: [2, 1] });
    expect(w.findAll('.tile__prefix').map((p) => p.text())).toEqual(['/b', '/a']);
  });

  it('reloads and says so when the groups changed before the order was saved', async () => {
    const groups = [apiGroup({ id: 1, path_prefix: '/a' }), apiGroup({ id: 2, path_prefix: '/b' })];
    const { calls } = server(groups, [], (c) => {
      if (c.url === '/api/groups/order') {
        // Someone added a group meanwhile.
        groups.push(apiGroup({ id: 3, path_prefix: '/c' }));
        return json(409, { error: { code: 'conflict', message: 'the order must name every group exactly once' } });
      }
      return undefined;
    });
    const w = await view();
    const loads = () => calls.filter((c) => c.method === 'GET' && c.url === '/api/groups').length;
    const before = loads();
    await w.find('button[aria-label="Move /a down"]').trigger('click');
    await flushPromises();
    expect(loads()).toBe(before + 1);
    expect(w.find('.notice--note').text()).toContain('The groups changed in the meantime');
    expect(w.findAll('.tile__prefix').map((p) => p.text())).toEqual(['/a', '/b', '/c']);
  });

  it('drops a load that left before a change, so that the old state does not come back', async () => {
    let groups = [apiGroup({ id: 1, path_prefix: '/a' }), apiGroup({ id: 2, path_prefix: '/b' })];
    let release = () => {};
    let hold = false;
    server(groups, [], (c) => {
      if (c.method === 'GET' && c.url === '/api/groups' && hold) {
        hold = false;
        const stale = json(200, { groups });
        return new Promise<Answer>((resolve) => {
          release = () => resolve(stale);
        });
      }
      if (c.method === 'GET' && c.url === '/api/groups') return json(200, { groups });
      if (c.url === '/api/groups/order') {
        groups = [groups[1], groups[0]] as typeof groups;
        return json(200, { capture_updated: true });
      }
      return undefined;
    });
    const w = await view();
    // A load leaves when the tab shows again, and its answer is held back.
    hold = true;
    document.dispatchEvent(new Event('visibilitychange'));
    await flushPromises();
    await w.find('button[aria-label="Move /a down"]').trigger('click');
    await flushPromises();
    release();
    await flushPromises();
    expect(w.findAll('.tile__prefix').map((p) => p.text())).toEqual(['/b', '/a']);
  });

  it('drops a load that left before a stop, so that the group does not show as running again', async () => {
    let groups = [apiGroup({ id: 1, path_prefix: '/a' })];
    let release = () => {};
    let hold = false;
    server(groups, [], (c) => {
      if (c.method === 'GET' && c.url === '/api/groups' && hold) {
        hold = false;
        const stale = json(200, { groups });
        return new Promise<Answer>((resolve) => {
          release = () => resolve(stale);
        });
      }
      if (c.method === 'GET' && c.url === '/api/groups') return json(200, { groups });
      if (c.url === '/api/groups/1/stop') {
        groups = [apiGroup({ id: 1, path_prefix: '/a', running: false, window: null, last_stop: 'manual' })];
        return json(200, { group: groups[0], capture_updated: true });
      }
      return undefined;
    });
    const w = await view();
    hold = true;
    document.dispatchEvent(new Event('visibilitychange'));
    await flushPromises();
    await w.find('button[aria-label="Stop /a"]').trigger('click');
    await flushPromises();
    release();
    await flushPromises();
    expect(w.find('.tile').classes()).toContain('tile--stopped');
  });

  it('shows a change that capturing did not take over as saved, with a note', async () => {
    server([apiGroup({ id: 1, path_prefix: '/a' })], [], (c) =>
      c.url === '/api/groups/1/stop' ? json(200, { group: apiGroup({ id: 1, path_prefix: '/a', running: false, window: null, last_stop: 'manual' }), capture_updated: false }) : undefined,
    );
    const w = await view();
    await w.find('button[aria-label="Stop /a"]').trigger('click');
    await flushPromises();
    expect(w.find('.notice--note').text()).toContain(captureStaleNote);
    expect(w.find('.notice--error').exists()).toBe(false);
  });

  it('starts and stops every group with one action', async () => {
    const { calls } = server([apiGroup({ id: 1, running: false, window: null })], [], (c) =>
      c.url.endsWith('-all') ? json(200, { capture_updated: true }) : undefined,
    );
    const w = await view();
    await w.findAll('.sheet__tools button')[0]?.trigger('click');
    await flushPromises();
    expect(calls.some((c) => c.method === 'POST' && c.url === '/api/groups/start-all' && c.headers['content-type'] === 'application/json')).toBe(true);
    expect(w.find('.notice--done').text()).toContain('Every group was started.');
  });

  it('names every question by its own title', async () => {
    server([apiGroup()]);
    const w = await view();
    const named = w.findAll('dialog').map((d) => {
      const id = d.attributes('aria-labelledby') ?? '';
      const titles = w.findAll('h2').filter((h) => h.attributes('id') === id);
      return titles.length === 1 && d.element.contains(titles[0]?.element ?? null);
    });
    expect(named).toEqual([true, true]);
  });

  it('asks before deleting, with the number of requests, and says how many were deleted', async () => {
    const groups = [apiGroup({ id: 4, path_prefix: '/a', requests: 25 })];
    const { calls } = server(groups, [], (c) => {
      if (c.method === 'DELETE') {
        groups.pop();
        return json(200, { deleted_requests: 26, capture_updated: true });
      }
      return undefined;
    });
    const w = await view();
    await w.find('button[aria-label="Delete /a"]').trigger('click');
    const dialog = w.find('dialog');
    expect(dialog.attributes('open')).toBeDefined();
    expect(dialog.text()).toContain('25 captured requests');
    expect(calls.some((c) => c.method === 'DELETE')).toBe(false);
    await dialog.find('[data-answer="yes"]').trigger('click');
    await flushPromises();
    expect(calls.find((c) => c.method === 'DELETE')?.url).toBe('/api/groups/4');
    expect(w.find('.notice--done').text()).toContain('Deleted /a with 26 captured requests.');
    expect(document.activeElement).toBe(w.find('#groups-title').element);
  });

  it('asks before emptying a group, deletes without a signal, keeps the group and says how many went', async () => {
    const groups = [apiGroup({ id: 4, path_prefix: '/a', requests: 25 })];
    const { calls, fetch } = server(groups, [], (c) => {
      if (c.method === 'DELETE') {
        groups[0] = apiGroup({ id: 4, path_prefix: '/a', requests: 0 });
        return json(200, { deleted_requests: 25, capture_updated: false });
      }
      return undefined;
    });
    const w = await view();
    await w.find('button[aria-label="Empty /a"]').trigger('click');
    const dialog = w.findAll('dialog')[1];
    expect(dialog?.attributes('open')).toBeDefined();
    const text = dialog?.text() ?? '';
    expect(text).toContain('25 captured requests');
    expect(text).toContain('cannot be undone');
    expect(text).toContain('settings and its place');
    expect(text).toContain('counts towards the limit');
    expect(text).toContain('requests that are on their way can still appear');
    expect(calls.some((c) => c.method === 'DELETE')).toBe(false);
    await dialog?.find('[data-answer="yes"]').trigger('click');
    await flushPromises();
    expect(calls.find((c) => c.method === 'DELETE')?.url).toBe('/api/groups/4/requests');
    const sent = fetch.mock.calls.find((c) => c[1]?.method === 'DELETE')?.[1] as RequestInit;
    expect(sent.signal).toBeUndefined();
    expect(w.find('.notice--done').text()).toContain('Deleted 25 captured requests from /a.');
    expect(w.text()).toContain(captureStaleDeleteNote);
    const button = w.find('button[aria-label="Empty /a"]');
    expect(button.attributes('aria-disabled')).toBe('true');
    expect(w.find('button[aria-label="Delete /a"]').exists()).toBe(true);
    expect(document.activeElement).toBe(button.element);
  });

  it('does not send a second deletion on a double click, and says when the group is gone', async () => {
    let release: (() => void) | undefined;
    const groups = [apiGroup({ id: 4, path_prefix: '/a', requests: 2 })];
    const { calls } = server(groups, [], (c) =>
      c.method === 'DELETE' ? new Promise((resolve) => (release = () => resolve(json(404, { error: { code: 'not_found', message: 'not found' } })))) : undefined,
    );
    const w = await view();
    const empty = w.find('button[aria-label="Empty /a"]');
    await empty.trigger('click');
    await empty.trigger('click');
    await w.findAll('dialog')[1]?.find('[data-answer="yes"]').trigger('click');
    await empty.trigger('click');
    expect(calls.filter((c) => c.method === 'DELETE')).toHaveLength(1);
    release?.();
    await flushPromises();
    expect(w.find('.notice--note').text()).toContain('The group no longer exists.');
  });

  it('keeps the group when the question is answered no, and gives the focus back', async () => {
    const { calls } = server([apiGroup({ id: 4, path_prefix: '/a' })]);
    const w = await view();
    const del = w.find('button[aria-label="Delete /a"]');
    (del.element as HTMLButtonElement).focus();
    await del.trigger('click');
    await w.find('[data-answer="no"]').trigger('click');
    await flushPromises();
    expect(calls.some((c) => c.method === 'DELETE')).toBe(false);
    expect(document.activeElement).toBe(del.element);
  });

  it('shows why loading failed, also for answers in plain text', async () => {
    fakeApi(() => text(401, 'Unauthorized'));
    const w = await view();
    expect(w.find('[role="alert"]').text()).toContain('Sign-in is required or failed.');
  });
});
