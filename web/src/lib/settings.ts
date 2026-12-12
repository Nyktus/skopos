// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { segments } from './bytes';

// Hints for the settings of a group, after the rules of the server. They help
// while typing; the server checks again and has the last word, so a rule the
// UI misses only means that the hint comes from the server after saving.

export const limits = {
  prefixBytes: 1024,
  hostBytes: 260,
  minLimit: 1,
  maxLimit: 10000,
  headers: 32,
  headerNameBytes: 128,
  headerValueBytes: 4096,
  bodyBytes: 64 * 1024,
} as const;

const encoder = new TextEncoder();

export function byteLength(text: string): number {
  return encoder.encode(text).length;
}

// Control and format characters (bidirectional controls, zero-width
// spaces), which would make a prefix look like another.
const invisible = /[\p{Cc}\p{Cf}]/u;

export function prefixHint(p: string): string {
  if (!p.startsWith('/')) return 'A path prefix starts with /.';
  if (byteLength(p) > limits.prefixBytes) return `A path prefix has at most ${limits.prefixBytes} bytes.`;
  if (/[?#%]/.test(p)) return 'A path prefix holds no ?, # or %. Write it decoded, as the path arrives after decoding.';
  if (invisible.test(p)) return 'The path prefix holds a control or format character, which a reader cannot see.';
  if (p.includes('//')) return 'A path prefix has no empty segments (//).';
  const trimmed = p !== '/' && p.endsWith('/') ? p.slice(0, -1) : p;
  if (trimmed.slice(1).split('/').some((s) => s === '.' || s === '..')) return 'A path prefix has no segments . or .., because paths are not cleaned before matching.';
  return '';
}

// hostHint checks the form of a host. A host with characters outside ASCII
// gets no error here but a suggestion in Punycode, see punycode below.
export function hostHint(h: string): string {
  if (h === '') return '';
  if (byteLength(h) > limits.hostBytes) return `A host has at most ${limits.hostBytes} bytes.`;
  if (/[^\x00-\x7f]/.test(h)) return 'The server accepts host names in ASCII only. Write international names in Punycode (xn--…).';
  let name = h;
  let port = '';
  if (h.startsWith('[')) {
    const end = h.indexOf(']');
    if (end < 0) return 'The host has an unclosed [.';
    name = h.slice(0, end + 1);
    port = h.slice(end + 1);
    if (!/^\[[0-9A-Fa-f:.]+\]$/.test(name)) return 'A host in brackets is an IPv6 address without zone.';
  } else {
    const colon = h.indexOf(':');
    if (colon >= 0) {
      name = h.slice(0, colon);
      port = h.slice(colon);
    }
    if (name === '') return 'The host name is empty.';
    if (!/^[A-Za-z0-9._-]+$/.test(name)) return "A host consists of letters, digits, '-', '_' and '.'.";
  }
  if (port !== '' && !/^:[1-9]\d{0,4}$/.test(port)) return 'A port is a number from 1 to 65535.';
  if (port !== '' && Number(port.slice(1)) > 65535) return 'A port is a number from 1 to 65535.';
  return '';
}

// punycode suggests the ASCII form of a host with international characters,
// as the browser itself would send it. It runs in the page, without network,
// and is only a suggestion: the processing of the URL standard also lowers
// case and maps characters such as the full-width dot, which the analyst
// should see before taking it over.
export function punycode(h: string): string | null {
  if (!/[^\x00-\x7f]/.test(h) || /[/?#@\\\s]/.test(h)) return null;
  try {
    const host = new URL(`http://${h}/`).host;
    return /^[\x21-\x7e]+$/.test(host) && host !== h ? host : null;
  } catch {
    return null;
  }
}

export function limitHint(n: number): string {
  if (!Number.isInteger(n) || n < limits.minLimit || n > limits.maxLimit) return `A limit is a whole number from ${limits.minLimit} to ${limits.maxLimit}.`;
  return '';
}

export function hasNoBody(status: number): boolean {
  return status === 204 || status === 205 || status === 304;
}

export function statusHint(n: number): string {
  if (!Number.isInteger(n) || n < 200 || n > 599) return 'A status is from 200 to 599.';
  return '';
}

// Headers that belong to the connection, which the server manages, and the
// ones that ask a client for credentials, which the capture listener never
// does.
const forbidden = new Set([
  'connection',
  'keep-alive',
  'proxy-connection',
  'te',
  'trailer',
  'transfer-encoding',
  'upgrade',
  'content-length',
  'www-authenticate',
  'proxy-authenticate',
]);

export function headerNameHint(name: string): string {
  if (name === '' || byteLength(name) > limits.headerNameBytes) return `A header name has 1 to ${limits.headerNameBytes} characters.`;
  if (!/^[!#$%&'*+\-.^_`|~0-9A-Za-z]+$/.test(name)) return 'A header name is a token: letters, digits and !#$%&\'*+-.^_`|~.';
  if (forbidden.has(name.toLowerCase())) return `The server sets no ${name} header of a group: it belongs to the connection or asks for credentials.`;
  return '';
}

export function headerValueHint(value: string): string {
  if (byteLength(value) > limits.headerValueBytes) return `A header value has at most ${limits.headerValueBytes} bytes.`;
  // Tab is the one control character a header value may hold.
  if (/[\x00-\x08\x0a-\x1f\x7f]/.test(value)) return 'A header value holds no control characters other than tab.';
  if (/^[ \t]|[ \t]$/.test(value)) return 'A header value does not start or end with white space.';
  return '';
}

// What a textarea does not keep. The value of a textarea turns CRLF and a
// lone CR into LF, and invalid UTF-8 cannot be text at all, so a body with
// either is not edited as text: it keeps its bytes until the analyst
// replaces it. NUL is kept out as well, because browsers differ in what they
// do with it in a form control.
export type BodyText = { text: string } | { reason: string };

const strict = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true });

export function bodyText(bytes: Uint8Array): BodyText {
  let text: string;
  try {
    text = strict.decode(bytes);
  } catch {
    return { reason: 'The body is not valid UTF-8.' };
  }
  if (text.includes('\r')) return { reason: 'The body holds carriage returns, which a text field would turn into line feeds.' };
  if (text.includes('\0')) return { reason: 'The body holds NUL bytes.' };
  return { text };
}

export function bodyHint(bytes: number, status: number): string {
  if (bytes > limits.bodyBytes) return 'A body has at most 64 KiB.';
  if (bytes > 0 && hasNoBody(status)) return `A response with status ${status} has no body.`;
  return '';
}

// hidden names the characters of a text that a reader cannot see in a form
// field, other than tab and line feed, each once: a value may hold them, but
// the analyst should know.
export function hidden(text: string): string[] {
  const names = new Set<string>();
  for (const s of segments(encoder.encode(text))) {
    if (s.kind === 'mark' && s.label !== 'HT' && s.label !== 'LF') names.add(s.label);
  }
  return [...names];
}
