// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Captured bytes are shown as text, with everything that a reader could not
// see, or could misread, replaced by a visible marker: control characters,
// bidirectional controls, zero-width and other invisible characters, unusual
// spaces, tag characters and bytes that are not valid UTF-8. The text that
// remains contains none of them, so it cannot reorder or hide what follows.

export type MarkTone = 'control' | 'invisible' | 'bidi' | 'invalid';

export type Segment =
  | { kind: 'text'; text: string }
  | { kind: 'mark'; label: string; name: string; tone: MarkTone }
  | { kind: 'cut'; hidden: number };

const c0 = [
  'NUL', 'SOH', 'STX', 'ETX', 'EOT', 'ENQ', 'ACK', 'BEL', 'BS', 'HT', 'LF', 'VT', 'FF', 'CR', 'SO', 'SI',
  'DLE', 'DC1', 'DC2', 'DC3', 'DC4', 'NAK', 'SYN', 'ETB', 'CAN', 'EM', 'SUB', 'ESC', 'FS', 'GS', 'RS', 'US',
];

type Known = [label: string, name: string, tone: MarkTone];

const known = new Map<number, Known>([
  [0x7f, ['DEL', 'DELETE', 'control']],
  [0x85, ['NEL', 'NEXT LINE', 'control']],
  [0xa0, ['NBSP', 'NO-BREAK SPACE', 'invisible']],
  [0xad, ['SHY', 'SOFT HYPHEN', 'invisible']],
  [0x034f, ['CGJ', 'COMBINING GRAPHEME JOINER', 'invisible']],
  [0x061c, ['ALM', 'ARABIC LETTER MARK', 'bidi']],
  [0x115f, ['HF', 'HANGUL CHOSEONG FILLER', 'invisible']],
  [0x1160, ['HF', 'HANGUL JUNGSEONG FILLER', 'invisible']],
  [0x1680, ['OSM', 'OGHAM SPACE MARK', 'invisible']],
  [0x180e, ['MVS', 'MONGOLIAN VOWEL SEPARATOR', 'invisible']],
  [0x2000, ['NQSP', 'EN QUAD', 'invisible']],
  [0x2001, ['MQSP', 'EM QUAD', 'invisible']],
  [0x2002, ['ENSP', 'EN SPACE', 'invisible']],
  [0x2003, ['EMSP', 'EM SPACE', 'invisible']],
  [0x2004, ['3MSP', 'THREE-PER-EM SPACE', 'invisible']],
  [0x2005, ['4MSP', 'FOUR-PER-EM SPACE', 'invisible']],
  [0x2006, ['6MSP', 'SIX-PER-EM SPACE', 'invisible']],
  [0x2007, ['FSP', 'FIGURE SPACE', 'invisible']],
  [0x2008, ['PSP', 'PUNCTUATION SPACE', 'invisible']],
  [0x2009, ['THSP', 'THIN SPACE', 'invisible']],
  [0x200a, ['HSP', 'HAIR SPACE', 'invisible']],
  [0x200b, ['ZWSP', 'ZERO WIDTH SPACE', 'invisible']],
  [0x200c, ['ZWNJ', 'ZERO WIDTH NON-JOINER', 'invisible']],
  [0x200d, ['ZWJ', 'ZERO WIDTH JOINER', 'invisible']],
  [0x200e, ['LRM', 'LEFT-TO-RIGHT MARK', 'bidi']],
  [0x200f, ['RLM', 'RIGHT-TO-LEFT MARK', 'bidi']],
  [0x2028, ['LSEP', 'LINE SEPARATOR', 'control']],
  [0x2029, ['PSEP', 'PARAGRAPH SEPARATOR', 'control']],
  [0x202a, ['LRE', 'LEFT-TO-RIGHT EMBEDDING', 'bidi']],
  [0x202b, ['RLE', 'RIGHT-TO-LEFT EMBEDDING', 'bidi']],
  [0x202c, ['PDF', 'POP DIRECTIONAL FORMATTING', 'bidi']],
  [0x202d, ['LRO', 'LEFT-TO-RIGHT OVERRIDE', 'bidi']],
  [0x202e, ['RLO', 'RIGHT-TO-LEFT OVERRIDE', 'bidi']],
  [0x202f, ['NNBSP', 'NARROW NO-BREAK SPACE', 'invisible']],
  [0x205f, ['MMSP', 'MEDIUM MATHEMATICAL SPACE', 'invisible']],
  [0x2060, ['WJ', 'WORD JOINER', 'invisible']],
  [0x2066, ['LRI', 'LEFT-TO-RIGHT ISOLATE', 'bidi']],
  [0x2067, ['RLI', 'RIGHT-TO-LEFT ISOLATE', 'bidi']],
  [0x2068, ['FSI', 'FIRST STRONG ISOLATE', 'bidi']],
  [0x2069, ['PDI', 'POP DIRECTIONAL ISOLATE', 'bidi']],
  [0x3000, ['IDSP', 'IDEOGRAPHIC SPACE', 'invisible']],
  [0x3164, ['HF', 'HANGUL FILLER', 'invisible']],
  [0xfeff, ['ZWNBSP', 'ZERO WIDTH NO-BREAK SPACE (BYTE ORDER MARK)', 'invisible']],
  [0xffa0, ['HF', 'HALFWIDTH HANGUL FILLER', 'invisible']],
  [0xfffd, ['FFFD', 'REPLACEMENT CHARACTER, sent as such', 'invisible']],
]);

