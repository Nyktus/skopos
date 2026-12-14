// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import type { ExportRefusal } from '../api/client';

// The words for the codes of the exports. The server sends codes only; every
// sentence here is fixed and names no captured byte.

export type ExportForm = 'curl' | 'har';

const noteWords: Record<string, Record<ExportForm, string>> = {
  body_file: {
    curl: 'The body is not in the command, because it is large or holds characters a terminal would act on: the command reads it from the body download, which must lie in the folder it runs in.',
    har: '',
  },
  body_base64: {
    curl: '',
    har: 'The body is not text and stands in the file as Base64, marked with "encoding".',
  },
  body_decoded: {
    curl: 'The body was chunked: the command sends the decoded data, and curl chunks it anew.',
    har: 'The body was chunked: the file holds the decoded data.',
  },
  body_cut: {
    curl: 'Skopos stored only the first part of the body, and the command sends that part.',
    har: 'Skopos stored only the first part of the body, and the file holds that part.',
  },
  body_incomplete: {
    curl: 'The chunked framing broke off or broke: the command sends what could be decoded.',
    har: 'The chunked framing broke off or broke: the file holds what could be decoded.',
  },
  content_length: {
    curl: 'curl writes Content-Length itself, and it differs from what arrived.',
    har: '',
  },
  trailers_dropped: {
    curl: 'The trailer fields of the chunked body are left out.',
    har: 'The trailer fields of the chunked body are left out.',
  },
  trailing_dropped: {
    curl: 'The bytes after the request are left out.',
    har: 'The bytes after the request are left out.',
  },
  fields_dropped: {
    curl: 'The head had more fields than Skopos reads; the rest are left out.',
    har: 'The head had more fields than Skopos reads; the rest are left out.',
  },
  folded_joined: {
    curl: 'Folded field values are joined with single spaces.',
    har: 'Folded field values are joined with single spaces.',
  },
  proto_changed: {
    curl: 'The request line named another protocol; curl speaks HTTP/1.1.',
    har: '',
  },
  server_name: {
    curl: 'The request came over TLS with another server name (SNI), or with none; curl sends the host of the URL.',
    har: 'The request came over TLS with another server name (SNI), or with none; the file has no place for it.',
  },
  proxy_scheme: {
    curl: 'A trusted proxy reported another scheme than the connection to Skopos had; the URL keeps the scheme of the connection.',
    har: 'A trusted proxy reported another scheme than the connection to Skopos had; the URL keeps the scheme of the connection.',
  },
  host_placeholder: {
    curl: 'The request named no host that can stand in a URL, so the URL names host.invalid, which never resolves: put in the system to send it to.',
    har: 'The request named no host that can stand in a URL, so the URL names host.invalid.',
  },
  parse_error: {
    curl: 'Skopos did not read the request whole.',
    har: 'Skopos did not read the request whole.',
  },
};

// exportNotes words the notes of one form. A code the UI does not know gets
// a sentence that says only that there is more.
export function exportNotes(codes: string[], form: ExportForm): string[] {
  return codes.map((c) => noteWords[c]?.[form] || 'It also changes something this version of the page does not describe.');
}

const part = (r: ExportRefusal): string => {
  switch (r.in) {
    case 'method':
      return 'The method';
    case 'target':
      return 'The target';
    case 'proto':
      return 'The protocol';
    case 'field':
      return r.field === null ? 'A header field' : `Header field ${r.field + 1}`;
    default:
      return 'The head';
  }
};

// exportRefusal says why there is no export of a form.
export function exportRefusal(r: ExportRefusal, form: ExportForm): string {
  const what = form === 'curl' ? 'No curl command' : 'No HAR file';
  switch (r.code) {
    case 'unreadable':
      return r.in === 'field'
        ? `${what}: ${part(r).toLowerCase()} is a line without a colon.`
        : `${what}: the head is incomplete or has no request line.`;
    case 'unsafe':
      return `${what}: ${part(r).toLowerCase()} holds control characters, invisible characters or bytes that are not UTF-8, which a terminal could act on. Copy the head with escapes, or download it raw.`;
    case 'not_token':
      return `${what}: ${r.in === 'method' ? 'the method' : `the name of ${part(r).toLowerCase()}`} is not an HTTP token.`;
    case 'not_utf8':
      return `${what}: ${part(r).toLowerCase()} is not UTF-8, which HAR cannot carry as text. Download it raw.`;
    default:
      return `${what} for this request.`;
  }
}
