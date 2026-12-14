// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { mount } from '@vue/test-utils';
import { flushPromises } from '@vue/test-utils';
import { afterEach, describe, expect, it } from 'vitest';
import { createMemoryHistory } from 'vue-router';
import App from './App.vue';
import { createAppRouter } from './router';
import { status } from './stores/status';
import { apiStatus, fakeApi, json, text } from './testing/api';
import { fakeEvents } from './testing/events';

async function mountAt(path: string) {
  const router = createAppRouter(createMemoryHistory());
  await router.push(path);
  return mount(App, { global: { plugins: [router] } });
}

afterEach(() => {
  status.value = null;
});

describe('App', () => {
  it('links to every area', async () => {
    const links = (await mountAt('/')).findAll('nav a').map((a) => [a.text(), a.attributes('href')]);
    expect(links).toEqual([
      ['Requests', '/'],
      ['Groups', '/groups'],
      ['Settings', '/settings'],
    ]);
  });

  it('shows the view of the path', async () => {
    expect((await mountAt('/groups')).find('main h1').text()).toBe('Groups');
    expect((await mountAt('/settings')).find('main h1').text()).toBe('Settings');
    const request = await mountAt('/requests/7');
    await flushPromises();
    expect(request.find('main h1').text()).toBe('Request 7');
    expect((await mountAt('/')).find('main h1').text()).toBe('Captured requests');
    expect((await mountAt('/nowhere')).find('main h1').text()).toBe('Not found');
  });

  it('shows the storage figures from the API in the header', async () => {
    const { calls } = fakeApi(() => json(200, apiStatus()));
    const w = await mountAt('/nowhere');
    await flushPromises();
    expect(calls.map((c) => c.url)).toEqual(['/api/status']);
    expect(w.find('.shell__status').text()).toContain('stored 2.0 KiB of 1.0 GiB');
  });

  it.each(['/groups', '/', '/requests/7'])('leaves the figures to %s, which loads them with the groups', async (path) => {
    const { calls } = fakeApi((c) => {
      if (c.url === '/api/groups') return json(200, { groups: [] });
      if (c.url.startsWith('/api/requests?') || c.url === '/api/requests') return json(200, { requests: [], next_before: null });
      if (c.url.startsWith('/api/requests/')) return json(404, { error: { code: 'not_found', message: 'not found' } });
      return json(200, apiStatus());
    });
    await mountAt(path);
    await flushPromises();
    expect(calls.filter((c) => c.url === '/api/status')).toHaveLength(1);
  });

  it('says whether updates are live or the page falls back to asking on a timer', async () => {
    const events = fakeEvents();
    fakeApi(() => json(200, apiStatus()));
    const w = await mountAt('/nowhere');
    await flushPromises();
    expect(w.find('.shell__live').text()).toBe('Connecting…');
    events.current().open();
    await flushPromises();
    expect(w.find('.shell__live').text()).toBe('Live');
    events.current().refuse();
    await flushPromises();
    expect(w.find('.shell__live').text()).toBe('Not live · polling every 5 s');
    expect(w.find('.shell__live').attributes('role')).toBe('status');
  });

  it('switches the colour theme from the header', async () => {
    const w = await mountAt('/patterns');
    const button = w.find('.shell__theme');
    expect(button.text()).toBe('Auto');
    expect(button.attributes('aria-label')).toBe('Theme: Auto. Colours follow the system. Switch to light.');
    await button.trigger('click');
    expect(button.text()).toBe('Light');
    expect(document.documentElement.dataset.theme).toBe('light');
    await button.trigger('click');
    expect(document.documentElement.dataset.theme).toBe('dark');
    await button.trigger('click');
    expect(button.text()).toBe('Auto');
    expect(document.documentElement.dataset.theme).toBeUndefined();
    localStorage.clear();
  });

  it('opens no stream on the pattern page', async () => {
    const events = fakeEvents();
    await mountAt('/patterns');
    await flushPromises();
    expect(events.open()).toHaveLength(0);
  });

  it('shows what is pending only when there is something and the server can tell', async () => {
    for (const [pending, shown] of [
      [null, false],
      [0, false],
      [5, true],
    ] as const) {
      fakeApi(() => json(200, { storage: { stored: 1, pending, limit: 10 }, drops: [], index: null }));
      const w = await mountAt('/nowhere');
      await flushPromises();
      expect(w.find('.shell__status').text().includes('pending'), String(pending)).toBe(shown);
      w.unmount();
    }
  });

  it('says when the figures cannot be loaded', async () => {
    fakeApi(() => text(401, 'Unauthorized'));
    const w = await mountAt('/nowhere');
    await flushPromises();
    expect(w.find('.shell__error').text()).toContain('Sign-in is required');
  });
});
