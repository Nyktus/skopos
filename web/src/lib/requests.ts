// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

import type { Anomaly, BodyMode, BodyPart, CapturedRequest, Decompressed, Field, Finding, Matches, ProxyReport, RequestSummary, Span } from '../api/client';
import { bodyPath, harPath, rawPath } from '../api/client';
import type { ByteMark, GalleyLine, MarginNote, MarkKind, RequestDetail, RequestSlip } from '../model';
import { alarmKinds } from '../model';
import { segments, size } from './bytes';
import { exportNotes, exportRefusal } from './export';

// Turning answers of the API into what the request views show. Captured
// values stay bytes; the notes are Skopos's own words and never contain
// captured data.

// The length of a page of the list of requests.
export const pageSize = 100;

// The most requests one list request asks for, the limit of the API; a
// check of the requests the list holds reads them in pages of this size.
export const heldCheckPage = 1000;

// The preview of a body: no more is loaded for the detail of a request.
export const previewBytes = 64 * 1024;

// The words for each anomaly the API reports. title is short; text explains.
const anomalyWords: Record<string, { kind: MarkKind; title: string; text: (a: Anomaly) => string }> = {
  head_incomplete: { kind: 'cut', title: 'Head incomplete.', text: () => 'The head ended before its empty line; everything that was read is shown.' },
  leading_empty_lines: {
    kind: 'differs',
    title: 'Empty lines first.',
    text: (a) => `${a.count} empty ${a.count === 1 ? 'line' : 'lines'} before the request line; servers differ in whether they skip them.`,
  },
  bare_lf: { kind: 'conflict', title: 'Bare line feed.', text: () => 'The line ends with LF alone, not CR LF.' },
  obs_fold: { kind: 'differs', title: 'Folded field.', text: () => 'The value goes on in an indented line (obsolete line folding); servers join or refuse it.' },
  field_without_colon: { kind: 'differs', title: 'No colon.', text: () => 'The line has no colon, so it is not a valid field.' },
  space_before_colon: { kind: 'differs', title: 'White space before the colon.', text: () => 'Servers disagree whether it belongs to the name; many refuse the request.' },
  fields_dropped: { kind: 'cut', title: 'Fields not read.', text: (a) => `${a.count} ${a.count === 1 ? 'field' : 'fields'} beyond the limit of the parser; Raw shows every byte.` },
  duplicate_host: { kind: 'duplicate', title: 'Host sent twice.', text: () => 'Servers and proxies may each take a different one.' },
  duplicate_content_length: { kind: 'duplicate', title: 'Content-Length sent twice.', text: () => 'Servers and proxies may each take a different one.' },
  duplicate_transfer_encoding: { kind: 'duplicate', title: 'Transfer-Encoding sent twice.', text: () => 'Servers and proxies may combine or pick them differently.' },
  content_length_with_transfer_encoding: {
    kind: 'conflict',
    title: 'Both framings sent.',
    text: () => 'Content-Length together with Transfer-Encoding; the chunked framing wins.',
  },
  transfer_encoding_ignored: { kind: 'differs', title: 'Transfer-Encoding ignored.', text: () => 'Before HTTP/1.1, the body is framed by Content-Length.' },
  chunk_extension: { kind: 'differs', title: 'Chunk extensions.', text: (a) => `${a.count} chunk size ${a.count === 1 ? 'line carries' : 'lines carry'} an extension.` },
  chunked_trailer_fields: { kind: 'differs', title: 'Trailer fields.', text: (a) => `${a.count} ${a.count === 1 ? 'field' : 'fields'} after the last chunk.` },
  chunked_malformed: { kind: 'conflict', title: 'Chunked framing broken.', text: () => 'The decoded view ends where the framing broke.' },
  content_encoding_unsupported: { kind: 'differs', title: 'Not decompressed.', text: () => 'Skopos does not undo what Content-Encoding says; the facts above say why.' },
  content_encoding_malformed: { kind: 'conflict', title: 'Compressed data broken.', text: () => 'The body does not decompress to its end as Content-Encoding says.' },
  body_truncated: { kind: 'cut', title: 'Body cut.', text: () => 'Only part of the body was stored.' },
  trailing_bytes: { kind: 'differs', title: 'Bytes after the request.', text: () => 'More bytes arrived after the request; Raw shows them.' },
  request_rejected: { kind: 'conflict', title: 'Not read whole.', text: () => 'Skopos could not read the request whole.' },
};

// The tags, in the order of the server: a name for a fixed set of codes of
// findings and anomalies, which the server assigns. The name always stands
// beside the colour; the text says what the tag covers.
export interface TagInfo {
  id: string;
  name: string;
  text: string;
  // A tag of a newer server, which this UI has no colour for.
  known: boolean;
}

