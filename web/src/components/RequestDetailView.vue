<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { RouterLink } from 'vue-router';
import { clipboardText, plainText, size } from '../lib/bytes';
import { tagClass, tagInfo } from '../lib/requests';
import { stamp } from '../lib/time';
import type { BodyMode } from '../api/client';
import type { RequestDetail } from '../model';
import { alarmKinds } from '../model';
import AppIcon from './AppIcon.vue';
import ByteText from './ByteText';
import HexView from './HexView.vue';
import MarkedBytes from './MarkedBytes';
import ProofGalley from './ProofGalley.vue';
import ProofMark from './ProofMark.vue';

// One captured request: its request line as the title, where it came from,
// what Skopos noticed about it as a whole, and four views of the same
// bytes. Structured is the galley with the margin; Raw is every byte of the
// head as it arrived, and the bytes that followed; Hex is the head and body
// in hexadecimal; Body is the body as text, as received, decoded from its
// chunks or decompressed. Only the
// first part of a large body is shown; the rest is a download.
const props = defineProps<{
  request: RequestDetail;
  // The body view waits for its bytes, or could not load them.
  bodyLoading?: boolean;
  bodyError?: string;
  // A deletion is on its way or being asked about; the button waits.
  deleteBusy?: boolean;
}>();

// The view asks the page to delete; the page owns the question and the call.
const emit = defineEmits<{ bodyMode: [mode: BodyMode]; delete: [] }>();

type Tab = 'structured' | 'raw' | 'hex' | 'body';
const tabs: { id: Tab; label: string }[] = [
  { id: 'structured', label: 'Structured' },
  { id: 'raw', label: 'Raw' },
  { id: 'hex', label: 'Hex' },
  { id: 'body', label: 'Body' },
];

const tab = ref<Tab>(props.request.malformed ? 'raw' : 'structured');
const pinned = ref<{ line: number; range: [number, number] } | null>(null);
const copied = ref('');

// copy writes bytes of the request to the clipboard: as they are when that
// is safe, with escapes otherwise; the message says which.
async function copyBytes(bytes: Uint8Array, label: string) {
  const { text, escaped } = clipboardText(bytes);
  try {
    await navigator.clipboard.writeText(text);
    copied.value = escaped
      ? `Copied ${label} with escapes: it holds invisible characters or invalid bytes.`
      : `Copied ${label}, ${size(bytes.length)}.`;
  } catch {
    copied.value = 'The browser did not allow copying.';
  }
}

function copy(range: [number, number], label: string) {
  return copyBytes(props.request.raw.subarray(range[0], range[1]), label);
}

const modeLabels: Record<BodyMode, string> = { received: 'As received', decoded: 'Decoded', decompressed: 'Decompressed' };
// The word for a derived form of the body, empty for the body as received.
const derivedWord = computed(() => (props.request.bodyView.mode === 'received' ? '' : props.request.bodyView.mode));
const bodyWords = computed(() => (derivedWord.value ? `${derivedWord.value} body` : 'body'));

// The body is copied as the body view shows it, and the button says in
// which form.
function copyBody() {
  const r = props.request;
  if (derivedWord.value) {
    void copyBytes(r.body, r.body.length < r.bodyView.total ? `the first ${size(r.body.length)} of the ${bodyWords.value}` : `the ${bodyWords.value}`);
  } else {
    void copy([r.headEnd, r.raw.length], bodyCut.value ? `the first ${size(bodyShown.value)} of the body as received` : 'the body as received');
  }
}

// The curl command goes to the clipboard only as it is, and only when every
// character in it is visible: the server makes it that way, and the page
// checks again, so that nothing a terminal would act on leaves through here.
async function copyCurl() {
  const command = props.request.exports.curl;
  if (!command) return;
  const text = plainText(command);
  if (text === null) {
    copied.value = 'Not copied: the command holds characters a terminal could act on.';
    return;
  }
  try {
    await navigator.clipboard.writeText(text);
    copied.value = props.request.exports.curlBodyFile
      ? 'Copied the curl command. It reads the body from the body download; see below.'
      : 'Copied the curl command, rebuilt from the parsed head. Raw keeps every byte.';
  } catch {
    copied.value = 'The browser did not allow copying.';
  }
}

