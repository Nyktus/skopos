<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
import { computed, ref } from 'vue';
import { RouterLink, RouterView, useRoute } from 'vue-router';
import { ApiError, getStatus } from './api/client';
import CaptureStatus from './components/CaptureStatus.vue';
import { liveMode, useLive } from './lib/live';
import { captureStatus, status } from './stores/status';

// The header shows the storage figures on every page. The pattern page
// brings its own and asks the API for nothing; the groups page asks for
// them together with the groups, so that both belong together and hold
// still while it pauses.
const route = useRoute();
const sample = computed(() => route.meta.sample === true);
const active = computed(() => !sample.value);
const paused = computed(() => route.meta.ownStatus === true);
const statusError = ref('');


useLive(
  async (signal) => {
    status.value = await getStatus(signal);
    statusError.value = '';
  },
  {
    kinds: ['requests', 'groups', 'status'],
    active,
    paused,
    onError: (err) => {
      statusError.value = err instanceof ApiError ? err.message : 'The figures could not be loaded.';
    },
  },
);
</script>

<template>
  <header class="shell">
    <span class="shell__mark">skopos</span>
    <nav
      class="shell__nav"
      aria-label="Main"
    >
      <RouterLink
        :to="{ name: 'requests' }"
        class="shell__link"
        :class="{ 'shell__link--active': route.meta.area === 'requests' }"
      >Requests</RouterLink>
      <RouterLink
        :to="{ name: 'groups' }"
        class="shell__link"
        :class="{ 'shell__link--active': route.meta.area === 'groups' }"
      >Groups</RouterLink>
    </nav>
    <p
      v-if="!sample"
      class="shell__live"
      :class="`shell__live--${liveMode}`"
      role="status"
    >
      <template v-if="liveMode === 'connecting'">
        Connecting…
      </template>
      <template v-else-if="liveMode === 'live'">
        Live
      </template>
      <template v-else>
        Not live<span class="shell__live-detail"> · polling every 5 s</span>
      </template>
    </p>
    <CaptureStatus
      v-if="captureStatus"
      class="shell__status"
      :class="{ 'shell__status--stale': statusError && !sample }"
      :status="captureStatus"
    />
    <p
      v-if="statusError && !sample"
      class="shell__error"
      role="status"
    >
      {{ statusError }}
    </p>
  </header>
  <main class="page">
    <RouterView v-slot="{ Component, route: shown }">
      <component
        :is="Component"
        :key="shown.meta.perPath ? shown.path : undefined"
      />
    </RouterView>
  </main>
</template>

<style scoped>
.shell {
  position: sticky;
  top: 0;
  z-index: 10;
  display: flex;
  align-items: center;
  gap: var(--space-1);
  height: var(--header-height);
  padding: 0 var(--space-5);
  color: var(--on-turquoise);
  background: var(--turquoise);
}

.shell__mark {
  margin-right: var(--space-6);
  font-size: 1.625rem;
  font-weight: 800;
  letter-spacing: -0.03em;
}

.shell__nav {
  display: flex;
  gap: var(--space-1);
}

.shell__link {
  padding: var(--space-2) var(--space-3);
  font-size: var(--size-small);
  font-weight: 700;
  letter-spacing: var(--tracking-label);
  text-transform: uppercase;
  text-decoration: none;
  color: inherit;
}

.shell__link:hover {
  box-shadow: inset 0 -3px 0 currentColor;
}

/* The active area is the reversed plate. The requests link stays active on
   the detail of a request. */
.shell__link--active,
.shell__link[aria-current='page'] {
  color: var(--plate-accent);
  background: var(--plate);
  box-shadow: none;
}

.shell__link:focus-visible {
  outline-color: var(--on-turquoise);
}

.shell__live {
  margin-left: auto;
  padding: 0 var(--space-4);
  font-size: var(--size-small);
  font-weight: 700;
  letter-spacing: var(--tracking-label);
  text-transform: uppercase;
  white-space: nowrap;
}

/* Without a stream, the notice is boxed in the colour of the header text,
   so that a page that only polls does not pass for a live one. The plate
   stays reserved for the active item. */
.shell__live--polling {
  padding: var(--space-1) var(--space-3);
  border: 1.5px solid currentColor;
  letter-spacing: 0;
  text-transform: none;
}

.shell__live--connecting {
  opacity: 0.7;
}

.shell__status {
  margin-left: auto;
  min-width: 14rem;
}

.shell__live + .shell__status {
  margin-left: var(--space-3);
}

/* In a narrow window the fallback keeps its point and drops the detail, so
   that the header does not overflow. */
@media (max-width: 56rem) {
  .shell__live-detail {
    display: none;
  }

  .shell__status {
    min-width: 11rem;
  }
}

/* Figures that could not be refreshed stay, dimmed, beside the reason. */
.shell__status--stale {
  opacity: 0.55;
}

.shell__error {
  max-width: 28rem;
  margin-left: auto;
  overflow: hidden;
  font-size: var(--size-small);
  font-weight: 700;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.shell__status + .shell__error {
  margin-left: var(--space-4);
}

@media (max-width: 40rem) {
  .shell {
    padding: 0 var(--space-3);
  }

  .shell__mark {
    margin-right: var(--space-3);
  }

  .shell__status,
  .shell__error,
  .shell__live {
    display: none;
  }
}
</style>
