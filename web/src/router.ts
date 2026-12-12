// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { createRouter, createWebHistory, type RouterHistory } from 'vue-router';
import GroupsView from './views/GroupsView.vue';
import NotFoundView from './views/NotFoundView.vue';
import RequestView from './views/RequestView.vue';
import RequestsView from './views/RequestsView.vue';

// Paths in the address bar, so that an analyst can link to a captured
// request and the back button works. The server answers every path without
// a file extension with the page, and the router decides what it shows.
export function createAppRouter(history: RouterHistory = createWebHistory()) {
  return createRouter({
    history,
    routes: [
      { path: '/', name: 'requests', component: RequestsView },
      // The ID of a captured request is canonical decimal, as the API writes
      // it; anything else is not a request and shows the page for unknown
      // paths. The ID stays a string, so no digit is lost beyond 2^53.
      { path: '/requests/:id([1-9]\\d*)', name: 'request', component: RequestView, props: true },
      { path: '/groups', name: 'groups', component: GroupsView },
      // The pattern page shows every component with synthetic data. It is
      // part of development builds only; the production build drops it.
      ...(import.meta.env.DEV ? [{ path: '/patterns', name: 'patterns', component: () => import('./views/PatternsView.vue') }] : []),
      { path: '/:unknown(.*)*', name: 'not-found', component: NotFoundView },
    ],
  });
}
