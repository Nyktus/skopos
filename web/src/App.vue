<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
import { RouterLink, RouterView } from 'vue-router';
import CaptureStatus from './components/CaptureStatus.vue';
import { captureStatus } from './stores/status';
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
      >Requests</RouterLink>
      <RouterLink
        :to="{ name: 'groups' }"
        class="shell__link"
      >Groups</RouterLink>
    </nav>
    <CaptureStatus
      v-if="captureStatus"
      class="shell__status"
      :status="captureStatus"
    />
  </header>
  <main class="page">
    <RouterView />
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
.shell__link.router-link-exact-active,
.shell__link[aria-current='page'] {
  color: var(--plate-accent);
  background: var(--plate);
  box-shadow: none;
}

.shell__link:focus-visible {
  outline-color: var(--on-turquoise);
}

.shell__status {
  margin-left: auto;
  min-width: 14rem;
}

@media (max-width: 40rem) {
  .shell {
    padding: 0 var(--space-3);
  }

  .shell__mark {
    margin-right: var(--space-3);
  }

  .shell__status {
    display: none;
  }
}
</style>
