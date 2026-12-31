<script setup>
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useAudioBoost } from './useAudioBoost.js'
import { usePlayback } from './usePlayback.js'
import { codecs } from './preferences.js'
import Button from './components/Button.vue'
import PlaybackSettings from './components/PlaybackSettings.vue'
import ChannelList from './components/ChannelList.vue'

const video = ref(null)
const screen = ref(null)
const settings = ref(null)
const audio = useAudioBoost(video)
const { boost, error: boostError } = audio
const { active, playing, channels, selected, recommended, preferences, status, notice, select, apply, stop } = usePlayback(video, audio)

const time = new Intl.DateTimeFormat('ja-JP', { hour: '2-digit', minute: '2-digit', timeZone: 'Asia/Tokyo' })
const period = computed(() => {
  const { startAt, duration } = selected.value?.current ?? {}
  return startAt && duration ? time.format(startAt) + ' – ' + time.format(startAt + duration) : ''
})
const muted = ref(true)
const soundLabel = computed(() => muted.value ? '音声をオン' : '消音')
const canFull = ref(false)
const canPip = ref(false)
const wide = ref(false)
const expanded = ref(false)
const idle = ref(false)
let idleTimer

function reveal() {
  clearTimeout(idleTimer)
  idle.value = false
  if (expanded.value && playing.value) idleTimer = setTimeout(() => { idle.value = true }, 2500)
}
watch([expanded, playing], reveal)
watch(wide, () => screen.value.scrollIntoView(), { flush: 'post' })

function applySettings(settings, db) {
  if (db !== boost.value || boostError.value) audio.setBoost(db)
  apply(settings)
}

function toggleSound() {
  const el = video.value
  muted.value = !muted.value
  if (audio.direct) audio.setMuted(muted.value)
  else {
    if (!muted.value) audio.enable()
    el.muted = muted.value
  }
  el.play().catch(() => {})
}

function volumeChanged(event) {
  const el = event.target
  if (audio.direct) {
    if (audio.active()) {
      if (!el.muted) el.muted = true
      audio.sync()
      return
    }
    if (el.muted !== muted.value) {
      muted.value = el.muted
      audio.setMuted(el.muted)
    } else {
      audio.sync()
    }
    return
  }
  if (muted.value && !el.muted) audio.enable()
  muted.value = el.muted
}

async function fullscreen() {
  const el = video.value
  el.controls = true
  try {
    if (document.fullscreenEnabled) await el.requestFullscreen()
    else el.webkitEnterFullscreen()
  } catch { el.controls = false }
}

async function pictureInPicture() {
  const el = video.value
  try {
    if (document.pictureInPictureElement) await document.exitPictureInPicture()
    else if (document.pictureInPictureEnabled) await el.requestPictureInPicture()
    else el.webkitSetPresentationMode(el.webkitPresentationMode === 'inline' ? 'picture-in-picture' : 'inline')
  } catch { canPip.value = false }
}

const events = new AbortController()
onMounted(() => {
  const { signal } = events
  canFull.value = !!(document.fullscreenEnabled || video.value.webkitEnterFullscreen)
  canPip.value = !!(document.pictureInPictureEnabled || video.value.webkitSetPresentationMode)
  document.addEventListener('fullscreenchange', () => { video.value.controls = !!document.fullscreenElement }, { signal })
  document.addEventListener('keydown', event => {
    if (event.key === 'Escape' && !settings.value?.isOpen() && !document.fullscreenElement) expanded.value = false
  }, { signal })
  for (const type of ['pointermove', 'pointerdown', 'focusin']) {
    document.addEventListener(type, () => { if (expanded.value) reveal() }, { signal })
  }
})
onBeforeUnmount(() => {
  events.abort()
  clearTimeout(idleTimer)
})
</script>