export const tagList: readonly TagInfo[] = [
  { id: 'injection', name: 'Injection', text: 'Markers of SQL, script, template, shell, line break or Log4j injection.' },
  { id: 'path_probe', name: 'Path probe', text: 'Path traversal, or a path that scanners request to find exposed files and admin pages.' },
  { id: 'scanner', name: 'Scanner', text: 'A scanner that names itself, or a domain of an out-of-band testing service.' },
  { id: 'hidden_text', name: 'Hidden text', text: 'Tag characters, bidirectional controls, or zero-width characters inside a word.' },
  { id: 'header_spoofing', name: 'Spoofed header', text: 'A field that overrides the path or method, or a forwarding field from a peer that is no trusted proxy.' },
  { id: 'credentials', name: 'Credentials', text: 'A JSON Web Token or Basic credentials.' },
  { id: 'weak_tls', name: 'Weak TLS', text: 'An old version of TLS or a weak cipher suite was negotiated.' },
  { id: 'smuggling', name: 'Framing conflict', text: 'Fields or bytes that servers and proxies may frame differently, the ground of request smuggling.' },
  { id: 'malformed', name: 'Malformed', text: 'Line endings or fields that servers read differently or refuse, or a request Skopos could not read whole.' },
  { id: 'compression', name: 'Compression', text: 'A compression bomb, or a body that does not decompress as its Content-Encoding says.' },
  { id: 'obfuscated', name: 'Obfuscated', text: 'Percent-encoding that hides what a value says.' },
  { id: 'encoded', name: 'Encoded', text: 'Base64, hex, a hash, or bytes that look random.' },
  { id: 'incomplete', name: 'Incomplete', text: 'Skopos did not keep, read or analyze all of the request.' },
].map((t) => ({ ...t, known: true }));

// tagClass names the class that gives an element the colour of a tag. Only
// IDs of the list become part of a class name.
export function tagClass(id: string): string {
  return tagList.some((t) => t.id === id) ? `tag-color--${id}` : 'tag-color--unknown';
}

// tagInfo returns the words of a tag; a tag of a newer server shows its ID.
export function tagInfo(id: string): TagInfo {
  return tagList.find((t) => t.id === id) ?? { id, name: id, text: 'A tag of a newer version of Skopos.', known: false };
}

// The words for each finding of the analysis. Every sentence is fixed; the
// variant only picks one, and an unknown code or variant gets a sentence
// that names no captured byte.
const scannerNames: Record<string, string> = {
  sqlmap: 'sqlmap',
  nikto: 'Nikto',
  nmap: 'Nmap',
  masscan: 'masscan',
  zgrab: 'ZGrab',
  nuclei: 'Nuclei',
  gobuster: 'Gobuster',
  dirbuster: 'DirBuster',
  ffuf: 'ffuf',
  wpscan: 'WPScan',
  acunetix: 'Acunetix',
  nessus: 'Nessus',
  openvas: 'OpenVAS',
  hydra: 'Hydra',
};

const oastNames: Record<string, string> = {
  burp_collaborator: 'Burp Collaborator',
  interactsh: 'Interactsh',
  dnslog: 'DNSLog',
  canarytokens: 'Canarytokens',
};

const hashWords: Record<string, string> = {
  md5: '32 hex digits, the length of an MD5 or NTLM hash.',
  sha1: '40 hex digits, the length of a SHA-1 hash.',
  sha224: '56 hex digits, the length of a SHA-224 hash.',
  sha256: '64 hex digits, the length of a SHA-256 hash.',
  sha384: '96 hex digits, the length of a SHA-384 hash.',
  sha512: '128 hex digits, the length of a SHA-512 hash.',
  md5_crypt: 'An MD5-crypt password hash.',
  bcrypt: 'A bcrypt password hash.',
  sha256_crypt: 'A SHA-256-crypt password hash.',
  sha512_crypt: 'A SHA-512-crypt password hash.',
  argon2: 'An Argon2 password hash.',
};

const base64Words: Record<string, { title: string; text: string }> = {
  text: { title: 'Base64.', text: 'Decodes to readable text.' },
  basic_auth: { title: 'Basic credentials.', text: 'Decoded, the user name and the password, separated by a colon.' },
  gzip: { title: 'Base64.', text: 'Decodes to gzip data.' },
  zip: { title: 'Base64.', text: 'Decodes to a ZIP archive.' },
  elf: { title: 'Base64.', text: 'Decodes to an ELF executable.' },
  png: { title: 'Base64.', text: 'Decodes to a PNG image; it is shown as bytes only.' },
  pe: { title: 'Base64.', text: 'Decodes to data that starts like a Windows executable (MZ).' },
};

const percentWords: Record<string, string> = {
  double: 'Encoded twice: an escaped percent sign starts another escape. A server that decodes twice reads the value below.',
  control: 'Escaped control characters, such as NUL or a line break.',
  unreserved: 'Escaped letters, digits or punctuation that never need an escape, a common way past filters.',
};

