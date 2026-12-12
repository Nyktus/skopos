// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { utf8 } from './bytes';
import { bodyHint, bodyText, headerNameHint, headerValueHint, hidden, hostHint, limitHint, prefixHint, punycode, statusHint } from './settings';

const cp = (...xs: number[]) => String.fromCodePoint(...xs);

describe('settings hints', () => {
  it('follows the rules of the server for path prefixes', () => {
    for (const ok of ['/', '/hooks', '/hooks/', '/a/b.c', '/ä', '/a..b']) expect(prefixHint(ok), ok).toBe('');
    for (const bad of ['', 'hooks', '/a?b', '/a#b', '/a%41', '/a//b', '/a/./b', '/a/..', '/..', `/a${cp(0x202e)}`, `/a${cp(0x200b)}`, '/a\tb', `/${'x'.repeat(1024)}`]) {
      expect(prefixHint(bad), JSON.stringify(bad)).not.toBe('');
    }
  });

  it('follows the rules of the server for hosts', () => {
    for (const ok of ['', 'example.net', 'a_b.example.net:8080', '10.0.0.1', '[2001:db8::1]', '[2001:db8::1]:443', 'example.net.']) expect(hostHint(ok), ok).toBe('');
    for (const bad of ['exa mple.net', 'a/b', ':80', 'a:0', 'a:080', 'a:65536', 'a:x', '[2001:db8::1', '[x]', `a${cp(0x200b)}.net`]) {
      expect(hostHint(bad), bad).not.toBe('');
    }
  });

  it('points a host with international characters to Punycode and suggests it', () => {
    expect(hostHint('bücher.example')).toMatch(/Punycode/);
    expect(punycode('bücher.example')).toBe('xn--bcher-kva.example');
    expect(punycode('Bücher.example:8080')).toBe('xn--bcher-kva.example:8080');
    expect(punycode('example.net')).toBeNull();
    expect(punycode('bücher.example/path')).toBeNull();
    expect(punycode('user@bücher.example')).toBeNull();
  });

  it('checks limit and status as whole numbers in their range', () => {
    expect(limitHint(1)).toBe('');
    expect(limitHint(10000)).toBe('');
    for (const bad of [0, 10001, 2.5, Number.NaN]) expect(limitHint(bad)).not.toBe('');
    expect(statusHint(204)).toBe('');
    for (const bad of [199, 600, 200.5, Number.NaN]) expect(statusHint(bad)).not.toBe('');
  });

  it('refuses headers that belong to the connection or ask for credentials, in any case', () => {
    expect(headerNameHint('Content-Type')).toBe('');
    for (const bad of ['Connection', 'transfer-encoding', 'Content-Length', 'WWW-Authenticate', 'Proxy-Authenticate', 'TE', 'Keep-Alive', 'Upgrade', 'Trailer', 'Proxy-Connection']) {
      expect(headerNameHint(bad), bad).toMatch(/sets no/);
    }
    for (const bad of ['', 'X A', 'X:A', 'Ä', 'x'.repeat(129)]) expect(headerNameHint(bad), bad).not.toBe('');
  });

  it('allows tab in a header value and nothing else below space', () => {
    expect(headerValueHint('a\tb')).toBe('');
    expect(headerValueHint('')).toBe('');
    for (const bad of ['a\nb', 'a\rb', 'a\0b', 'a\x7fb', ' a', 'a\t', 'x'.repeat(4097)]) expect(headerValueHint(bad), JSON.stringify(bad)).not.toBe('');
  });

  it('keeps 204, 205 and 304 without a body and bodies within 64 KiB', () => {
    expect(bodyHint(0, 204)).toBe('');
    expect(bodyHint(1, 204)).not.toBe('');
    expect(bodyHint(1, 205)).not.toBe('');
    expect(bodyHint(1, 304)).not.toBe('');
    expect(bodyHint(65536, 200)).toBe('');
    expect(bodyHint(65537, 200)).not.toBe('');
  });

  it('names characters a reader cannot see, but not tab and line feed', () => {
    expect(hidden('a\tb\nc')).toEqual([]);
    expect(hidden(`a${cp(0x200b)}b${cp(0x202e)}${cp(0x200b)}`)).toEqual(['ZWSP', 'RLO']);
  });
});

describe('body as text', () => {
  it('edits valid UTF-8 as text, a byte order mark included', () => {
    expect(bodyText(utf8('{"ok":true}\n'))).toEqual({ text: '{"ok":true}\n' });
    expect(bodyText(new Uint8Array([0xef, 0xbb, 0xbf, 0x41]))).toEqual({ text: '﻿A' });
    expect(utf8('﻿A')).toEqual(new Uint8Array([0xef, 0xbb, 0xbf, 0x41]));
  });

  it('keeps bytes that a text field would change', () => {
    expect(bodyText(utf8('a\r\nb'))).toHaveProperty('reason');
    expect(bodyText(utf8('a\rb'))).toHaveProperty('reason');
    expect(bodyText(utf8('a\0b'))).toHaveProperty('reason');
    expect(bodyText(new Uint8Array([0x41, 0xff]))).toHaveProperty('reason');
    expect(bodyText(new Uint8Array([0xed, 0xa0, 0x80]))).toHaveProperty('reason');
  });
});
