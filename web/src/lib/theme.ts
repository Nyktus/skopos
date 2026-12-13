// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { ref } from 'vue';

// The colour theme. By default the page follows the operating system; the
// analyst can pin light or dark in the header. The choice is the one thing
// the UI keeps in localStorage: it is a setting of this browser, not data of
// Skopos, and it holds nothing captured.

export type Theme = 'system' | 'light' | 'dark';

export const themes: Theme[] = ['system', 'light', 'dark'];

export const storageKey = 'skopos.theme';

export const theme = ref<Theme>('system');

function isTheme(v: unknown): v is Theme {
  return typeof v === 'string' && (themes as string[]).includes(v);
}

// apply sets the theme on the root element, where the colour tokens read it.
function apply(t: Theme) {
  const root = document.documentElement;
  if (t === 'system') delete root.dataset.theme;
  else root.dataset.theme = t;
}

// loadTheme applies the stored choice. A storage the browser refuses, or a
// value that is not a theme, means the system's theme.
export function loadTheme() {
  let stored: string | null = null;
  try {
    stored = localStorage.getItem(storageKey);
  } catch {
    stored = null;
  }
  theme.value = isTheme(stored) ? stored : 'system';
  apply(theme.value);
}

export function setTheme(t: Theme) {
  theme.value = t;
  apply(t);
  try {
    if (t === 'system') localStorage.removeItem(storageKey);
    else localStorage.setItem(storageKey, t);
  } catch {
    // The choice holds for this page; the browser does not keep it.
  }
}

// nextTheme is the theme the toggle switches to: system, light, dark, and
// back to system.
export function nextTheme(t: Theme): Theme {
  return themes[(themes.indexOf(t) + 1) % themes.length] ?? 'system';
}