<template>
  <div class="viewport" :class="{ wide, window: expanded, idle }">
    <main class="grid items-start gap-6">
      <section class="min-w-0" aria-label="視聴画面">
        <div class="player">
          <div id="screen" ref="screen" class="relative aspect-video overflow-hidden bg-black">
            <video ref="video" @volumechange="volumeChanged" @play="audio.setPaused(false)" @playing="audio.setPaused(false)" @pause="audio.setPaused(true)" @webkitendfullscreen="$event.target.controls = false" class="block size-full object-contain" autoplay muted playsinline></video>
            <span id="notice" role="status" :hidden="!notice">{{ notice }}</span>
            <div id="overlay" :hidden="!status.message" :class="{ busy: !status.run }" class="absolute inset-0 grid place-content-center justify-items-center gap-4 bg-zinc-950 p-3 text-center text-sm text-zinc-300">
              <span id="message" role="status">{{ status.message }}</span>
              <Button id="action" :hidden="!status.run" @click="status.run?.()">{{ status.label }}</Button>
            </div>
          </div>
          <div id="controls" class="flex items-center gap-1 px-2 py-1.5">
            <Button variant="control" id="sound" :aria-label="soundLabel" :disabled="!playing" @click="toggleSound"><svg viewBox="0 0 24 24"><path d="M3 9h4l5-4v14l-5-4H3z"/><path id="waves" :d="muted ? 'm16 10 5 5m0-5-5 5' : 'M16 8q4 4 0 8m3-11q7 7 0 14'"/></svg><span>{{ soundLabel }}<b v-if="boost" class="ml-2 text-xs text-sky-300">+{{ boost }} dB</b></span></Button>
            <Button variant="control" id="stop" title="停止" class="mr-auto" aria-label="停止" :disabled="!active" @click="stop"><svg viewBox="0 0 24 24"><rect x="6" y="6" width="12" height="12" rx="1" fill="currentColor"/></svg></Button>
            <Button variant="control" id="configure" title="再生設定" aria-label="再生設定" aria-haspopup="dialog" :disabled="!recommended" @click="settings.open()">
              <svg viewBox="0 0 24 24"><path d="M3 7h4m4 0h10M3 17h10m4 0h4"/><circle cx="9" cy="7" r="2.5"/><circle cx="15" cy="17" r="2.5"/></svg>
              <span id="summary">{{ preferences.quality }} · {{ codecs[preferences.codec] }}</span>
            </Button>
            <Button variant="control" id="wide" title="横幅いっぱい" aria-label="横幅いっぱい" :aria-pressed="wide" @click="wide = !wide"><svg viewBox="0 0 24 24"><path d="M2 5v14M22 5v14M5 12h14m-4-4 4 4-4 4M9 8l-4 4 4 4"/></svg></Button>
            <Button variant="control" id="window" title="ブラウザ内全画面" aria-label="ブラウザ内全画面" :aria-pressed="expanded" @click="expanded = !expanded"><svg viewBox="0 0 24 24"><rect x="2" y="4" width="20" height="16" rx="2"/><path d="M2 9h20"/></svg></Button>
            <Button variant="control" id="pip" title="ピクチャ・イン・ピクチャ" aria-label="ピクチャ・イン・ピクチャ" :hidden="!canPip" :disabled="!playing" @click="pictureInPicture"><svg viewBox="0 0 24 24"><rect x="2" y="4" width="20" height="16" rx="2"/><path d="M12 11h7v6h-7z" fill="currentColor"/></svg></Button>
            <Button variant="control" id="full" title="全画面" aria-label="全画面" :hidden="!canFull" :disabled="!playing" @click="fullscreen"><svg viewBox="0 0 24 24"><path d="M4 10V4h6m4 0h6v6m0 4v6h-6m-4 0H4v-6"/></svg></Button>
          </div>
        </div>
        <div v-if="selected" id="info" class="mt-5 wrap-anywhere sm:mt-6">
          <div class="flex items-center gap-3 text-sm">
            <span id="state" :class="{ live: status.state === '視聴中' }" class="shrink-0 text-xs font-semibold">{{ status.state }}</span>
            <strong id="name" class="font-semibold text-zinc-200">{{ selected.name }}</strong>
            <span id="period" class="text-xs tabular-nums text-zinc-400">{{ period }}</span>
          </div>
          <h2 id="current" class="mt-2.5 text-lg leading-relaxed font-bold sm:text-[22px]">{{ selected.current?.name || '番組情報がありません' }}</h2>
          <p v-if="selected.next?.name" id="next" class="mt-3 flex items-baseline gap-2 text-sm leading-relaxed text-zinc-400">
            <span class="shrink-0 text-xs font-semibold text-zinc-300">次の番組</span>
            <span id="nextTime" class="tabular-nums empty:hidden">{{ selected.next.startAt ? time.format(selected.next.startAt) : '' }}</span>
            <span id="nextTitle">{{ selected.next.name }}</span>
          </p>
        </div>
      </section>
      <ChannelList :channels="channels" :selected="selected" @select="select" />
    </main>
    <PlaybackSettings v-if="recommended" ref="settings" :preferences="preferences"
                      :recommended="recommended" :boost="boost" :supported="audio.supported"
                      :boost-error="boostError" @apply="applySettings" />
  </div>
</template>