// What the exports leave out or change, and why one is missing, per form.
const exportLines = computed(() => {
  const x = props.request.exports;
  const out: { form: string; text: string; file: string | null }[] = [];
  const curl = x.curlRefused ?? x.curlNotes.join(' ');
  if (curl) out.push({ form: 'curl', text: curl, file: x.curl ? x.curlBodyFile : null });
  const har = x.harRefused ?? x.harNotes.join(' ');
  if (har) out.push({ form: 'HAR', text: har, file: null });
  return out;
});

const tabButtons: (HTMLButtonElement | null)[] = [];

watch(
  () => props.request.id,
  () => {
    tab.value = props.request.malformed ? 'raw' : 'structured';
    pinned.value = null;
    copied.value = '';
  },
);

const bodyShown = computed(() => props.request.raw.length - props.request.headEnd);
// The stored body is longer than what the page holds of it.
const bodyCut = computed(() => bodyShown.value < props.request.sizes.bodyStored);
const sizeLine = computed(() => {
  const s = props.request.sizes;
  const body = `${s.bodyExact ? '' : 'at least '}${size(s.body)}`;
  const stored = s.bodyStored < s.body || !s.bodyExact ? `, ${size(s.bodyStored)} stored` : '';
  const after = s.trailing > 0 ? ` · ${size(s.trailing)} after` : '';
  return `head ${size(s.head)} · body ${body}${stored}${after}`;
});
const bodyCopyLabel = computed(() => {
  const r = props.request;
  if (derivedWord.value) return r.body.length < r.bodyView.total ? `Copy first ${size(r.body.length)} ${derivedWord.value}` : `Copy ${bodyWords.value}`;
  if (bodyCut.value) return `Copy first ${size(bodyShown.value)}`;
  return r.bodyView.modes.length > 1 ? 'Copy body as received' : 'Copy body';
});
const canCopyBody = computed(() => (derivedWord.value ? props.request.body.length > 0 : bodyShown.value > 0));

const head = computed(() => props.request.raw.subarray(0, props.request.headEnd));