const tlsVersionWords: Record<string, string> = {
  tls1_0: 'The connection used TLS 1.0, which Skopos accepts only when its least version was lowered.',
  tls1_1: 'The connection used TLS 1.1, which Skopos accepts only when its least version was lowered.',
};

const cipherWords: Record<string, string> = {
  rc4: 'The cipher suite uses RC4, a broken stream cipher.',
  '3des': 'The cipher suite uses 3DES, whose 64-bit blocks repeat after a few gigabytes (Sweet32).',
  rsa_kex: 'The keys were exchanged by RSA, without forward secrecy: whoever gets the key of the server reads recorded traffic.',
  cbc: 'The cipher suite uses CBC with HMAC, which old implementations got wrong in ways that leak plain text.',
};

const attackWords: Record<string, { title: string; text: string }> = {
  path_traversal: { title: 'Path traversal.', text: 'Dot-dot segments that climb out of a directory.' },
  sql_injection: { title: 'SQL injection marker.', text: 'Quotes, comments or keywords that break out of an SQL statement.' },
  xss: { title: 'Script injection marker.', text: 'Markup or script that a page would run if it showed the value unescaped.' },
  template_injection: { title: 'Template expression.', text: 'Syntax that a template engine evaluates, such as two pairs of braces.' },
  crlf_injection: { title: 'Line break injection.', text: 'An encoded CR or LF, which ends a header line early where the value is copied into a response or a log.' },
  shell_injection: { title: 'Shell command marker.', text: 'Separators, substitutions or a shell path that run a command where the value reaches a shell.' },
  probe_path: { title: 'Probe path.', text: 'A path that scanners request to find exposed files and admin pages.' },
};

// findingWords gives the mark, the title and the text of a finding.
export function findingWords(f: Finding): { kind: MarkKind; title: string; text: string } {
  const attack = attackWords[f.code];
  if (attack) return { kind: 'attack', ...attack };
  switch (f.code) {
    case 'base64': {
      const w = base64Words[f.variant] ?? { title: 'Base64.', text: 'Decodes to bytes worth a look.' };
      return { kind: 'recognized', ...w };
    }
    case 'percent_encoding':
      return { kind: 'recognized', title: 'Percent-encoding.', text: percentWords[f.variant] ?? 'Escapes that hide what the value says.' };
    case 'hex':
      return { kind: 'recognized', title: 'Hex block.', text: 'Hex digits that decode to bytes.' };
    case 'hash':
      return { kind: 'recognized', title: 'Hash.', text: hashWords[f.variant] ?? 'The form of a hash.' };
    case 'jwt':
    case 'jwt_alg_none':
      return f.variant === 'alg_none' || f.code === 'jwt_alg_none'
        ? { kind: 'attack', title: 'Unsigned JSON Web Token.', text: 'The header names the algorithm none: a server that accepts it accepts any payload. Skopos never checks a signature.' }
        : { kind: 'recognized', title: 'JSON Web Token.', text: 'Header and payload follow, decoded. Skopos never checks the signature.' };
    case 'jwt_header':
      return { kind: 'recognized', title: 'Token header.', text: 'Decoded from Base64url.' };
    case 'jwt_payload':
      return { kind: 'recognized', title: 'Token payload.', text: 'Decoded from Base64url.' };
    case 'high_entropy':
      return f.variant === 'body'
        ? { kind: 'recognized', title: 'Compressed or encrypted.', text: 'The bytes of the body look random, as compressed or encrypted data does.' }
        : { kind: 'recognized', title: 'High entropy.', text: 'Looks random: a key, a secret or encrypted data.' };
    case 'scanner_user_agent': {
      const name = scannerNames[f.variant];
      return { kind: 'attack', title: 'Scanner.', text: name ? `The User-Agent names ${name}.` : 'The User-Agent names a known scanner.' };
    }
    case 'oast_domain': {
      const name = oastNames[f.variant];
      return {
        kind: 'attack',
        title: 'Callback domain.',
        text: `A domain of ${name ?? 'an out-of-band testing service'}: a server that resolves it proves that the payload ran. Skopos never resolves it.`,
      };
    }
    case 'log4shell':
      return f.variant === 'jndi'
        ? { kind: 'attack', title: 'Log4Shell.', text: 'A Log4j JNDI lookup, which makes a vulnerable logger load code from the address it names.' }
        : { kind: 'attack', title: 'Log4j lookup.', text: 'A Log4j lookup that reads data from the server or hides a JNDI lookup.' };
    case 'compression_ratio':
      return { kind: 'attack', title: 'Compression bomb.', text: 'The body expands to 100 times its compressed size or more, which exhausts a server that decompresses without a limit.' };
    case 'analysis_partial':
      return {
        kind: 'cut',
        title: 'Analyzed in part.',
        text: f.in === 'body_decompressed'
          ? 'The body was decompressed only up to the limit of Skopos; what lies beyond was not searched for findings.'
          : 'Only the first 1 MiB of the body was searched for findings.',
      };
    case 'analysis_failed':
      return { kind: 'conflict', title: 'Analysis failed.', text: 'A detector failed on this request, so it shows no findings. The bytes are all there.' };
    case 'tag_characters':
      return {
        kind: 'attack',
        title: 'Hidden tag characters.',
        text: 'Invisible characters that each stand for an ASCII character, which pass a reader or a filter unseen. The text they spell follows, decoded.',
      };
    case 'bidi_control':
      return {
        kind: 'attack',
        title: 'Bidirectional control.',
        text: 'Overrides, embeddings or isolates that change the order in which text is shown, so that it reads other than it is. Skopos shows them as marks in the order received.',
      };
    case 'zero_width':
      return { kind: 'recognized', title: 'Zero-width character.', text: 'An invisible character inside a word, which splits the word for a filter while it reads the same.' };
    case 'override_header':
      return {
        kind: 'recognized',
        title: 'Override field.',
        text: 'Asks a server behind a proxy to take another path or method than the request line, which gets past rules of the proxy.',
      };
    case 'forwarding_untrusted':
      return { kind: 'untrusted', title: 'Not believed.', text: 'The peer is no trusted proxy; shown as data only.' };
    case 'tls_old_version':
      return { kind: 'recognized', title: 'Old TLS version.', text: tlsVersionWords[f.variant] ?? 'The connection used a version of TLS before 1.2.' };
    case 'tls_weak_cipher':
      return { kind: 'recognized', title: 'Weak cipher suite.', text: cipherWords[f.variant] ?? 'The negotiated cipher suite is weak.' };
    case 'basic_auth':
      return { kind: 'recognized', title: 'Basic credentials.', text: 'Decoded, the user name and the password, separated by a colon.' };
    default:
      return { kind: 'recognized', title: 'Pattern.', text: `Reported as ${f.code}.` };
  }
}

