// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { mount } from '@vue/test-utils';
import { describe, expect, it } from 'vitest';
import { createMemoryHistory } from 'vue-router';
import App from './App.vue';
import { createAppRouter } from './router';

async function mountAt(path: string) {
  const router = createAppRouter(createMemoryHistory());
  await router.push(path);
  return mount(App, { global: { plugins: [router] } });
}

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
});
