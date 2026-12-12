// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { ApiError } from '../api/client';
import { useNotices } from './notices';

describe('notices', () => {
  it('drops a sentence only when it repeats the last one', () => {
    const n = useNotices();
    n.note('A');
    n.note('A');
    n.error(new ApiError('http', 'B'));
    n.note('A');
    expect(n.notices.value.map((x) => `${x.tone}:${x.text}`)).toEqual(['note:A', 'error:B', 'note:A']);
  });

  it('shows a sentence of its own for errors that are not from the API', () => {
    const n = useNotices();
    n.error(new Error('raw <b>'), 'The action failed.');
    expect(n.notices.value[0]?.text).toBe('The action failed.');
  });
});