// The codes of findings a list can be filtered by, with the title of their
// note. Findings that only stand inside another (the parts of a token) are
// filtered by the finding they belong to.
const findingCodes = [
  'path_traversal', 'sql_injection', 'xss', 'template_injection', 'shell_injection', 'crlf_injection', 'log4shell',
  'probe_path', 'scanner_user_agent', 'oast_domain', 'tag_characters', 'bidi_control', 'zero_width', 'override_header',
  'forwarding_untrusted', 'compression_ratio', 'jwt_alg_none', 'jwt', 'basic_auth', 'tls_old_version', 'tls_weak_cipher',
  'base64', 'percent_encoding', 'hex', 'hash', 'high_entropy', 'analysis_partial', 'analysis_failed',
];

export interface CodeChoice {
  code: string;
  title: string;
}

function untitled(title: string): string {
  return title.replace(/\.$/, '');
}

// A finding with nothing but its code, for words that do not depend on the
// rest.
function bareFinding(code: string): Finding {
  return { code, variant: '', in: '', range: null, parent: null, decoded: null, decodedSize: 0, truncated: false };
}

export const findingChoices: CodeChoice[] = findingCodes.map((code) => ({
  code,
  title: untitled(findingWords(bareFinding(code)).title),
}));

export function findingTitle(code: string): string {
  return findingChoices.find((c) => c.code === code)?.title ?? code;
}

// Codes whose decoded bytes are the value they were found in once it is
// percent-decoded, rather than an encoding of their own.
const decodedForm = new Set([...Object.keys(attackWords), 'log4shell', 'oast_domain', 'scanner_user_agent']);

// findingNote writes the note of one finding; where says where it is, for
// a note without a line.
function findingNote(f: Finding, where: string): MarginNote {
  const w = findingWords(f);
  let text = w.text;
  if (f.decoded !== null && decodedForm.has(f.code)) text += ' It shows once the value is percent-decoded.';
  text += where;
  if (f.decoded !== null && f.truncated) text += ` Showing the first ${size(f.decoded.length)} of ${size(f.decodedSize)} decoded.`;
  if (f.decoded === null && f.truncated) text += ` ${size(f.decodedSize)} decoded, not shown: the request holds too many decoded bytes.`;
  const note: MarginNote = { kind: w.kind, title: w.title, text };
  if (f.decoded !== null) note.decoded = f.decoded;
  if (f.in === 'decoded') note.inner = true;
  return note;
}

// The parts of the body a finding can be in, as the notes name them.
const bodyParts: Record<string, string> = {
  body: 'body',
  body_decoded: 'decoded body',
  body_decompressed: 'decompressed body',
};

// The part of the body each form of the body view shows.
const partOfMode: Record<BodyMode, string> = { received: 'body', decoded: 'body_decoded', decompressed: 'body_decompressed' };

// aboutWhole tells a finding about a body as a whole, whose place says
// nothing and whose mark would cover every byte.
function aboutWhole(f: Finding): boolean {
  return f.code === 'analysis_partial' || f.code === 'compression_ratio' || (f.code === 'high_entropy' && f.variant === 'body');
}

