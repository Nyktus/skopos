// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { createApp } from 'vue';
import App from './App.vue';
import './styles/index.css';
import { createAppRouter } from './router';

// The shell decides by the route whether it asks the API, so it mounts once
// the first route is known.
const router = createAppRouter();
const app = createApp(App).use(router);
void router.isReady().then(() => app.mount('#app'));
