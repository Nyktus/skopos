<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<template>
  <section class="empty">
    <h1 class="empty__title">
      Not found
    </h1>
    <p class="empty__text">
      There is no page at this address.
    </p>
  </section>
</template>

<style scoped>
.empty {
  display: grid;
  gap: var(--space-2);
  padding: var(--space-7) var(--space-6);
}

.empty__title {
  font-size: var(--size-display);
  font-weight: 800;
  letter-spacing: -0.02em;
}

.empty__text {
  max-width: 65ch;
  color: var(--ink-2);
}
</style>