// A note that stands for several findings of one kind on one line or in
// the body: how many, and where the first one is.
interface Merged {
  note: MarginNote;
  count: number;
  base: string;
  first: number;
}

// placeFindings puts the notes of findings about the head beside their
// lines and returns the notes about the body and the rest. A finding in
// decoded bytes follows the note of the finding it was found in; findings
// of one kind on one line, or in the body, share one note.
export function placeFindings(lines: GalleyLine[], findings: Finding[], dropped: number): MarginNote[] {
  const rest: MarginNote[] = [];
  // Where the note of each finding went: the notes of a line, or rest.
  const home: (MarginNote[] | undefined)[] = [];
  const merged = new Map<string, Merged>();
  const lineOf = (offset: number) => lines.findIndex((l) => offset >= l.start && offset <= l.end + (l.terminator === 'crlf' ? 1 : 0));
  findings.forEach((f, i) => {
    if (f.in === 'decoded' && f.parent !== null) {
      const list = home[f.parent] ?? rest;
      list.push(findingNote(f, f.range ? ` At byte ${f.range[0]} of the decoded bytes above.` : ''));
      home[i] = list;
      return;
    }
    // A finding with nothing of its own to show can share a note.
    const lone = f.decoded === null && !f.truncated && !findings.some((g) => g.parent === i);
    const line = f.in === 'head' && f.range ? lines[lineOf(f.range[0])] : undefined;
    if (line && f.range) {
      const from = Math.max(f.range[0], line.start);
      const to = Math.min(f.range[1], line.end);
      const part = from < to && (from > line.start || to < line.end);
      const key = `line ${line.start} ${f.code} ${f.variant}`;
      const same = lone ? merged.get(key) : undefined;
      if (same) {
        same.count++;
        if (part) (same.note.more ??= []).push([from, to]);
        same.note.text = `${same.base} Found ${same.count} times on this line.`;
      } else {
        const note = findingNote(f, '');
        if (part) note.range = [from, to];
        line.notes.push(note);
        if (lone) merged.set(key, { note, count: 1, base: note.text, first: from });
      }
      home[i] = line.notes;
      return;
    }
    const body = bodyParts[f.in];
    if (body && f.range && !aboutWhole(f)) {
      const key = `${f.in} ${f.code} ${f.variant}`;
      const same = lone ? merged.get(key) : undefined;
      if (same) {
        same.count++;
        same.note.text = `${same.base} Found ${same.count} times in the ${body}, first at byte ${same.first}.`;
      } else {
        const note = findingNote(f, ` At byte ${f.range[0]} of the ${body}.`);
        rest.push(note);
        if (lone) merged.set(key, { note, count: 1, base: findingNote(f, '').text, first: f.range[0] });
      }
      home[i] = rest;
      return;
    }
    rest.push(findingNote(f, ''));
    home[i] = rest;
  });
  if (dropped > 0) {
    rest.push({ kind: 'cut', title: 'More findings.', text: `${dropped} more ${dropped === 1 ? 'finding is' : 'findings are'} not shown; the analysis reports at most 200 for a request.` });
  }
  return rest;
}

// findingMarks lists the ranges of findings in one part, shifted by base
// and cut to the length of what a view shows. A finding about a whole body
// marks nothing, because it would mark every byte.
export function findingMarks(findings: Finding[], part: string, base: number, length: number): ByteMark[] {
  const marks: ByteMark[] = [];
  for (const f of findings) {
    if (f.in !== part || !f.range || aboutWhole(f)) continue;
    const from = base + f.range[0];
    const to = Math.min(base + f.range[1], length);
    if (from < to) marks.push({ range: [from, to], alarm: alarmKinds.includes(findingWords(f).kind) });
  }
  return marks;
}

// Why a body was not decompressed, or not to its end.
const decompressWords: Record<string, string> = {
  output_limit: 'Skopos decompresses at most 1 MiB; there is more.',
  input_limit: 'Skopos reads only about 1 MiB of compressed data; there is more.',
  body_cut: 'Only part of the body was stored, so the end is missing.',
  truncated: 'The compressed data ends early.',
  malformed: 'The data breaks the format, or its checksum is wrong.',
  trailing_data: 'More bytes follow the end of the compressed data; they are in the body before decompression.',
  failed: 'The decoder of Skopos failed on this data.',
  unknown_coding: 'Content-Encoding names a coding that Skopos does not undo.',
  too_many_codings: 'Content-Encoding names more than three codings, so Skopos undoes none.',
  window_too_large: 'The zstd data asks for a window above 8 MiB, the limit in HTTP.',
  dictionary_needed: 'The data was compressed with a dictionary, which the request does not hold.',
};

// ratioText keeps two digits of a ratio, so that none that the server sends
// reads as 0.
function ratioText(r: number): string {
  return r < 1 ? r.toFixed(2) : r < 10 ? r.toFixed(1) : String(Math.round(r));
}

