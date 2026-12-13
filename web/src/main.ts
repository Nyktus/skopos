// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { createApp } from 'vue';
import App from './App.vue';
import './styles/index.css';
import { createAppRouter } from './router';
import { loadTheme } from './lib/theme';

// The chosen colour theme applies before the app mounts, so that the page
// does not first show the other one.
loadTheme();

// The shell decides by the route whether it asks the API, so it mounts once
// the first route is known.
const router = createAppRouter();
const app = createApp(App).use(router);
void router.isReady().then(() => app.mount('#app'));
