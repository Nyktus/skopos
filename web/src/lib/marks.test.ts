// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { pieces } from './marks';

describe('pieces', () => {
  it('splits where marks and matches start and end, as two layers', () => {
    expect(pieces(0, 10, [{ range: [2, 6], alarm: false }], [[4, 8]])).toEqual([
      { from: 0, to: 2, mark: null, match: false },
      { from: 2, to: 4, mark: 'note', match: false },
      { from: 4, to: 6, mark: 'note', match: true },
      { from: 6, to: 8, mark: null, match: true },
      { from: 8, to: 10, mark: null, match: false },
    ]);
  });

  it('joins overlapping marks into one, an alarm if any part is', () => {
    expect(
      pieces(
        0,
        10,
        [
          { range: [1, 5], alarm: false },
          { range: [3, 7], alarm: true },
        ],
        [],
      ),
    ).toEqual([
      { from: 0, to: 1, mark: null, match: false },
      { from: 1, to: 7, mark: 'alarm', match: false },
      { from: 7, to: 10, mark: null, match: false },
    ]);
  });

  it('cuts marks and matches to the range and keeps an empty range whole', () => {
    expect(pieces(5, 8, [{ range: [0, 6], alarm: true }], [[7, 100], [20, 30]])).toEqual([
      { from: 5, to: 6, mark: 'alarm', match: false },
      { from: 6, to: 7, mark: null, match: false },
      { from: 7, to: 8, mark: null, match: true },
    ]);
    expect(pieces(4, 4, [], [])).toEqual([{ from: 4, to: 4, mark: null, match: false }]);
  });
});
