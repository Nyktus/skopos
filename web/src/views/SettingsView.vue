<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
import { onMounted, ref } from 'vue';
import { getSettings, isAborted, updateSettings, type Settings } from '../api/client';
import NoticeList from '../components/NoticeList.vue';
import { useAborts } from '../lib/live';
import { useNotices } from '../lib/notices';

// The settings of the instance. A change is saved as soon as it is made: the
// server takes every setting at once, so the page sends all of them, and it
// shows what the server stored, not what was clicked.
const signal = useAborts();
const { notices, done, note, error, dismiss, clear } = useNotices();
const settings = ref<Settings | null>(null);
const loadError = ref('');
const saving = ref(false);

onMounted(async () => {
  try {
    settings.value = await getSettings(signal);
  } catch (err) {
    if (isAborted(err)) return;
    loadError.value = 'The settings could not be loaded.';
  }
});

async function setJA4(on: boolean) {
  const current = settings.value;
  if (!current || saving.value) return;
  saving.value = true;
  clear();
  try {
    const r = await updateSettings({ ...current, ja4: on }, signal);
    settings.value = r.value;
    done(r.value.ja4 ? 'JA4 fingerprints are computed for new connections.' : 'JA4 fingerprints are no longer computed for new connections.');
    if (!r.captureUpdated) {
      note('Saved, but capturing did not take the change over. The server log says why; capturing takes the settings over at their next change or when Skopos restarts.');
    }
  } catch (err) {
    if (isAborted(err)) return;
    error(err, 'The setting could not be saved.');
  } finally {
    saving.value = false;
  }
}

// The trusted proxies of each role, which come from the environment of the
// server and are shown only. A role that is not in this process is left out.
const roles = [
  { key: 'capture', title: 'Capture', variable: 'SKOPOS_CAPTURE_TRUSTED_PROXIES' },
  { key: 'ui', title: 'Web UI', variable: 'SKOPOS_UI_TRUSTED_PROXIES' },
] as const;

function onJA4(event: Event) {
  const box = event.target as HTMLInputElement;
  const on = box.checked;
  // The box shows what is stored until the server answers.
  box.checked = settings.value?.ja4 ?? on;
  void setJA4(on);
}
</script>

<template>
  <section
    class="sheet settings"
    aria-labelledby="settings-title"
  >
    <div class="sheet__head">
      <h1
        id="settings-title"
        class="sheet__title"
      >
        Settings
      </h1>
      <p class="sheet__lede">
        Settings of this instance. A change is saved at once and applies to what arrives after it; requests captured before keep
        what was recorded with them.
      </p>
    </div>

    <NoticeList
      :notices="notices"
      @dismiss="dismiss"
    />
    <p
      v-if="loadError"
      class="settings__error"
      role="alert"
    >
      {{ loadError }}
    </p>
    <p
      v-else-if="!settings"
      class="settings__empty"
    >
      Loading the settings…
    </p>
    <div
      v-else
      class="settings__list"
    >
      <section
        class="settings__group"
        aria-labelledby="settings-tls"
      >
        <h2
          id="settings-tls"
          class="settings__group-title"
        >
          TLS
        </h2>
        <div class="settings__item">
          <input
            id="setting-ja4"
            class="settings__check"
            type="checkbox"
            :checked="settings.ja4"
            :aria-disabled="saving ? 'true' : undefined"
            aria-describedby="setting-ja4-hint"
            @change="onJA4"
          >
          <label
            for="setting-ja4"
            class="settings__label"
          >Compute JA4 fingerprints</label>
          <p
            id="setting-ja4-hint"
            class="settings__hint"
          >
            For each request over TLS, the fingerprint of its ClientHello and the cipher suites, extensions and signature
            algorithms it comes from are computed and stored, and the list can be filtered by fingerprint. Off, requests keep
            their TLS version, cipher suite, server name and ALPN. Applies to new connections.
          </p>
        </div>
      </section>
      <section
        class="settings__group"
        aria-labelledby="settings-proxies"
      >
        <h2
          id="settings-proxies"
          class="settings__group-title"
        >
          Trusted proxies
        </h2>
        <p class="settings__note">
          Forwarding headers are believed only from these address ranges, and only the field named here. Every other
          forwarding header is shown as data. They are set in the environment of the server and change with a restart.
          With <span class="mono">Forwarded</span>, the scheme and host come from the element of the client; with any other
          field, from <span class="mono">X-Forwarded-Proto</span> and <span class="mono">X-Forwarded-Host</span> only where
          <span class="mono">SKOPOS_CAPTURE_PROXY_FIELDS</span> names them, because a proxy that does not set them passes on
          what the client sent.
        </p>
        <template
          v-for="role in roles"
          :key="role.key"
        >
          <dl
            v-if="settings.trustedProxies[role.key]"
            class="settings__item settings__item--plain"
            :aria-label="`Trusted proxies of ${role.title}`"
          >
            <dt class="settings__label">
              {{ role.title }}
            </dt>
            <dd
              v-if="settings.trustedProxies[role.key]?.ranges.length"
              class="settings__value"
            >
              <span class="mono">{{ settings.trustedProxies[role.key]?.ranges.join(', ') }}</span>
              <span class="settings__hint-inline">client from <span class="mono">{{ settings.trustedProxies[role.key]?.header }}</span><template
                v-for="f in settings.trustedProxies[role.key]?.fields ?? []"
                :key="f"
              > · {{ f === 'x-forwarded-proto' ? 'scheme' : 'host' }} from <span class="mono">{{ f }}</span></template></span>
            </dd>
            <dd
              v-else
              class="settings__value"
            >
              None: every forwarding header is data. Set <span class="mono">{{ role.variable }}</span> to believe a proxy.
            </dd>
          </dl>
        </template>
      </section>
    </div>
  </section>
</template>

<style scoped>
.settings__error,
.settings__empty {
  padding: var(--space-3) 0;
}

.settings__error {
  color: var(--proof);
  font-weight: 600;
}

.settings__empty {
  color: var(--ink-3);
}

.settings__list {
  display: grid;
  gap: var(--space-5);
  /* The sheet has its own margins; the list lines up with the title. */
  padding-top: var(--space-2);
  max-width: 72ch;
}

.settings__group-title {
  margin-bottom: var(--space-2);
  font-size: var(--size-small);
  font-weight: 600;
  letter-spacing: var(--tracking-label);
  text-transform: uppercase;
  color: var(--ink-3);
}

.settings__item {
  display: grid;
  grid-template-columns: auto 1fr;
  gap: var(--space-1) var(--space-3);
  align-items: baseline;
  padding: var(--space-3) 0;
  border-top: 1px solid var(--rule);
  border-bottom: 1px solid var(--rule);
}

.settings__check {
  width: 1.1rem;
  height: 1.1rem;
  margin: 0;
  accent-color: var(--turquoise);
}

.settings__check[aria-disabled='true'] {
  cursor: progress;
}

.settings__label {
  font-weight: 600;
}

.settings__item--plain {
  grid-template-columns: 8rem 1fr;
  margin: 0;
}

.settings__item--plain + .settings__item--plain {
  border-top: 0;
}

.settings__value {
  margin: 0;
  overflow-wrap: anywhere;
}

.settings__hint-inline {
  display: block;
  font-size: var(--size-small);
  color: var(--ink-2);
}

.settings__note {
  margin-bottom: var(--space-2);
  font-size: var(--size-small);
  color: var(--ink-2);
}

.settings__hint {
  grid-column: 2;
  font-size: var(--size-small);
  color: var(--ink-2);
}
</style>
