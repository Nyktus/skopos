// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { clock, minute, stamp } from './time';

describe('time', () => {
  it('writes the time of day and the full time in UTC', () => {
    expect(clock('2026-12-12T14:06:58.208123Z')).toBe('14:06:58.208');
    expect(stamp('2026-12-12T14:06:58.208123Z')).toBe('2026-12-12 14:06:58.208 UTC');
    expect(clock('2026-12-12T14:06:58Z')).toBe('14:06:58.000');
    expect(minute('2026-12-12T14:06:58.208123Z')).toBe('2026-12-12 14:06 UTC');
  });

  it('shows a value it cannot read as it is', () => {
    expect(clock('yesterday')).toBe('yesterday');
  });
});
