// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { afterEach, describe, expect, it, vi } from 'vitest';
import { loadTheme, nextTheme, setTheme, storageKey, theme } from './theme';

afterEach(() => {
  localStorage.clear();
  delete document.documentElement.dataset.theme;
  theme.value = 'system';
  vi.restoreAllMocks();
});

describe('theme', () => {
  it('follows the system until a theme is chosen, and keeps the choice', () => {
    loadTheme();
    expect(theme.value).toBe('system');
    expect(document.documentElement.dataset.theme).toBeUndefined();
    setTheme('dark');
    expect(document.documentElement.dataset.theme).toBe('dark');
    expect(localStorage.getItem(storageKey)).toBe('dark');
    delete document.documentElement.dataset.theme;
    loadTheme();
    expect(theme.value).toBe('dark');
    expect(document.documentElement.dataset.theme).toBe('dark');
    setTheme('system');
    expect(document.documentElement.dataset.theme).toBeUndefined();
    expect(localStorage.getItem(storageKey)).toBeNull();
  });

  it('takes anything stored that is not a theme for the system theme', () => {
    for (const v of ['', 'blue', 'dark ', '<img src=x>', 'system']) {
      localStorage.setItem(storageKey, v);
      loadTheme();
      expect(theme.value).toBe('system');
      expect(document.documentElement.dataset.theme).toBeUndefined();
    }
  });

  it('still switches when the browser refuses the storage', () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('denied');
    });
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('denied');
    });
    loadTheme();
    expect(theme.value).toBe('system');
    setTheme('light');
    expect(document.documentElement.dataset.theme).toBe('light');
  });

  it('cycles from the system to light, to dark and back', () => {
    expect([nextTheme('system'), nextTheme('light'), nextTheme('dark')]).toEqual(['light', 'dark', 'system']);
  });
});
