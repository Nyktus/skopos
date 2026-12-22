// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import type { LocationQuery, LocationQueryRaw } from 'vue-router';
import { isJA4, type RequestFilter } from '../api/client';
import { tagList } from './requests';

// The filter of the list of requests lives in the address, so that a link
// opens the same list. The names in the address are those of the API. The
// UI only reads and writes them; the server checks every value and runs the
// search, so that no captured byte is ever searched in the browser.

// The names of the filter in the address, besides the group.
export const filterKeys = ['q', 'method', 'since', 'until', 'body_min', 'body_max', 'finding', 'anomaly', 'tag', 'ja4', 'client'] as const;

// isAddress tells whether v can be an IP address; the server checks it and
// finds every spelling of the same address.
export function isAddress(v: string): boolean {
  return /^[0-9A-Fa-f.:]{2,45}$/.test(v) && /[.:]/.test(v);
}

function one(v: LocationQuery[string] | undefined): string {
  return typeof v === 'string' ? v : '';
}

// An ID or a size in the canonical decimal form the API takes.
function decimal(v: string, min: number): number | null {
  if (!/^(0|[1-9]\d{0,15})$/.test(v)) return null;
  const n = Number(v);
  return Number.isSafeInteger(n) && n >= min ? n : null;
}

// utc writes a time of RFC 3339 in UTC, with the fraction of a second it
// has, so that the form, the bar and the server read the same time; a link
// may carry an offset. Anything else is left out.
export function utc(v: string): string {
  const m = /^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})(\.\d{1,9})?(Z|[+-]\d{2}:\d{2})$/i.exec(v);
  if (!m) return '';
  const [, base = '', fraction = '', zone = ''] = m;
  if (zone.toUpperCase() === 'Z') return `${base}${fraction}Z`;
  // An offset is whole minutes, so the fraction stays as it is.
  const ms = Date.parse(`${base}${zone}`);
  if (Number.isNaN(ms)) return '';
  return `${new Date(ms).toISOString().slice(0, 19)}${fraction}Z`;
}

// tagsOf reads the tags of the address: known IDs, separated by commas,
// each once, in the order of the tags. Unknown IDs are left out.
export function tagsOf(v: string): string[] {
  const ids = new Set(v.split(','));
  return tagList.filter((t) => ids.has(t.id)).map((t) => t.id);
}

// toggled returns the tags with id switched on or off, in the order of the
// tags.
export function toggled(tags: readonly string[], id: string): string[] {
  const on = new Set(tags);
  if (on.has(id)) on.delete(id);
  else on.add(id);
  return tagList.filter((t) => on.has(t.id)).map((t) => t.id);
}

// filterOf reads the filter from the query of the address. A value that is
// not of its form is left out, so that a mistyped link still shows a list.
export function filterOf(query: LocationQuery): RequestFilter {
  return {
    group: decimal(one(query.group), 1),
    q: one(query.q),
    method: one(query.method),
    since: utc(one(query.since)),
    until: utc(one(query.until)),
    bodyMin: decimal(one(query.body_min), 0),
    bodyMax: decimal(one(query.body_max), 0),
    finding: one(query.finding),
    anomaly: one(query.anomaly),
    tags: tagsOf(one(query.tag)),
    ja4: isJA4(one(query.ja4)) ? one(query.ja4) : '',
    client: isAddress(one(query.client)) ? one(query.client) : '',
  };
}

// queryOf writes the filter into the query of the address and keeps every
// other name of it.
export function queryOf(f: RequestFilter, keep: LocationQuery): LocationQueryRaw {
  const ours = new Set<string>(['group', ...filterKeys]);
  const query: LocationQueryRaw = Object.fromEntries(Object.entries(keep).filter(([k]) => !ours.has(k)));
  if (f.group != null) query.group = String(f.group);
  if (f.q) query.q = f.q;
  if (f.method) query.method = f.method;
  if (f.since) query.since = f.since;
  if (f.until) query.until = f.until;
  if (f.bodyMin != null) query.body_min = String(f.bodyMin);
  if (f.bodyMax != null) query.body_max = String(f.bodyMax);
  if (f.finding) query.finding = f.finding;
  if (f.anomaly) query.anomaly = f.anomaly;
  if (f.tags?.length) query.tag = f.tags.join(',');
  if (f.ja4) query.ja4 = f.ja4;
  if (f.client) query.client = f.client;
  return query;
}

// filtered tells whether anything but the group narrows the list.
export function filtered(f: RequestFilter): boolean {
  return Boolean(f.q || f.method || f.since || f.until || f.bodyMin != null || f.bodyMax != null || f.finding || f.anomaly || f.tags?.length || f.ja4 || f.client);
}

// usesAnalysis tells whether the filter needs the analysis after writing,
// which a request waits for after it arrived.
export function usesAnalysis(f: RequestFilter): boolean {
  return Boolean(f.q || f.finding || f.anomaly || f.tags?.length);
}

// The input of a time in UTC: datetime-local has no zone, so the field says
// UTC and the value is read as such.
export function timeInput(rfc3339: string): string {
  const m = /^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(?::\d{2})?)(?:\.\d+)?Z$/.exec(rfc3339);
  return m?.[1] ?? '';
}

export function timeOfInput(v: string): string {
  if (!/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(:\d{2})?$/.test(v)) return '';
  return `${v.length === 16 ? `${v}:00` : v}Z`;
}

// A part of the description of a filter: Skopos's words, and a value the
// analyst typed, which the bar shows through the byte text component so that
// a link cannot hide characters in it.
export interface FilterPart {
  text: string;
  value?: string;
}

// describe says in words what the filter keeps, for the bar above the list.
export function describe(
  f: RequestFilter,
  words: { group: (id: number) => string; finding: (c: string) => string; anomaly: (c: string) => string; tag: (id: string) => string },
): FilterPart[] {
  const parts: FilterPart[] = [];
  const time = (t: string) => t.replace('T', ' ').replace(/Z$/, '');
  if (f.group != null) parts.push({ text: words.group(f.group) });
  if (f.q) parts.push({ text: 'containing', value: f.q });
  if (f.method) parts.push({ text: 'method', value: f.method });
  if (f.since) parts.push({ text: `from ${time(f.since)} UTC` });
  if (f.until) parts.push({ text: `before ${time(f.until)} UTC` });
  // Sizes exactly, as typed: a rounded size would hide the bound.
  const bytes = (n: number) => `${n} ${n === 1 ? 'byte' : 'bytes'}`;
  if (f.bodyMin != null && f.bodyMax != null) parts.push({ text: `body of ${f.bodyMin} to ${bytes(f.bodyMax)}` });
  else if (f.bodyMin != null) parts.push({ text: `body of at least ${bytes(f.bodyMin)}` });
  else if (f.bodyMax != null) parts.push({ text: `body of at most ${bytes(f.bodyMax)}` });
  if (f.finding) parts.push({ text: `finding: ${words.finding(f.finding)}` });
  if (f.anomaly) parts.push({ text: `anomaly: ${words.anomaly(f.anomaly)}` });
  if (f.tags?.length) {
    const names = f.tags.map(words.tag);
    const list = names.length > 1 ? `${names.slice(0, -1).join(', ')} and ${names.at(-1)}` : (names[0] ?? '');
    parts.push({ text: `tagged ${list}` });
  }
  if (f.ja4) parts.push({ text: 'JA4', value: f.ja4 });
  if (f.client) parts.push({ text: 'from client', value: f.client });
  return parts;
}
