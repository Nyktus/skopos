// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { clipboardText, mark, plainText, segments, size, utf8, type Segment } from './bytes';
import hiddenText from './testdata/hidden-text.json';

const b = (...xs: number[]) => new Uint8Array(xs);
// The hostile characters are built from their code points, so that none of
// them stands invisibly in this file.
const cp = (...xs: number[]) => String.fromCodePoint(...xs);
const labels = (s: Segment[]) =>
  s.map((x) => (x.kind === 'text' ? x.text : x.kind === 'mark' ? `[${x.label}]` : `[cut ${x.hidden}]`)).join('');

// Ranges of everything that must never reach the text of a segment:
// controls, bidirectional controls, invisible characters, unusual spaces.
const forbidden: [number, number][] = [
  [0x00, 0x1f], [0x7f, 0x9f], [0xa0, 0xa0], [0xad, 0xad], [0x061c, 0x061c], [0x180e, 0x180e],
  [0x2000, 0x200f], [0x2028, 0x202f], [0x205f, 0x206f], [0x3000, 0x3000], [0x3164, 0x3164],
  [0xfe00, 0xfe0f], [0xfeff, 0xfeff], [0x17b4, 0x17b5], [0xfff0, 0xfffb], [0x1bca0, 0x1bca3],
  [0x1d173, 0x1d17a], [0xe0000, 0xe0fff],
];
const isForbidden = (c: number) => forbidden.some(([lo, hi]) => c >= lo && c <= hi);

describe('segments', () => {
  it('keeps printable text as one segment', () => {
    expect(segments(utf8('Host: api.example.net'))).toEqual([{ kind: 'text', text: 'Host: api.example.net' }]);
  });

  it('keeps markup as plain text', () => {
    expect(labels(segments(utf8('<script>alert(1)</script>')))).toBe('<script>alert(1)</script>');
  });

  it('marks every control character, also tab, CR and LF', () => {
    expect(labels(segments(b(0x61, 0x00, 0x09, 0x0d, 0x0a, 0x1b, 0x7f, 0x62)))).toBe('a[NUL][HT][CR][LF][ESC][DEL]b');
  });

  it('marks C1 controls, which arrive as two bytes', () => {
    expect(labels(segments(b(0xc2, 0x85, 0xc2, 0x9b)))).toBe('[NEL][U+009B]');
  });

  it('marks bidirectional controls, so text after them is not reordered', () => {
    const s = segments(utf8(`user${cp(0x202e)}gnp.exe${cp(0x2066)}x${cp(0x2069)}`));
    expect(labels(s)).toBe('user[RLO]gnp.exe[LRI]x[PDI]');
    expect(s.filter((x) => x.kind === 'mark').every((x) => x.kind === 'mark' && x.tone === 'bidi')).toBe(true);
  });

  it('marks zero-width characters and unusual spaces', () => {
    const text = `a${cp(0x200b)}b${cp(0xa0)}c${cp(0x3000)}d${cp(0xfeff)}e${cp(0x2060)}f`;
    expect(labels(segments(utf8(text)))).toBe('a[ZWSP]b[NBSP]c[IDSP]d[ZWNBSP]e[WJ]f');
  });

  it('names the letter that a tag character hides', () => {
    expect(labels(segments(utf8(`ok${cp(0xe0041, 0xe0042)}`)))).toBe('ok[TAG A][TAG B]');
  });

  it('marks a replacement character that was sent as such', () => {
    expect(labels(segments(b(0xef, 0xbf, 0xbd)))).toBe('[FFFD]');
  });

  it('marks each byte of invalid UTF-8 and never replaces it silently', () => {
    expect(labels(segments(b(0x61, 0xff, 0xfe, 0x62)))).toBe('a[\\xFF][\\xFE]b');
  });

  it('refuses overlong forms, surrogates and code points beyond U+10FFFF', () => {
    expect(labels(segments(b(0xc0, 0xaf)))).toBe('[\\xC0][\\xAF]');
    expect(labels(segments(b(0xe0, 0x80, 0xaf)))).toBe('[\\xE0][\\x80][\\xAF]');
    expect(labels(segments(b(0xed, 0xa0, 0x80)))).toBe('[\\xED][\\xA0][\\x80]');
    expect(labels(segments(b(0xf4, 0x90, 0x80, 0x80)))).toBe('[\\xF4][\\x90][\\x80][\\x80]');
    expect(labels(segments(b(0xf5, 0x80)))).toBe('[\\xF5][\\x80]');
  });

  it('marks a sequence that the end of the bytes cuts off', () => {
    expect(labels(segments(b(0x61, 0xe2, 0x82)))).toBe('a[\\xE2][\\x82]');
  });

  it('keeps valid characters of every length', () => {
    const text = cp(0xe9, 0x20ac, 0x1f600, 0x65e5);
    expect(labels(segments(utf8(text)))).toBe(text);
  });

  it('cuts after the given number of characters and says how many bytes are hidden', () => {
    expect(segments(utf8('abcdef'), { maxChars: 3 })).toEqual([
      { kind: 'text', text: 'abc' },
      { kind: 'cut', hidden: 3 },
    ]);
    expect(labels(segments(utf8(`a${cp(0x200b)}bc${cp(0x20ac)}`), { maxChars: 3 }))).toBe('a[ZWSP]b[cut 4]');
  });

  it('returns no segment for no bytes', () => {
    expect(segments(b())).toEqual([]);
  });

  it('leaves no forbidden character in the text, for any byte sequence and any listed code point', () => {
    const noise = new Uint8Array(65536);
    for (let i = 0; i < noise.length; i++) noise[i] = (i * 7919 + (i >> 8)) & 0xff;
    const listed: number[] = [];
    for (const [lo, hi] of forbidden) for (let c = lo; c <= hi; c++) listed.push(c);
    const all = [...segments(noise), ...segments(utf8(cp(...listed)))];
    for (const s of all) {
      if (s.kind !== 'text') continue;
      for (const ch of s.text) expect(isForbidden(ch.codePointAt(0) ?? 0), `U+${ch.codePointAt(0)?.toString(16)}`).toBe(false);
    }
    expect(all.filter((s) => s.kind === 'mark').length).toBeGreaterThanOrEqual(listed.length);
  });
});