// Further ranges that Unicode lists as default ignorable, or that render as
// nothing: invisible operators, deprecated format characters, Khmer inherent
// vowels, shorthand format controls, interlinear annotation and the
// unassigned rest of the tag block.
const ignorable: [number, number][] = [
  [0x17b4, 0x17b5],
  [0x2061, 0x2065],
  [0x206a, 0x206f],
  [0xfff0, 0xfffb],
  [0x1bca0, 0x1bca3],
  [0x1d173, 0x1d17a],
  [0xe0080, 0xe00ff],
  [0xe01f0, 0xe0fff],
];

function hex(cp: number): string {
  return cp.toString(16).toUpperCase().padStart(4, '0');
}

// mark returns the marker for a code point, or null when the code point is
// shown as itself.
export function mark(cp: number): Known | null {
  if (cp < 0x20) {
    const name = c0[cp] ?? `U+${hex(cp)}`;
    return [name, `${name} (U+${hex(cp)})`, 'control'];
  }
  const k = known.get(cp);
  if (k) {
    return [k[0], `${k[1]} (U+${hex(cp)})`, k[2]];
  }
  if (cp >= 0x80 && cp <= 0x9f) {
    return [`U+${hex(cp)}`, `C1 CONTROL (U+${hex(cp)})`, 'control'];
  }
  if (ignorable.some(([lo, hi]) => cp >= lo && cp <= hi)) {
    return [`U+${hex(cp)}`, `INVISIBLE CHARACTER (U+${hex(cp)})`, 'invisible'];
  }
  if (cp >= 0xfe00 && cp <= 0xfe0f) {
    return [`VS${cp - 0xfe00 + 1}`, `VARIATION SELECTOR-${cp - 0xfe00 + 1} (U+${hex(cp)})`, 'invisible'];
  }
  if (cp >= 0xe0100 && cp <= 0xe01ef) {
    return [`VS${cp - 0xe0100 + 17}`, `VARIATION SELECTOR-${cp - 0xe0100 + 17} (U+${hex(cp)})`, 'invisible'];
  }
  // Tag characters mirror ASCII invisibly and can smuggle text past a
  // reader; the marker names the letter each one stands for.
  if (cp >= 0xe0000 && cp <= 0xe007f) {
    const ascii = cp - 0xe0000;
    const letter = ascii > 0x20 && ascii < 0x7f ? String.fromCharCode(ascii) : `U+${hex(cp)}`;
    return [`TAG ${letter}`, `TAG CHARACTER (U+${hex(cp)})`, 'invisible'];
  }
  if ((cp >= 0xfdd0 && cp <= 0xfdef) || (cp & 0xfffe) === 0xfffe) {
    return [`U+${hex(cp)}`, `NONCHARACTER (U+${hex(cp)})`, 'invisible'];
  }
  return null;
}

// next decodes one UTF-8 sequence at i and returns its code point and length,
// or null when the byte at i does not start a valid sequence. Overlong forms,
// surrogates and code points beyond U+10FFFF are invalid.
function next(b: Uint8Array, i: number): [cp: number, len: number] | null {
  const b0 = b[i];
  if (b0 === undefined) return null;
  if (b0 < 0x80) return [b0, 1];
  let len: number;
  let lo = 0x80;
  let hi = 0xbf;
  if (b0 >= 0xc2 && b0 <= 0xdf) len = 2;
  else if (b0 >= 0xe0 && b0 <= 0xef) {
    len = 3;
    if (b0 === 0xe0) lo = 0xa0;
    if (b0 === 0xed) hi = 0x9f;
  } else if (b0 >= 0xf0 && b0 <= 0xf4) {
    len = 4;
    if (b0 === 0xf0) lo = 0x90;
    if (b0 === 0xf4) hi = 0x8f;
  } else return null;
  if (i + len > b.length) return null;
  const b1 = b[i + 1];
  if (b1 === undefined || b1 < lo || b1 > hi) return null;
  let cp = b0 & (0xff >> (len + 1));
  cp = (cp << 6) | (b1 & 0x3f);
  for (let k = 2; k < len; k++) {
    const bk = b[i + k];
    if (bk === undefined || bk < 0x80 || bk > 0xbf) return null;
    cp = (cp << 6) | (bk & 0x3f);
  }
  return [cp, len];
}

