// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { createApp } from 'vue';
import App from './App.vue';
import './styles/index.css';
import { createAppRouter } from './router';

createApp(App).use(createAppRouter()).mount('#app');