// compressionOf says what was decompressed and how much it grew, and why it
// is not the whole body. Every word is fixed or comes from the fixed lists
// of the server.
export function compressionOf(d: Decompressed | null): RequestDetail['compression'] {
  if (!d) return null;
  let reason = d.reason === null ? '' : (decompressWords[d.reason] ?? `Reported as ${d.reason}.`);
  const undone = d.stages.slice(0, d.undone);
  const first = undone[0];
  if (!first) return { facts: 'not decompressed', reason };
  if (d.undone < d.stages.length || d.reason === 'unknown_coding') reason += ' What is shown still has that coding.';
  const names = undone.map((s) => (s.form ? `${s.coding} (${s.form})` : s.coding)).join(', then ');
  const ratio = d.ratio === null ? '' : ` · ${ratioText(d.ratio)}:1`;
  return { facts: `${names} · ${size(first.in)} to ${size(d.size)}${ratio}`, reason };
}

// What the codes of a recorded request mean that Skopos could not read whole.
const parseErrorWords: Record<string, string> = {
  head_unparsed: 'The HTTP server accepted a head whose end the parser of Skopos did not find.',
  parser_panic: 'The parser of Skopos failed on this request; it was assigned to a group by what the HTTP server read.',
  chunked_malformed: 'The body broke the chunked framing; every byte after the head counts as body.',
  body_rejected: 'The HTTP server refused the framing of the body, which Skopos accepted.',
  body_incomplete: 'The connection ended or timed out before the body was complete.',
  framing_mismatch: 'The HTTP server and Skopos disagree about where the body ends.',
};

// parseErrorText says what the code of a request means; for a rejected
// request, also what the HTTP server answered.
function parseErrorText(r: RequestSummary): string {
  if (r.parseError === 'request_rejected') {
    const answer = r.responseStatus > 0 ? ` with ${r.responseStatus}` : '';
    return `The HTTP server rejected the request and answered it itself${answer}; the body was not read, and what followed the head counts as bytes after the request.`;
  }
  return parseErrorWords[r.parseError] ?? `Reported as ${r.parseError}.`;
}

export const anomalyChoices: CodeChoice[] = Object.entries(anomalyWords).map(([code, w]) => ({ code, title: untitled(w.title) }));

export function anomalyTitle(code: string): string {
  return anomalyChoices.find((c) => c.code === code)?.title ?? code;
}

function wordsOf(code: string) {
  return anomalyWords[code] ?? { kind: 'differs' as MarkKind, title: 'Structural oddity.', text: () => `Reported as ${code}.` };
}

// at writes where ranges in the body are, for notes without a line.
function at(ranges: Span[], count: number): string {
  if (ranges.length === 0) return '';
  const shown = ranges.slice(0, 5).map((r) => r[0]);
  const more = count > shown.length ? `, and ${count - shown.length} more` : '';
  return ` At byte ${shown.join(', ')} of the body${more}.`;
}

// galleyLines breaks the head into its lines where line feeds are, and
// puts every note about a part of the head beside the line it starts in.
export function galleyLines(head: Uint8Array, end: number, anomalies: Anomaly[]): { lines: GalleyLine[]; rest: MarginNote[] } {
  const stop = end > 0 ? Math.min(end, head.length) : head.length;
  const lines: GalleyLine[] = [];
  let start = 0;
  for (let i = 0; i < stop; i++) {
    if (head[i] === 0x0a) {
      const cr = i > start && head[i - 1] === 0x0d;
      lines.push({ start, end: cr ? i - 1 : i, terminator: cr ? 'crlf' : 'lf', notes: [] });
      start = i + 1;
    }
  }
  if (start < stop) lines.push({ start, end: stop, terminator: 'none', notes: [] });

  const rest: MarginNote[] = [];
  const lineOf = (offset: number) => lines.findIndex((l) => offset >= l.start && offset <= l.end + (l.terminator === 'crlf' ? 1 : 0));
  for (const a of anomalies) {
    if (a.in !== 'head') continue;
    const w = wordsOf(a.code);
    const placed = new Set<number>();
    for (const r of a.ranges) {
      const i = lineOf(r[0]);
      const line = lines[i];
      if (!line || placed.has(i)) continue;
      placed.add(i);
      const from = Math.max(r[0], line.start);
      const to = Math.min(r[1], line.end);
      // A note about a part of a line marks that part; one about the whole
      // line, or its ending, marks the line.
      const part = from < to && (from > line.start || to < line.end);
      line.notes.push({ kind: w.kind, title: w.title, text: w.text(a), ...(part ? { range: [from, to] as [number, number] } : {}) });
    }
    if (placed.size === 0 || a.count > a.ranges.length) {
      const more = placed.size === 0 ? '' : ` ${a.count - a.ranges.length} more not marked.`;
      rest.push({ kind: w.kind, title: w.title, text: `${w.text(a)}${more}` });
    }
  }
  return { lines, rest };
}