// The fingerprint links to the list of every request with the same one,
// with this request still open beside it.
const ja4Link = computed(() => {
  const fp = props.request.tls?.ja4;
  return fp ? { name: 'request', params: { id: props.request.id }, query: { ja4: fp } } : null;
});
// Each tag links to the list of every request with that tag, with this
// request still open beside it.
const tagLinks = computed(() =>
  props.request.tags.map((id) => ({ info: tagInfo(id), to: { name: 'request', params: { id: props.request.id }, query: { tag: id } } })),
);
// The client links to the list of every request from the same address.
const clientLink = computed(() => {
  const c = props.request.client;
  return c ? { name: 'request', params: { id: props.request.id }, query: { client: c } } : null;
});
// The address of the connection and its port apart, so that only the
// address links to the list: the filter is by address, not by connection.
// net/http writes a peer as "address:port", IPv6 in brackets.
const peerParts = computed(() => {
  const p = props.request.peer;
  const cut = p.lastIndexOf(':');
  if (cut <= 0) return { address: p, port: '' };
  return { address: p.slice(0, cut), port: p.slice(cut) };
});
// Why a trusted proxy's report gave no client, in fixed words.
const proxyProblem = computed(() => {
  const p = props.request.proxy;
  if (!p?.problem) return '';
  // The field follows the words, so they do not name it again.
  const words: Record<string, string> = {
    missing: 'none: the field is missing',
    invalid: 'none: an entry is no address',
    hidden: 'hidden: the entry is "unknown" or an obfuscated name',
    repeated: 'none: the field came more than once or held a list',
    too_many: 'none: more than 32 trusted proxies in a row',
    incomplete: 'none: the head was not read whole, so the field of the proxy may be missing',
  };
  return words[p.problem] ?? 'none';
});
// The field a scheme or host was read from: the element of Forwarded, or
// X-Forwarded-Proto and X-Forwarded-Host, which only a proxy that sets or
// removes them makes worth believing.
function sourceOf(part: 'proto' | 'host'): string {
  if (props.request.proxy?.header === 'forwarded') return 'forwarded';
  return part === 'proto' ? 'x-forwarded-proto' : 'x-forwarded-host';
}
const hello = computed(() => props.request.tls?.clientHello ?? null);
const helloLists = computed(() => {
  const h = hello.value;
  if (!h) return [];
  return [
    { title: 'Cipher suites', codes: h.cipherSuites },
    { title: 'Extensions', codes: h.extensions },
    { title: 'Signature algorithms', codes: h.signatureSchemes },
  ];
});
const helloSummary = computed(() => {
  const count = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`;
  return helloLists.value
    .map((l, i) => count(l.codes.length, ['cipher suite', 'extension', 'signature algorithm'][i] ?? '', ['cipher suites', 'extensions', 'signature algorithms'][i] ?? ''))
    .join(' · ');
});

// breakable cuts a raw form of JA4 or a registry name after each comma and
// underscore, where a long line may break, so that no line starts with a
// separator and a long name fills its first line. Both come from the server,
// never from captured bytes.
function breakable(form: string): string[] {
  return form.split(/(?<=[,_])/);
}

function hex(code: number): string {
  return `0x${code.toString(16).padStart(4, '0')}`;
}

const encoder = new TextEncoder();
// What the search of the list found in this request. The server counts
// every place in the head and the first 64 KiB of the body, as received and
// decoded; the views frame those they show.
const searchLine = computed(() => {
  const s = props.request.search;
  if (!s) return '';
  if (s.count === 0) return 'not found in the head or the first 64 KiB of the body.';
  const places = `${s.count} ${s.count === 1 ? 'place' : 'places'}`;
  return s.count > s.listed ? `${places}, the first ${s.listed} framed.` : `${places}, framed.`;
});
const rawLines = computed(() => {
  // The raw view breaks the head where it has line feeds and nowhere else.
  const out: { bytes: Uint8Array; end: 'crlf' | 'lf' | 'none' }[] = [];
  const h = head.value;
  let start = 0;
  for (let i = 0; i < h.length; i++) {
    if (h[i] === 0x0a) {
      const cr = i > start && h[i - 1] === 0x0d;
      out.push({ bytes: h.subarray(start, cr ? i - 1 : i), end: cr ? 'crlf' : 'lf' });
      start = i + 1;
    }
  }
  if (start < h.length) out.push({ bytes: h.subarray(start), end: 'none' });
  return out;
});

function setTabButton(el: unknown, i: number) {
  tabButtons[i] = el instanceof HTMLButtonElement ? el : null;
}

function onTabKey(event: KeyboardEvent, i: number) {
  const to = { ArrowRight: i + 1, ArrowLeft: i - 1, Home: 0, End: tabs.length - 1 }[event.key];
  if (to === undefined) return;
  event.preventDefault();
  const next = (to + tabs.length) % tabs.length;
  tab.value = tabs[next]?.id ?? 'structured';
  tabButtons[next]?.focus();
}
</script>

<template>
  <article
    class="detail"
    :aria-label="`Captured request ${request.id}`"
  >
    <header class="detail__head">
      <h1 class="detail__title">
        <template v-if="request.malformed">
          Malformed request
        </template>
        <template v-else>
          <span class="detail__method"><ByteText
            :bytes="request.method"
            :max-chars="24"
          /></span>
          <span class="detail__target"><ByteText
            :bytes="request.target"
            :max-chars="160"
          /></span>
        </template>
      </h1>
      <ul
        v-if="tagLinks.length"
        class="detail__tags"
        aria-label="Tags"
      >
        <li
          v-for="t in tagLinks"
          :key="t.info.id"
        >
          <RouterLink
            :to="t.to"
            class="tag-plaque detail__tag"
            :class="tagClass(t.info.id)"
            :title="`${t.info.text} List every request with this tag.`"
          >
            {{ t.info.name }}
          </RouterLink>
        </li>
      </ul>
      <dl class="detail__meta">
        <div>
          <dt>Request</dt><dd class="mono">
            {{ request.id }}
          </dd>
        </div>
        <div>
          <dt>Received</dt><dd>{{ stamp(request.received) }}</dd>
        </div>
        <div>
          <dt>Connection</dt><dd class="mono">
            <RouterLink
              v-if="clientLink && !request.proxy"
              :to="clientLink"
              class="detail__link detail__peer"
              title="List every request from this address"
            >{{ peerParts.address }}</RouterLink><span v-if="clientLink && !request.proxy">{{ peerParts.port }}</span>
            <template v-else>
              {{ request.peer }}
            </template>
          </dd>
        </div>
        <div v-if="request.proxy">
          <dt>Client, per proxy</dt><dd class="mono">
            <RouterLink
              v-if="clientLink"
              :to="clientLink"
              class="detail__link detail__client"
              title="List every request from this client"
            >{{ request.client }}</RouterLink>
            <template v-else>
              {{ proxyProblem }}
            </template>
            <span class="detail__via"> · {{ request.proxy.header }}</span>
          </dd>
        </div>
        <div v-if="request.proxy?.proto">
          <dt>Scheme, per proxy</dt><dd class="mono">
            {{ request.proxy.proto }}<span class="detail__via"> · {{ sourceOf('proto') }}</span>
          </dd>
        </div>
        <div v-if="request.proxy?.host">
          <dt>Host, per proxy</dt><dd class="mono">
            {{ request.proxy.host }}<span class="detail__via"> · {{ sourceOf('host') }}</span>
          </dd>
        </div>
        <div v-if="request.tls">
          <dt>TLS</dt><dd class="mono">
            {{ request.tls.version }} · {{ request.tls.cipher }}
          </dd>
        </div>
        <div v-if="request.tls">
          <dt>Server name</dt><dd class="mono">
            <ByteText
              v-if="request.tls.serverName"
              :bytes="request.tls.serverName"
              :max-chars="160"
            />
            <template v-else>
              none sent
            </template>
          </dd>
        </div>
        <div v-if="request.tls">
          <dt>ALPN offered</dt><dd class="mono">
            <template v-if="request.tls.alpn">
              <!-- The separator is text, so that a copied list keeps it. -->
              <template
                v-for="(p, i) in request.tls.alpn"
                :key="i"
              >
                <span v-if="i > 0">{{ ', ' }}</span><span class="detail__alpn"><ByteText
                  :bytes="p"
                  :max-chars="40"
                /></span>
              </template>
            </template>
            <template v-else>
              none
            </template>
          </dd>
        </div>
        <div v-if="request.tls">
          <dt>JA4</dt><dd class="mono">
            <RouterLink
              v-if="ja4Link && request.tls.ja4"
              :to="ja4Link"
              class="detail__link detail__ja4"
              title="List every request with this fingerprint"
            >{{ request.tls.ja4 }}</RouterLink>
            <template v-else>
              not computed
            </template>
          </dd>
        </div>
        <div v-if="request.decodedPath">
          <dt>Path, decoded</dt><dd class="mono">
            <ByteText
              :bytes="request.decodedPath"
              :max-chars="160"
            />
          </dd>
        </div>
        <div>
          <dt>Group</dt>
          <dd>{{ request.group }}</dd>
        </div>
        <div>
          <dt>Size</dt><dd>{{ sizeLine }}</dd>
        </div>
        <div v-if="request.compression">
          <dt>Compression</dt><dd class="detail__compression">
            {{ request.compression.facts }}{{ request.compression.reason ? `. ${request.compression.reason}` : '' }}
          </dd>
        </div>
        <div v-if="request.search">
          <dt>Search</dt><dd>
            <span class="byte-match"><ByteText
              :bytes="encoder.encode(request.search.term)"
              :max-chars="80"
            /></span> {{ searchLine }}
          </dd>
        </div>
      </dl>
      <details
        v-if="hello"
        class="detail__hello"
      >
        <summary>ClientHello: {{ helloSummary }}</summary>
        <dl class="detail__forms">
          <div>
            <dt>ja4_r</dt><dd class="mono">
              <span
                v-for="(part, i) in breakable(hello.ja4R)"
                :key="i"
              >{{ part }}<wbr></span>
            </dd>
          </div>
          <div>
            <dt>ja4_o</dt><dd class="mono">
              {{ hello.ja4O }}
            </dd>
          </div>
          <div>
            <dt>ja4_ro</dt><dd class="mono">
              <span
                v-for="(part, i) in breakable(hello.ja4RO)"
                :key="i"
              >{{ part }}<wbr></span>
            </dd>
          </div>
        </dl>
        <p class="detail__hello-note">
          In the order the client sent them. GREASE values are placeholders that clients send at random; JA4 leaves them out.
        </p>
        <div class="detail__codes">
          <section
            v-for="l in helloLists"
            :key="l.title"
          >
            <h2 class="detail__codes-title">
              {{ l.title }}
            </h2>
            <p
              v-if="!l.codes.length"
              class="detail__hello-note"
            >
              none
            </p>
            <ol v-else>
              <li
                v-for="(c, i) in l.codes"
                :key="i"
                class="mono"
                :class="{ 'detail__code--grease': c.grease }"
              >
                <!-- A space of its own, so that a copied list keeps code and name apart. -->
                {{ hex(c.code) }} <span
                  v-for="(part, j) in breakable(c.grease ? 'GREASE' : (c.name ?? ''))"
                  :key="j"
                >{{ part }}<wbr></span>
              </li>
            </ol>
          </section>
        </div>
      </details>
      <ul
        v-if="request.notes.length"
        class="detail__notes"
        aria-label="Notes on the request"
      >
        <li
          v-for="(note, n) in request.notes"
          :key="n"
          class="detail__notice"
          :class="{ 'detail__notice--alarm': alarmKinds.includes(note.kind), 'detail__notice--inner': note.inner }"
        >
          <ProofMark :kind="note.kind" />
          <span><strong>{{ note.title }}</strong> {{ note.text }}<span
            v-if="note.decoded"
            class="note-decoded"
          ><ByteText
            :bytes="note.decoded"
            :max-chars="600"
          /></span></span>
        </li>
      </ul>
      <div class="detail__actions">
        <button
          type="button"
          class="button"
          @click="copy([0, request.headEnd], 'the head')"
        >
          <AppIcon name="copy" />Copy head
        </button>
        <button
          v-if="canCopyBody"
          type="button"
          class="button"
          @click="copyBody"
        >
          <AppIcon name="copy" />{{ bodyCopyLabel }}
        </button>
        <button
          v-if="request.exports.curl"
          type="button"
          class="button"
          @click="copyCurl"
        >
          <AppIcon name="copy" />Copy as curl
        </button>
        <a
          v-if="request.exports.har"
          class="button"
          :href="request.exports.har"
        ><AppIcon name="download" />Download HAR</a>
        <a
          v-if="request.exports.raw"
          class="button"
          :href="request.exports.raw"
        ><AppIcon name="download" />Download raw</a>
        <button
          type="button"
          class="button button--danger"
          :aria-disabled="deleteBusy ? 'true' : undefined"
          @click="!deleteBusy && emit('delete')"
        >
          <AppIcon name="trash" />Delete request
        </button>
        <span
          class="detail__copied"
          role="status"
        >{{ copied }}</span>
      </div>
      <dl
        v-if="exportLines.length"
        class="detail__exports"
        aria-label="About the exports"
      >
        <div
          v-for="line in exportLines"
          :key="line.form"
        >
          <dt>{{ line.form }}</dt>
          <dd>
            {{ line.text }}<template v-if="line.file">
              {{ ' ' }}<a :href="line.file">Download the body for it</a>.
            </template>
          </dd>
        </div>
      </dl>
    </header>

    <div
      class="detail__tabs"
      role="tablist"
      aria-label="Views of the request"
    >
      <button
        v-for="(t, i) in tabs"
        :id="`tab-${t.id}`"
        :key="t.id"
        :ref="(el) => setTabButton(el, i)"
        type="button"
        role="tab"
        class="detail__tab"
        :aria-selected="tab === t.id ? 'true' : 'false'"
        :aria-controls="tab === t.id ? `panel-${t.id}` : undefined"
        :tabindex="tab === t.id ? 0 : -1"
        @click="tab = t.id"
        @keydown="onTabKey($event, i)"
      >
        {{ t.label }}
      </button>
    </div>

    <section
      :id="`panel-${tab}`"
      class="detail__panel"
      role="tabpanel"
      tabindex="0"
      :aria-labelledby="`tab-${tab}`"
    >
      <template v-if="tab === 'structured'">
        <p
          v-if="request.malformed"
          class="detail__note"
        >
          The bytes did not parse as an HTTP request, so there is no structure. The raw and hex views show everything that was read.
        </p>
        <ProofGalley
          v-else
          :raw="request.raw"
          :lines="request.lines"
          :matches="request.rawMatches"
          :max-chars="240"
          @pin="pinned = $event"
          @copy="copy"
        />
      </template>
      <div
        v-else-if="tab === 'raw'"
        class="detail__raw"
      >
        <div
          v-for="(line, i) in rawLines"
          :key="i"
          class="detail__raw-line"
        >
          <ByteText :bytes="line.bytes" /><span
            class="detail__ending"
            :class="{ 'detail__ending--bare': line.end === 'lf' }"
          >{{
            line.end === 'crlf' ? 'CRLF' : line.end === 'lf' ? 'LF' : ''
          }}</span>
        </div>
        <template v-if="request.sizes.trailing > 0">
          <h2 class="detail__part label">
            After the request
          </h2>
          <p class="detail__note">
            {{ size(request.sizes.trailing) }} arrived after the request<template v-if="request.trailing.length < request.sizes.trailing">
              ; the first {{ size(request.trailing.length) }} are kept
            </template>.
          </p>
          <ByteText
            :bytes="request.trailing"
            :max-chars="8192"
          />
        </template>
      </div>
      <HexView
        v-else-if="tab === 'hex'"
        :bytes="request.raw"
        :total="request.headEnd + request.sizes.bodyStored"
        :range="pinned?.range ?? null"
        :marks="request.rawMarks"
        :matches="request.rawMatches"
        :label="pinned ? `Line ${pinned.line} of the head, bytes ${pinned.range[0]} to ${pinned.range[1] - 1}` : ''"
      />
      <div v-else>
        <div
          v-if="request.sizes.bodyStored > 0"
          class="detail__bodybar"
        >
          <div
            v-if="request.bodyView.modes.length > 1"
            class="detail__modes"
            role="group"
            aria-label="Body"
          >
            <button
              v-for="m in request.bodyView.modes"
              :key="m"
              type="button"
              class="detail__mode"
              :aria-pressed="request.bodyView.mode === m ? 'true' : 'false'"
              @click="emit('bodyMode', m)"
            >
              {{ modeLabels[m] }}
            </button>
          </div>
          <a
            v-if="request.bodyView.download"
            class="button detail__download"
            :href="request.bodyView.download"
          ><AppIcon name="download" />Download {{ bodyWords }}</a>
        </div>
        <p
          v-if="request.bodyView.mode === 'decoded'"
          class="detail__note"
        >
          Decoded from the chunked framing: derived, not the bytes as they arrived.
        </p>
        <p
          v-else-if="request.bodyView.mode === 'decompressed'"
          class="detail__note"
        >
          Decompressed as Content-Encoding says: derived, not the bytes as they arrived.<template v-if="request.compression?.reason">
            {{ ' ' }}{{ request.compression.reason }}
          </template>
        </p>
        <p
          v-if="!bodyLoading && !bodyError && request.body.length < request.bodyView.total"
          class="detail__note detail__more"
        >
          Showing the first {{ size(request.body.length) }} of {{ size(request.bodyView.total) }}. Download the {{ bodyWords }} for the rest.
        </p>
        <div
          class="detail__body"
          :aria-busy="bodyLoading ? 'true' : 'false'"
        >
          <p
            v-if="request.sizes.bodyStored === 0"
            class="detail__note"
          >
            {{ request.sizes.body > 0 ? 'The body was not stored.' : 'The request has no body.' }}
          </p>
          <p
            v-else-if="bodyError"
            class="detail__note detail__note--error"
            role="alert"
          >
            {{ bodyError }}
          </p>
          <p
            v-else-if="bodyLoading"
            class="detail__note"
          >
            Loading the body…
          </p>
          <p
            v-else-if="request.body.length === 0"
            class="detail__note"
          >
            The {{ bodyWords }} is empty.
          </p>
          <MarkedBytes
            v-else
            :bytes="request.body"
            :marks="request.bodyMarks"
            :matches="request.bodyMatches"
            :max-chars="65536"
          />
        </div>
      </div>
    </section>
  </article>
</template>

<style scoped>
.detail {
  display: flex;
  flex-direction: column;
  min-width: 0;
  min-height: 0;
  overflow-y: auto;
}

.detail__head {
  display: grid;
  gap: var(--space-2);
  padding: var(--space-5) var(--space-6) var(--space-3);
}

.detail__title {
  display: flex;
  flex-wrap: wrap;
  gap: 0 var(--space-3);
  font-size: var(--size-display);
  font-weight: 800;
  letter-spacing: -0.02em;
  line-height: 1.15;
}

.detail__method {
  font-weight: 800;
}

.detail__tags {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1);
}

.detail__tag {
  text-decoration: none;
}

.detail__tag:hover {
  text-decoration: underline;
  text-underline-offset: 0.2em;
}

.detail__target {
  min-width: 0;
  font-weight: 400;
}

.detail__actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2);
  margin-top: var(--space-1);
}

.detail__exports {
  display: grid;
  gap: var(--space-1);
  margin-top: var(--space-1);
  max-width: 80ch;
  font-size: var(--size-small);
  color: var(--ink-2);
}

.detail__exports > div {
  display: flex;
  gap: var(--space-2);
}

.detail__exports dt {
  flex: none;
  min-width: 5ch;
  font-weight: 600;
  letter-spacing: var(--tracking-label);
  text-transform: uppercase;
  color: var(--ink-3);
}

.detail__copied {
  font-size: var(--size-small);
  color: var(--turquoise-ink);
}

.detail__meta {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1) var(--space-5);
  font-size: var(--size-small);
  color: var(--ink-2);
}


.detail__link {
  color: var(--turquoise-ink);
  text-underline-offset: 0.2em;
}

/* Which field the proxy reported in: Skopos's configuration, not a value of
   the request. */
.detail__via {
  color: var(--ink-2);
}

.detail__hello {
  margin-top: var(--space-2);
  font-size: var(--size-small);
  color: var(--ink-2);
}

.detail__hello summary {
  cursor: pointer;
  font-weight: 600;
  color: var(--ink);
}

.detail__forms {
  display: grid;
  gap: var(--space-1);
  margin-top: var(--space-2);
}

.detail__forms > div {
  display: flex;
  gap: var(--space-2);
}

.detail__forms dt {
  flex: none;
  min-width: 7ch;
  font-weight: 600;
  color: var(--ink-3);
}

/* The raw forms run to hundreds of characters without a space. */
.detail__forms dd {
  min-width: 0;
  overflow-wrap: anywhere;
}

.detail__hello-note {
  margin-top: var(--space-2);
  color: var(--ink-3);
}

.detail__codes {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(18rem, 1fr));
  gap: var(--space-3);
  margin-top: var(--space-2);
}

.detail__codes-title {
  font-size: var(--size-small);
  font-weight: 600;
  letter-spacing: var(--tracking-label);
  text-transform: uppercase;
  color: var(--ink-3);
}

.detail__codes ol {
  list-style: none;
  margin: var(--space-1) 0 0;
  padding: 0;
}

/* Text flow, not flex: the space between code and name stays a character
   that a copied selection keeps. A long name wraps under itself, past the
   code and its space: seven characters of the monospaced face. */
.detail__codes li {
  padding-left: 7ch;
  text-indent: -7ch;
  overflow-wrap: anywhere;
}

.detail__code--grease {
  color: var(--ink-3);
}

.detail__meta > div {
  display: flex;
  gap: var(--space-2);
}

/* The names of the facts stay visible, for an analyst who returns after
   weeks and has to read what each value is. */
.detail__meta dt {
  font-weight: 600;
  letter-spacing: var(--tracking-label);
  text-transform: uppercase;
  color: var(--ink-3);
}

.detail__tabs {
  display: flex;
  gap: var(--space-6);
  padding: 0 var(--space-6);
  border-bottom: 1px solid var(--rule);
}

.detail__tab {
  padding: var(--space-2) 0;
  border: 0;
  background: none;
  font-size: var(--size-small);
  font-weight: 600;
  letter-spacing: var(--tracking-label);
  text-transform: uppercase;
  color: var(--ink-2);
}

.detail__tab:hover {
  color: var(--ink);
}

.detail__tab[aria-selected='true'] {
  color: var(--ink);
  box-shadow: inset 0 -4px 0 var(--turquoise);
}

.detail__panel {
  padding: var(--space-5) var(--space-6) var(--space-7);
}

.detail__raw,
.detail__body {
  padding: var(--space-4);
  border: 1px solid var(--rule);
  font-family: var(--font-mono);
  background: var(--sheet);
}

.detail__ending {
  margin-left: var(--space-2);
  font-family: var(--font-sans);
  font-size: var(--size-small);
  font-weight: 600;
  color: var(--turquoise-ink);
  user-select: none;
}

.detail__ending--bare {
  padding: 0 0.3em;
  border: 1px solid var(--proof);
  color: var(--proof);
}

.detail__note {
  max-width: 65ch;
  color: var(--ink-2);
}

.detail__note--error {
  font-weight: 600;
  color: var(--proof);
}

.detail__more {
  margin-bottom: var(--space-2);
}

.detail__notes {
  display: grid;
  gap: var(--space-1);
  max-width: 80ch;
  margin-top: var(--space-1);
  font-size: var(--size-small);
  color: var(--turquoise-ink);
}

.detail__notice {
  display: flex;
  align-items: flex-start;
  gap: var(--space-2);
}

.detail__notice--inner {
  margin-left: var(--space-5);
}

.detail__notice strong {
  font-weight: 700;
}

.detail__part {
  margin: var(--space-5) 0 var(--space-2);
  font-family: var(--font-sans);
  color: var(--ink-2);
}

.detail__bodybar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-3);
  margin-bottom: var(--space-3);
}

.detail__download {
  color: var(--ink);
  text-decoration: none;
}

.detail__modes {
  display: flex;
}

.detail__mode {
  min-height: 2.25rem;
  padding: 0 var(--space-4);
  border: 1.5px solid var(--ink);
  font-size: var(--size-small);
  font-weight: 700;
  letter-spacing: var(--tracking-label);
  text-transform: uppercase;
  background: transparent;
}

.detail__mode + .detail__mode {
  border-left: 0;
}

.detail__mode[aria-pressed='true'] {
  color: var(--plate-accent);
  background: var(--plate);
}

.detail__mode:hover:not([aria-pressed='true']) {
  background: color-mix(in srgb, currentColor 10%, transparent);
}

.detail__body + .detail__note,
.detail__note + .detail__body {
  margin-top: var(--space-2);
}

@media (max-width: 64rem) {
  .detail__head,
  .detail__panel {
    padding-left: var(--space-4);
    padding-right: var(--space-4);
  }

  .detail__tabs {
    gap: var(--space-4);
    padding: 0 var(--space-4);
    overflow-x: auto;
  }
}
</style>
