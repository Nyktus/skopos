<!--
SPDX-FileCopyrightText: The Skopos Authors
SPDX-License-Identifier: Apache-2.0
-->
<script setup lang="ts">
import { RouterLink, RouterView } from 'vue-router';
</script>

<template>
  <header>
    <span>Skopos</span>
    <nav aria-label="Main">
      <RouterLink :to="{ name: 'requests' }">Requests</RouterLink>
      <RouterLink :to="{ name: 'groups' }">Groups</RouterLink>
    </nav>
  </header>
  <main>
    <RouterView />
  </main>
</template>
