// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { createMemoryHistory } from 'vue-router';
import { createAppRouter } from './router';

async function resolve(path: string) {
  const router = createAppRouter(createMemoryHistory());
  await router.push(path);
  return router.currentRoute.value;
}

describe('router', () => {
  it.each([
    ['/', 'requests'],
    ['/groups', 'groups'],
    ['/requests/42', 'request'],
  ])('shows %s as %s', async (path, name) => {
    expect((await resolve(path)).name).toBe(name);
  });

  it('passes the ID of a request as a string', async () => {
    expect((await resolve('/requests/9007199254740993')).params.id).toBe('9007199254740993');
  });

  // Only digits name a request, so nothing else from the address bar reaches
  // a view as an ID.
  it.each([
    '/requests/abc',
    '/requests/1e3',
    '/requests/-1',
    '/requests/0',
    '/requests/007',
    '/requests/%3Cscript%3E',
    '/requests/1/../2',
    '/requests/',
    '/api/groups',
    '/javascript:alert(1)',
  ])('shows %s as not found', async (path) => {
    expect((await resolve(path)).name).toBe('not-found');
  });
});
