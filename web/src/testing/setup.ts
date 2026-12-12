// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { enableAutoUnmount } from '@vue/test-utils';
import { afterEach, beforeEach, vi } from 'vitest';

// Every mounted component goes after its test, so that no poller of an
// earlier test answers events or calls of the next.
enableAutoUnmount(afterEach);

// Tests never reach a network: a test that needs the API replaces fetch with
// the stand-in in api.ts, and anything else fails at once.
beforeEach(() => {
  vi.stubGlobal('fetch', () => Promise.reject(new Error('fetch in a test without a stand-in for the API')));
});

afterEach(() => {
  vi.unstubAllGlobals();
});
