// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Times come from the API as RFC 3339 in UTC with microseconds. They are
// shown in UTC as well, so that analysts compare them with logs of other
// systems without converting; the label says UTC wherever a full time stands.

function parts(iso: string): [string, string, string] | null {
  const m = /^(\d{4}-\d{2}-\d{2})T(\d{2}:\d{2}:\d{2})(?:\.(\d{1,9}))?Z$/.exec(iso);
  if (!m?.[1] || !m[2]) return null;
  return [m[1], m[2], (m[3] ?? '').padEnd(3, '0').slice(0, 3)];
}

// clock writes the time of day with milliseconds: 14:06:58.208.
export function clock(iso: string): string {
  const p = parts(iso);
  return p ? `${p[1]}.${p[2]}` : iso;
}

// stamp writes date and time: 2026-12-12 14:06:58.208 UTC.
export function stamp(iso: string): string {
  const p = parts(iso);
  return p ? `${p[0]} ${p[1]}.${p[2]} UTC` : iso;
}

// minute writes date and time to the minute: 2026-12-12 14:06 UTC.
export function minute(iso: string): string {
  const p = parts(iso);
  return p ? `${p[0]} ${p[1].slice(0, 5)} UTC` : iso;
}
