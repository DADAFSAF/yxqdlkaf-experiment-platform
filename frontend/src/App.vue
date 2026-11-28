<script setup lang="ts">
import { navigation } from "./router";
</script>

<template>
  <nav aria-label="主导航">
    <ul>
      <li v-for="item in navigation" :key="item.path">
        <RouterLink :to="item.path">{{ item.label }}</RouterLink>
      </li>
    </ul>
  </nav>
  <main id="content" tabindex="-1">
    <RouterView />
  </main>
</template>