export interface SegmentOptions {
  // At most this many characters and markers are returned; the rest is
  // replaced by one cut segment that says how many bytes it hides.
  maxChars?: number;
}

// segments turns bytes into text and markers. Every byte that is not part of
// a valid UTF-8 sequence becomes a marker of its own, so that nothing is
// silently replaced.
export function segments(bytes: Uint8Array, options: SegmentOptions = {}): Segment[] {
  const max = options.maxChars ?? Infinity;
  const out: Segment[] = [];
  let text = '';
  let count = 0;
  const flush = () => {
    if (text) out.push({ kind: 'text', text });
    text = '';
  };
  let i = 0;
  while (i < bytes.length) {
    if (count >= max) {
      flush();
      out.push({ kind: 'cut', hidden: bytes.length - i });
      return out;
    }
    const seq = next(bytes, i);
    if (!seq) {
      flush();
      const b = (bytes[i] ?? 0).toString(16).toUpperCase().padStart(2, '0');
      out.push({ kind: 'mark', label: `\\x${b}`, name: `Byte 0x${b}, not valid UTF-8`, tone: 'invalid' });
      i += 1;
      count += 1;
      continue;
    }
    const [cp, len] = seq;
    const m = mark(cp);
    if (m) {
      flush();
      out.push({ kind: 'mark', label: m[0], name: m[1], tone: m[2] });
    } else {
      text += String.fromCodePoint(cp);
    }
    i += len;
    count += 1;
  }
  flush();
  return out;
}

const encoder = new TextEncoder();

// utf8 encodes a string; the samples and tests write bytes this way.
export function utf8(text: string): Uint8Array {
  return encoder.encode(text);
}

// size writes a byte count for people: exact below 1 KiB, one decimal above.
export function size(n: number): string {
  if (n < 1024) return `${n} B`;
  const units = ['KiB', 'MiB', 'GiB', 'TiB'];
  let v = n / 1024;
  let u = 0;
  while (v >= 1024 && u < units.length - 1) {
    v /= 1024;
    u++;
  }
  return `${v.toFixed(v < 100 ? 1 : 0)} ${units[u]}`;
}

// clipboardText prepares bytes for the clipboard, which is a way into the
// analyst's terminal and editors. Bytes that are valid UTF-8 and hold no
// control or invisible character other than tab, CR and LF are copied as
// they are. Anything else is copied with escapes, \xNN for an invalid byte
// and \u{…} for a character, and escaped says so.
export function clipboardText(bytes: Uint8Array): { text: string; escaped: boolean } {
  const plain = new Set(['HT', 'CR', 'LF']);
  let escaped = false;
  let text = '';
  let i = 0;
  while (i < bytes.length) {
    const seq = next(bytes, i);
    if (!seq) {
      text += `\\x${(bytes[i] ?? 0).toString(16).padStart(2, '0')}`;
      escaped = true;
      i += 1;
      continue;
    }
    const [cp, len] = seq;
    const m = mark(cp);
    if (m && !plain.has(m[0])) {
      text += `\\u{${cp.toString(16).toUpperCase()}}`;
      escaped = true;
    } else {
      text += String.fromCodePoint(cp);
    }
    i += len;
  }
  return { text, escaped };
}

// plainText returns the bytes as text when every one of them is visible as
// itself: valid UTF-8 without any character that gets a marker, tab and line
// breaks included. Otherwise it returns null. A command copied for a
// terminal must pass it, because a line break runs it and an escape sequence
// acts on the terminal.
export function plainText(bytes: Uint8Array): string | null {
  let text = '';
  let i = 0;
  while (i < bytes.length) {
    const seq = next(bytes, i);
    if (!seq || mark(seq[0])) return null;
    text += String.fromCodePoint(seq[0]);
    i += seq[1];
  }
  return text;
}
