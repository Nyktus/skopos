// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import type { ByteMark } from '../model';

// A run of bytes with the same marks: the note of a finding or anomaly it is
// part of, and whether a search term matched it.
export interface Piece {
  from: number;
  to: number;
  mark: null | 'note' | 'alarm';
  match: boolean;
}

// pieces splits [start, end) where marks and matches begin and end. Marks
// and matches are two layers: a byte can be noted and matched at once.
export function pieces(start: number, end: number, marks: readonly ByteMark[], matches: readonly [number, number][]): Piece[] {
  const clip = (r: readonly [number, number]): [number, number] => [Math.max(start, r[0]), Math.min(end, r[1])];
  // Overlapping marks join into one, an alarm if any part of it is, so
  // that a note inside an alarm does not cut it in two.
  const ms: { range: [number, number]; alarm: boolean }[] = [];
  for (const m of marks
    .map((x) => ({ range: clip(x.range), alarm: x.alarm }))
    .filter((x) => x.range[0] < x.range[1])
    .sort((a, b) => a.range[0] - b.range[0])) {
    const last = ms[ms.length - 1];
    if (last && m.range[0] < last.range[1]) {
      last.range = [last.range[0], Math.max(last.range[1], m.range[1])];
      last.alarm ||= m.alarm;
    } else {
      ms.push(m);
    }
  }
  const hs = matches.map(clip).filter((r) => r[0] < r[1]);
  const edges = new Set<number>([start, end]);
  for (const m of ms) edges.add(m.range[0]).add(m.range[1]);
  for (const r of hs) edges.add(r[0]).add(r[1]);
  const at = [...edges].sort((a, b) => a - b);
  const out: Piece[] = [];
  for (let i = 0; i + 1 < at.length; i++) {
    const from = at[i] ?? start;
    const to = at[i + 1] ?? end;
    if (from >= to) continue;
    const m = ms.find((x) => x.range[0] <= from && to <= x.range[1]);
    const mark: Piece['mark'] = m ? (m.alarm ? 'alarm' : 'note') : null;
    const match = hs.some((r) => r[0] <= from && to <= r[1]);
    const last = out[out.length - 1];
    if (last && last.to === from && last.mark === mark && last.match === match) last.to = to;
    else out.push({ from, to, mark, match });
  }
  if (out.length === 0) out.push({ from: start, to: end, mark: null, match: false });
  return out;
}
