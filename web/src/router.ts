// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { createRouter, createWebHistory, type RouterHistory } from 'vue-router';
import GroupEditView from './views/GroupEditView.vue';
import GroupsView from './views/GroupsView.vue';
import NotFoundView from './views/NotFoundView.vue';
import RequestsView from './views/RequestsView.vue';
import SettingsView from './views/SettingsView.vue';

// Paths in the address bar, so that an analyst can link to a captured
// request and the back button works. The server answers every path without
// a file extension with the page, and the router decides what it shows.
declare module 'vue-router' {
  interface RouteMeta {
    // The link in the header that stays active on the page.
    area?: 'requests' | 'groups' | 'settings';
    // The page shows synthetic data and asks the API for nothing.
    sample?: boolean;
    // The page asks for /api/status itself, together with what it shows.
    ownStatus?: boolean;
    // The page is built anew for every path, so that one view never holds
    // the data of another, such as the form of another group.
    perPath?: boolean;
  }
}

export function createAppRouter(history: RouterHistory = createWebHistory()) {
  return createRouter({
    history,
    routes: [
      // The list of requests and the picked request are one page, so that
      // the list stays in place while the analyst moves between requests.
      { path: '/', name: 'requests', component: RequestsView, meta: { area: 'requests', ownStatus: true } },
      // The ID of a captured request is canonical decimal, as the API writes
      // it; anything else is not a request and shows the page for unknown
      // paths. The ID stays a string, so no digit is lost beyond 2^53.
      { path: '/requests/:id([1-9]\\d*)', name: 'request', component: RequestsView, props: true, meta: { area: 'requests', ownStatus: true } },
      { path: '/groups', name: 'groups', component: GroupsView, meta: { area: 'groups', ownStatus: true } },
      // The settings of a group on a page of their own, so that the back
      // button leaves the form and a link opens it.
      { path: '/groups/new', name: 'group-new', component: GroupEditView, meta: { area: 'groups', perPath: true } },
      { path: '/groups/:id([1-9]\\d*)', name: 'group', component: GroupEditView, props: true, meta: { area: 'groups', perPath: true } },
      { path: '/settings', name: 'settings', component: SettingsView, meta: { area: 'settings' } },
      // The pattern page shows every component with synthetic data. It is
      // part of development builds only; the production build drops it.
      ...(import.meta.env.DEV ? [{ path: '/patterns', name: 'patterns', component: () => import('./views/PatternsView.vue'), meta: { sample: true } }] : []),
      { path: '/:unknown(.*)*', name: 'not-found', component: NotFoundView },
    ],
  });
}
