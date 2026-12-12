// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import vue from '@vitejs/plugin-vue';
import { defineConfig } from 'vitest/config';

export default defineConfig({
  plugins: [vue()],
  build: {
    outDir: 'dist',
    // The directory holds a placeholder that the embedding needs and the
    // build must not remove; the Makefile empties the rest before it builds.
    emptyOutDir: false,
    sourcemap: false,
    target: 'es2022',
    // Nothing is inlined as a data: URL, which the content security policy
    // does not allow.
    assetsInlineLimit: 0,
    // The polyfill would add a script of its own to the page; every browser
    // the UI supports preloads modules natively.
    modulePreload: { polyfill: false },
  },
  server: {
    // During development, the API comes from a server on its default port.
    proxy: { '/api': 'http://127.0.0.1:9090' },
  },
  test: {
    environment: 'happy-dom',
    include: ['src/**/*.test.ts'],
    setupFiles: ['src/testing/setup.ts'],
  },
});
