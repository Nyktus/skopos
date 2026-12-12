// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { ref } from 'vue';
import { ApiError } from '../api/client';

// Notices of a view: what happened after an action, and what failed. They
// stay until they are dismissed or the next action replaces them, so that
// nothing important disappears while the analyst looks elsewhere.
export interface Notice {
  id: number;
  tone: 'done' | 'note' | 'error';
  text: string;
}

export function useNotices() {
  const notices = ref<Notice[]>([]);
  let next = 1;

  function add(tone: Notice['tone'], text: string) {
    // The same sentence twice in a row says nothing new.
    const last = notices.value.at(-1);
    if (last && last.tone === tone && last.text === text) return;
    notices.value = [...notices.value, { id: next++, tone, text }];
  }

  return {
    notices,
    done: (text: string) => add('done', text),
    note: (text: string) => add('note', text),
    // Messages of the API are fixed sentences of the server and are shown as
    // text; anything else gets a sentence of the UI.
    error: (err: unknown, fallback = 'The action failed.') => add('error', err instanceof ApiError ? err.message : fallback),
    dismiss: (id: number) => {
      notices.value = notices.value.filter((n) => n.id !== id);
    },
    clear: () => {
      notices.value = [];
    },
  };
}

// A notice carried to the next view, such as "saved" after the form returns
// to the list. It lives in memory only and is taken once.
let carried: Pick<Notice, 'tone' | 'text'>[] = [];

export function carry(tone: Notice['tone'], text: string) {
  carried = [...carried, { tone, text }];
}

export function takeCarried(): Pick<Notice, 'tone' | 'text'>[] {
  const out = carried;
  carried = [];
  return out;
}