describe('size', () => {
  it('writes bytes exactly and larger sizes with one decimal', () => {
    expect(size(0)).toBe('0 B');
    expect(size(1023)).toBe('1023 B');
    expect(size(1024)).toBe('1.0 KiB');
    expect(size(19293798)).toBe('18.4 MiB');
    expect(size(1024 ** 3)).toBe('1.0 GiB');
  });
});

describe('clipboardText', () => {
  it('copies plain text, tabs and line endings as they are', () => {
    expect(clipboardText(utf8('Host: a\r\n\tb\n'))).toEqual({ text: 'Host: a\r\n\tb\n', escaped: false });
  });

  it('escapes controls, invisible characters and invalid bytes and says so', () => {
    const bytes = new Uint8Array([0x61, 0x1b, 0x5b, ...utf8(cp(0x202e, 0x200b)), 0xff]);
    expect(clipboardText(bytes)).toEqual({ text: 'a\\u{1B}[\\u{202E}\\u{200B}\\xff', escaped: true });
  });
});

describe('plainText', () => {
  it('returns text only when every character shows as itself', () => {
    expect(plainText(utf8("curl -X 'GET' --url 'http://a/' 日本"))).toBe("curl -X 'GET' --url 'http://a/' 日本");
    expect(plainText(new Uint8Array())).toBe('');
    for (const hostile of ['a\tb', 'a\nb', 'a\rb', '\x1b]52;c;eA==\x07', 'a\u202eb', 'a\u200bb', 'a\u00a0b', 'a\u2028b', 'a\ufeff', 'a\u{e0041}', 'a\u0085', 'a\x7f']) {
      expect(plainText(utf8(hostile))).toBeNull();
    }
    expect(plainText(new Uint8Array([0x61, 0xff]))).toBeNull();
    expect(plainText(new Uint8Array([0x61, 0x00]))).toBeNull();
  });
});

// The analysis of the server reads the same file: every character it reports
// as hidden text, the UI marks.
describe('hidden text shared with the analysis', () => {
  const ranges = (rs: string[]) =>
    rs.flatMap((r) => {
      const [lo = '', hi = ''] = r.split('-');
      const out: number[] = [];
      for (let cp = parseInt(lo, 16); cp <= parseInt(hi, 16); cp++) out.push(cp);
      return out;
    });

  it('marks every code point of each class', () => {
    expect(Object.keys(hiddenText.classes).sort()).toEqual(['bidi_control', 'tag_characters', 'zero_width']);
    for (const cp of ranges(hiddenText.classes.bidi_control)) expect(mark(cp)?.[2], cp.toString(16)).toBe('bidi');
    for (const cp of ranges(hiddenText.classes.zero_width)) expect(mark(cp)?.[2], cp.toString(16)).toBe('invisible');
    for (const cp of ranges(hiddenText.classes.tag_characters)) expect(mark(cp)?.[0], cp.toString(16)).toMatch(/^TAG /);
  });

  it('marks something in every text the analysis reports', () => {
    for (const c of hiddenText.cases) {
      if (c.codes.length === 0) continue;
      expect(segments(utf8(c.text)).some((s) => s.kind === 'mark'), c.name).toBe(true);
    }
  });
});
