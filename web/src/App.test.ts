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
    ]);
  });

  it('shows the view of the path', async () => {
    expect((await mountAt('/groups')).find('main h1').text()).toBe('Groups');
    expect((await mountAt('/requests/7')).find('main h1').text()).toBe('Request 7');
    expect((await mountAt('/nowhere')).find('main h1').text()).toBe('Not found');
  });

  it('shows the storage figures from the API in the header', async () => {
    const { calls } = fakeApi(() => json(200, apiStatus()));
    const w = await mountAt('/');
    await flushPromises();
    expect(calls.map((c) => c.url)).toEqual(['/api/status']);
    expect(w.find('.shell__status').text()).toContain('stored 2.0 KiB of 1.0 GiB');
  });

  it('leaves the figures to the groups page, which loads them with the groups', async () => {
    const { calls } = fakeApi((c) => (c.url === '/api/groups' ? json(200, { groups: [] }) : json(200, apiStatus())));
    await mountAt('/groups');
    await flushPromises();
    expect(calls.filter((c) => c.url === '/api/status')).toHaveLength(1);
  });

  it('shows what is pending only when there is something and the server can tell', async () => {
    for (const [pending, shown] of [
      [null, false],
      [0, false],
      [5, true],
    ] as const) {
      fakeApi(() => json(200, { storage: { stored: 1, pending, limit: 10 }, drops: [] }));
      const w = await mountAt('/');
      await flushPromises();
      expect(w.find('.shell__status').text().includes('pending'), String(pending)).toBe(shown);
      w.unmount();
    }
  });

  it('says when the figures cannot be loaded', async () => {
    fakeApi(() => text(401, 'Unauthorized'));
    const w = await mountAt('/');
    await flushPromises();
    expect(w.find('.shell__error').text()).toContain('Sign-in is required');
  });
});
