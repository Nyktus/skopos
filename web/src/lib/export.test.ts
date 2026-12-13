// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { exportNotes, exportRefusal } from './export';

describe('export words', () => {
  it('says why there is no export, naming the part and never its bytes', () => {
    expect(exportRefusal({ code: 'unsafe', in: 'field', field: 2 }, 'curl')).toBe(
      'No curl command: header field 3 holds control characters, invisible characters or bytes that are not UTF-8, which a terminal could act on. Copy the head with escapes, or download it raw.',
    );
    expect(exportRefusal({ code: 'unsafe', in: 'target', field: null }, 'curl')).toMatch(/^No curl command: the target holds/);
    expect(exportRefusal({ code: 'not_token', in: 'method', field: null }, 'curl')).toBe('No curl command: the method is not an HTTP token.');
    expect(exportRefusal({ code: 'not_token', in: 'field', field: 0 }, 'curl')).toBe('No curl command: the name of header field 1 is not an HTTP token.');
    expect(exportRefusal({ code: 'unreadable', in: 'field', field: 4 }, 'curl')).toBe('No curl command: header field 5 is a line without a colon.');
    expect(exportRefusal({ code: 'unreadable', in: 'head', field: null }, 'har')).toBe('No HAR file: the head is incomplete or has no request line.');
    expect(exportRefusal({ code: 'not_utf8', in: 'proto', field: null }, 'har')).toBe('No HAR file: the protocol is not UTF-8, which HAR cannot carry as text. Download it raw.');
    expect(exportRefusal({ code: '<img src=x>', in: 'field', field: 1 }, 'har')).toBe('No HAR file for this request.');
  });

  it('words notes per form, and an unknown code without repeating it', () => {
    expect(exportNotes(['body_decoded'], 'curl')).toEqual(['The body was chunked: the command sends the decoded data, and curl chunks it anew.']);
    expect(exportNotes(['body_decoded'], 'har')).toEqual(['The body was chunked: the file holds the decoded data.']);
    const unknown = exportNotes(['<b>new</b>', 'body_base64'], 'curl');
    expect(unknown).toHaveLength(2);
    expect(unknown.join(' ')).not.toContain('<b>');
  });
});
