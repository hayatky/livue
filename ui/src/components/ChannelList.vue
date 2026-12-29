<script setup>
defineProps({ channels: Array, selected: Object })
defineEmits(['select'])
</script>

<template>
  <nav aria-label="チャンネル" class="min-w-0">
    <div class="rail-title flex items-center justify-between">
      <h2 class="text-[15px] font-bold tracking-wide">チャンネル</h2>
      <span id="count" class="text-xs text-zinc-400">{{ channels.length }}局</span>
    </div>
    <div id="channels" class="grid">
      <button v-for="channel in channels" :key="channel.id" :value="channel.id"
              :aria-current="selected?.id === channel.id" @click="$emit('select', channel)">
        <b>{{ channel.remoteControlKeyId || '–' }}</b>
        <span>{{ channel.name }}<small v-if="channel.current?.name">{{ channel.current.name }}</small></span>
        <i aria-hidden="true"></i>
      </button>
    </div>
  </nav>
</template>