// Fields that proxies use to report a client, the same list as the analysis
// has. A field of these that Skopos did not believe gets a note, so that an
// analyst does not take a spoofed address for the client.
export const forwardingFields = [
  'forwarded', 'x-forwarded-for', 'x-forwarded-proto', 'x-forwarded-host', 'x-forwarded-port', 'x-forwarded-prefix',
  'x-forwarded-server', 'x-real-ip', 'x-client-ip', 'true-client-ip', 'cf-connecting-ip',
];

// The fields Skopos believed from a trusted proxy: the one configured and,
// with any but Forwarded, X-Forwarded-Proto and X-Forwarded-Host where the
// report holds what they said, which it does only where they were
// configured to be believed.
function believedFields(p: ProxyReport): string[] {
  if (p.header === 'forwarded') return ['forwarded'];
  return [p.header, ...(p.proto ? ['x-forwarded-proto'] : []), ...(p.host ? ['x-forwarded-host'] : [])];
}

const ascii = new TextDecoder('latin1');

// markForwarding notes every forwarding field that was not believed: all of
// them when the peer was no trusted proxy, the others when it was. Without a
// trusted proxy, the analysis reports each such field as a finding with the
// same note; a field whose finding is in the list gets no second note, but a
// finding that was cut for lack of room leaves the note of the UI.
function markForwarding(lines: GalleyLine[], head: Uint8Array, fields: Field[], proxy: ProxyReport | null, findings: Finding[]) {
  const believed = proxy ? believedFields(proxy) : [];
  const watched = proxy ? [...forwardingFields, proxy.header] : forwardingFields;
  const reported = proxy
    ? []
    : findings.filter((x) => x.code === 'forwarding_untrusted' && x.in === 'head' && x.range).map((x) => x.range?.[0]);
  for (const f of fields) {
    if (f.noColon) continue;
    const name = ascii.decode(head.subarray(f.name[0], f.name[1])).toLowerCase();
    if (!watched.includes(name) || believed.includes(name) || reported.includes(f.name[0])) continue;
    const line = lines.find((l) => f.line[0] >= l.start && f.line[0] <= l.end);
    if (!line) continue;
    const text = proxy
      ? `Skopos believes only ${believed.join(', ')} from a trusted proxy; this field is data only.`
      : 'The peer is no trusted proxy; shown as data only.';
    const v = f.value;
    const range: [number, number] | undefined = v && v[0] < v[1] && v[1] <= line.end ? [v[0], v[1]] : undefined;
    line.notes.push({ kind: 'untrusted', title: 'Not believed.', text, ...(range ? { range } : {}) });
  }
}

// detailOf builds the detail of a captured request. body is the preview as
// received; shown is the part the body view shows, in the form it shows.
// matchesIn lists the places of a search in one part, shifted by base and
// cut to the length of what a view shows.
function matchesIn(m: Matches | null, part: string, base: number, length: number): [number, number][] {
  const out: [number, number][] = [];
  for (const x of m?.matches ?? []) {
    if (x.in !== part) continue;
    const from = base + x.range[0];
    const to = Math.min(base + x.range[1], length);
    if (from < to) out.push([from, to]);
  }
  return out;
}

