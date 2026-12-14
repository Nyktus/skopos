// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { describe as suite, expect, it } from 'vitest';
import { describe, filtered, filterOf, queryOf, timeInput, timeOfInput, usesAnalysis, utc } from './filters';

suite('filters', () => {
  it('reads the filter from the address and leaves out values not of their form', () => {
    expect(filterOf({ group: '3', q: 'union', method: 'POST', since: '2026-12-13T10:00:00Z', body_min: '0', body_max: '1024', finding: 'xss', anomaly: 'bare_lf' })).toEqual({
      group: 3,
      q: 'union',
      method: 'POST',
      since: '2026-12-13T10:00:00Z',
      until: '',
      bodyMin: 0,
      bodyMax: 1024,
      finding: 'xss',
      anomaly: 'bare_lf',
      ja4: '',
      client: '',
    });
    const fp = 't13d1516h2_8daaf6152771_e5627efa2ab1';
    expect(filterOf({ ja4: fp }).ja4).toBe(fp);
    for (const ja4 of [`${fp}'`, 'x', fp.toUpperCase(), [fp, fp]]) expect(filterOf({ ja4 }).ja4).toBe('');
    for (const client of ['192.0.2.1', '2001:db8::17', '::ffff:192.0.2.1']) expect(filterOf({ client }).client).toBe(client);
    for (const client of ['example.com', '<b>', '1', '192.0.2.1/32', 'fe80::1%eth0', ['192.0.2.1', '192.0.2.2']]) expect(filterOf({ client }).client).toBe('');
    const bad = filterOf({ group: '0', body_min: '-1', body_max: '01', q: ['a', 'b'] });
    expect(bad.group).toBeNull();
    expect(bad.bodyMin).toBeNull();
    expect(bad.bodyMax).toBeNull();
    expect(bad.q).toBe('');
    expect(filterOf({ group: '9007199254740993' }).group).toBeNull();
  });

  it('writes the filter into the address and keeps everything else', () => {
    expect(queryOf({ group: 2, q: 'a b', bodyMin: 0, bodyMax: null, finding: '' }, { tab: 'x', q: 'old', finding: 'xss', anomaly: 'bare_lf' })).toEqual({
      tab: 'x',
      group: '2',
      q: 'a b',
      body_min: '0',
    });
    expect(queryOf({}, { group: '1' })).toEqual({});
    expect(queryOf({ ja4: 't13d1516h2_8daaf6152771_e5627efa2ab1' }, { ja4: 'old' })).toEqual({ ja4: 't13d1516h2_8daaf6152771_e5627efa2ab1' });
  });

  it('tells what narrows the list and what needs the analysis', () => {
    expect(filtered({ group: 1 })).toBe(false);
    expect(filtered({ bodyMax: 0 })).toBe(true);
    expect(filtered({ method: 'GET' })).toBe(true);
    expect(filtered({ ja4: 't13d1516h2_8daaf6152771_e5627efa2ab1' })).toBe(true);
    expect(filtered({ client: '192.0.2.1' })).toBe(true);
    expect(usesAnalysis({ client: '192.0.2.1' })).toBe(false);
    expect(queryOf({ client: '192.0.2.1' }, {})).toEqual({ client: '192.0.2.1' });
    expect(usesAnalysis({ ja4: 't13d1516h2_8daaf6152771_e5627efa2ab1' })).toBe(false);
    expect(usesAnalysis({ method: 'GET', bodyMin: 1 })).toBe(false);
    for (const f of [{ q: 'abc' }, { finding: 'xss' }, { anomaly: 'bare_lf' }]) expect(usesAnalysis(f)).toBe(true);
  });

  it('reads a time of a link with an offset as UTC and keeps its fraction', () => {
    expect(utc('2026-01-01T10:00:00+02:00')).toBe('2026-01-01T08:00:00Z');
    expect(utc('2026-01-01T00:30:00.123456-01:30')).toBe('2026-01-01T02:00:00.123456Z');
    expect(utc('2026-01-01T10:00:00.5z')).toBe('2026-01-01T10:00:00.5Z');
    for (const bad of ['2026-01-01', '2026-01-01T10:00Z', 'yesterday', '2026-01-01T10:00:00+2', '']) expect(utc(bad)).toBe('');
    expect(filterOf({ since: '2026-01-01T10:00:00+02:00', until: 'soon' })).toMatchObject({ since: '2026-01-01T08:00:00Z', until: '' });
    expect(describe({ since: '2026-01-01T08:00:00.5Z' }, { group: String, finding: String, anomaly: String })).toEqual([{ text: 'from 2026-01-01 08:00:00.5 UTC' }]);
  });

  it('turns times between the field and RFC 3339 in UTC', () => {
    expect(timeOfInput('2026-12-13T10:00')).toBe('2026-12-13T10:00:00Z');
    expect(timeOfInput('2026-12-13T10:00:05')).toBe('2026-12-13T10:00:05Z');
    expect(timeOfInput('')).toBe('');
    expect(timeOfInput('yesterday')).toBe('');
    expect(timeInput('2026-12-13T10:00:05.123456Z')).toBe('2026-12-13T10:00:05');
    expect(timeInput('2026-12-13T10:00:05+01:00')).toBe('');
  });

  it('describes the filter, keeping typed values apart from its own words', () => {
    const parts = describe(
      { group: 1, q: 'x<b>', method: 'GET', since: '2026-12-13T10:00:00Z', bodyMin: 1024, bodyMax: 2048, finding: 'xss', anomaly: 'bare_lf' },
      { group: () => '/hooks', finding: (c) => `F ${c}`, anomaly: (c) => `A ${c}` },
    );
    expect(parts).toEqual([
      { text: '/hooks' },
      { text: 'containing', value: 'x<b>' },
      { text: 'method', value: 'GET' },
      { text: 'from 2026-12-13 10:00:00 UTC' },
      { text: 'body of 1024 to 2048 bytes' },
      { text: 'finding: F xss' },
      { text: 'anomaly: A bare_lf' },
    ]);
    expect(describe({ bodyMax: 0 }, { group: String, finding: String, anomaly: String })).toEqual([{ text: 'body of at most 0 bytes' }]);
  });
});