export function detailOf(
  c: CapturedRequest,
  group: string,
  body: BodyPart,
  shown: { part: BodyPart; mode: BodyMode },
  search: { term: string; matches: Matches } | null = null,
): RequestDetail {
  const r = c.request;
  const headEnd = c.head.length;
  const { lines, rest } = galleyLines(c.head, c.parsed.end, c.anomalies);
  const notes: MarginNote[] = [];
  const compression = compressionOf(c.body.decompressed);
  const shownPart = partOfMode[shown.mode];
  if (r.parseError) {
    notes.push({ kind: 'conflict', title: 'Not read whole.', text: parseErrorText(r) });
  }
  notes.push(...rest);
  for (const a of c.anomalies) {
    // A request that was not read whole has its note above, which says why.
    if (a.in === 'head' || a.code === 'request_rejected') continue;
    const w = wordsOf(a.code);
    let text = w.text(a);
    if (a.code === 'head_incomplete' && c.head.length < r.headSize) {
      text = `The head ended before its empty line; ${size(c.head.length)} of ${size(r.headSize)} are kept.`;
    } else if (a.code === 'content_encoding_malformed' && compression) {
      text = compression.reason;
    } else if (a.code === 'body_truncated') {
      text = `${size(r.bodyStored)} of ${r.bodySizeExact ? '' : 'at least '}${size(r.bodySize)} stored; the rest is not kept.`;
    } else if (a.code === 'trailing_bytes') {
      text = `${size(r.trailingSize)} arrived after the request${c.trailing.length < r.trailingSize ? `; the first ${size(c.trailing.length)} are kept` : ''}. Raw shows them.`;
    }
    notes.push({ kind: w.kind, title: w.title, text: text + (a.in === 'body' ? at(a.ranges, a.count) : '') });
  }
  // The path as the request was matched: percent escapes decoded. It can
  // hide what the escapes spell, such as a right-to-left override, so it is
  // shown when it differs from the target and noted when it holds anything
  // a reader cannot see.
  const target = c.parsed.target ? c.head.subarray(c.parsed.target[0], c.parsed.target[1]) : null;
  const q = target ? target.indexOf(0x3f) : -1;
  const targetPath = target && q >= 0 ? target.subarray(0, q) : target;
  const decodedPath = r.path && targetPath && !sameBytes(r.path, targetPath) ? r.path : null;
  if (decodedPath && hidden(decodedPath) && c.parsed.target) {
    const t = c.parsed.target;
    const line = lines.find((l) => t[0] >= l.start && t[0] <= l.end);
    line?.notes.push({
      kind: 'invisible',
      title: 'Hidden in the escapes.',
      text: 'Percent-decoded, the path holds characters a reader cannot see; the facts above show it decoded.',
      range: [t[0], Math.min(t[1], line.end)],
    });
  }
  markForwarding(lines, c.head, c.parsed.fields, r.proxy, c.findings);
  notes.push(...placeFindings(lines, c.findings, c.findingsDropped));
  const raw = new Uint8Array(headEnd + body.bytes.length);
  raw.set(c.head);
  raw.set(body.bytes, headEnd);
  const span = (s: Span | null) => (s ? c.head.slice(s[0], s[1]) : null);
  return {
    id: String(r.id),
    received: r.receivedAt,
    peer: r.peerAddr,
    client: r.clientAddr,
    proxy: r.proxy,
    tls: r.tls
      ? {
          version: r.tls.versionName,
          cipher: r.tls.cipherSuiteName,
          serverName: r.tls.serverName,
          alpn: c.alpn,
          ja4: r.tls.ja4,
          clientHello: c.clientHello,
        }
      : null,
    group,
    tags: r.tags,
    method: span(c.parsed.method),
    target: span(c.parsed.target),
    version: span(c.parsed.proto),
    decodedPath,
    raw,
    headEnd,
    lines,
    body: shown.part.bytes,
    bodyMarks: findingMarks(c.findings, shownPart, 0, shown.part.bytes.length),
    rawMarks: [...findingMarks(c.findings, 'head', 0, headEnd), ...findingMarks(c.findings, 'body', headEnd, raw.length)],
    search: search ? { term: search.term, count: search.matches.count, listed: search.matches.matches.length } : null,
    rawMatches: search ? [...matchesIn(search.matches, 'head', 0, headEnd), ...matchesIn(search.matches, 'body', headEnd, raw.length)] : [],
    bodyMatches: search ? matchesIn(search.matches, shownPart, 0, shown.part.bytes.length) : [],
    malformed: c.parsed.method === null,
    notes,
    trailing: c.trailing,
    sizes: { head: r.headSize, body: r.bodySize, bodyExact: r.bodySizeExact, bodyStored: r.bodyStored, trailing: r.trailingSize },
    compression,
    bodyView: {
      mode: shown.mode,
      modes: [
        'received',
        ...(c.body.framing === 'chunked' ? (['decoded'] as const) : []),
        ...(c.body.decompressed && c.body.decompressed.undone > 0 ? (['decompressed'] as const) : []),
      ],
      total: shown.part.total,
      download: r.bodyStored > 0 ? bodyPath(r.id, shown.mode) : null,
    },
    exports: exportsOf(c),
  };
}

function exportsOf(c: CapturedRequest): RequestDetail['exports'] {
  const { curl, har } = c.export;
  const id = c.request.id;
  return {
    curl: curl.command,
    curlRefused: curl.refused ? exportRefusal(curl.refused, 'curl') : null,
    curlNotes: exportNotes(curl.notes, 'curl'),
    curlBodyFile: curl.bodyFile ? bodyPath(id, curl.bodyFile === 'body_decoded' ? 'decoded' : 'received') : null,
    har: har.refused ? null : harPath(id),
    harRefused: har.refused ? exportRefusal(har.refused, 'har') : null,
    harNotes: exportNotes(har.notes, 'har'),
    raw: rawPath(id),
  };
}

function sameBytes(a: Uint8Array, b: Uint8Array): boolean {
  return a.length === b.length && a.every((x, i) => x === b[i]);
}

// hidden tells whether bytes hold anything a reader could not see.
function hidden(b: Uint8Array | null): boolean {
  return b !== null && segments(b).some((s) => s.kind === 'mark');
}

export function slipOf(r: RequestSummary, group: string): RequestSlip {
  return {
    id: String(r.id),
    received: r.receivedAt,
    group,
    method: r.method,
    target: r.target,
    size: r.headSize + r.bodySize + r.trailingSize,
    tags: r.tags,
  };
}
