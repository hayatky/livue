import { onBeforeUnmount, onMounted, reactive, ref, shallowRef } from 'vue'
import { Player, request, playStream } from './player.js'
import { codecs, rates, resolutions, save, savedChannel, savedSettings, saveSettings } from './preferences.js'

export function usePlayback(video, audio) {
  const channels = shallowRef([])
  const selected = shallowRef(null)
  const recommended = shallowRef(null)
  const preferences = reactive({ quality: '720p', codec: 'h264', bitrateKbps: 0 })
  const status = shallowRef({ state: '', message: '放送局を取得しています' })
  const active = ref(false)
  const playing = ref(false)
  const notice = ref('')
  const controller = new AbortController()
  let player, retryTimer, noticeTimer, refreshTimer
  let attempts = 0
  let resume = false
  let loading = false
  let stopped = false

  function overlay(state, message = '', label = '', run = null) {
    status.value = { state, message, label, run }
  }

  function apply(settings) {
    saveSettings(settings)
    if (Object.keys(settings).every(key => preferences[key] === settings[key])) return
    Object.assign(preferences, settings)
    if (selected.value && !stopped) tune('settings')
  }

  function select(channel) {
    if (player && selected.value.id === channel.id) return
    const started = performance.now()
    selected.value = channel
    tune('select', started)
  }

  async function loadChannels() {
    if (loading) return
    loading = true
    try {
      const response = await request('/api/channels', {
        signal: AbortSignal.any([controller.signal, AbortSignal.timeout(12000)]),
      })
      const list = await response.json()
      const table = JSON.parse(response.headers.get('Livue-Recommended-Kbps'))
      if (!list?.length || !table) throw new Error('Missing channels or bitrate recommendations')
      if (controller.signal.aborted) return
      channels.value = list
      recommended.value = table
      if (selected.value) {
        selected.value = list.find(c => c.id === selected.value.id) ?? selected.value
        return
      }
      const initial = response.headers.get('Livue-Codec')
      if (Object.hasOwn(codecs, initial)) preferences.codec = initial
      Object.assign(preferences, savedSettings())
      const last = savedChannel()
      selected.value = list.find(c => String(c.id) === last) ?? list[0]
      tune('initial')
    } catch {
      if (!selected.value && !controller.signal.aborted) {
        overlay('', '放送局を取得できませんでした', '再試行', () => {
          overlay('', '放送局を取得しています')
          loadChannels()
        })
      }
    } finally {
      loading = false
    }
  }

  function release(leaving = false) {
    clearTimeout(noticeTimer)
    clearTimeout(retryTimer)
    notice.value = ''
    resume = false
    audio.detach()
    player?.close(leaving)
    player = null
    video.value.srcObject = null
    video.value.controls = false
    active.value = playing.value = false
  }

  function failed(error) {
    const { codec } = preferences
    release()
    if (error.state === 'no-candidates') {
      overlay('停止中', '映像の接続先を取得できませんでした', '再試行', () => tune())
      return
    }
    const unresolved = error.state === 'unresolved'
    const busy = error.state === 'busy'
    const superseded = error.state === 'superseded'
    const unavailable = error.status === 503 || error.state === 'failed'
    if (codec !== 'h264' && !busy && !superseded && !unresolved) {
      overlay('停止中', codecs[codec] + ' で再生できませんでした', 'H.264 で再生', () => {
        const saved = savedSettings()
        if (saved?.codec === codec) saveSettings({ ...saved, codec: 'h264' })
        preferences.codec = 'h264'
        tune('fallback')
      })
      return
    }
    if (!busy && !superseded && !unavailable && attempts < 3) {
      const delay = 2 ** attempts++
      active.value = true
      const reason = unresolved ? '前の視聴の終了を確認できません。' : ''
      overlay('再接続中', reason + delay + '秒後に再接続します', '今すぐ再試行', () => tune())
      retryTimer = setTimeout(() => {
        if (document.hidden) resume = true
        else tune('auto-retry')
      }, delay * 1000)
      return
    }
    const message = unresolved ? '前の視聴の終了を確認できません。通信を確認してください'
      : busy ? 'ほかの端末で別の局を視聴中です'
      : superseded ? '視聴セッションが切り替わりました'
      : unavailable ? '現在、この放送局を受信できません' : '接続できませんでした'
    overlay('停止中', message, '再試行', () => tune())
  }

  // Keep just the latest attempt. Pair numeric timestamps in this closure,
  // never look up a previous request by name or put station/session data in marks.
  function tune(reason = 'retry', started = performance.now()) {
    stopped = false
    for (const name of ['select', 'retry', 'play', 'request', 'ice', 'frame']) {
      performance.clearMarks('livue-' + name)
    }
    for (const name of ['select', 'retry', 'play']) {
      performance.clearMeasures('livue-' + name + '-to-frame')
    }
    const origin = reason === 'select' ? 'select'
      : reason === 'retry' || reason === 'auto-retry' ? 'retry' : null
    if (origin) performance.mark('livue-' + origin, { startTime: started })
    let manual
    release()
    if (reason !== 'auto-retry') attempts = 0
    const { quality, codec, bitrateKbps } = preferences
    overlay('接続中', selected.value.name + ' に接続しています')
    active.value = true
    const current = player = new Player(selected.value.id, stream => {
      if (current !== player) return
      playStream(current, video.value, stream, end => {
        if (current !== player || video.value.srcObject !== stream) return
        performance.mark('livue-frame', { startTime: end })
        if (origin) performance.measure('livue-' + origin + '-to-frame', { start: started, end })
        if (manual != null) performance.measure('livue-play-to-frame', { start: manual, end })
        attempts = 0
        save('channel', String(selected.value.id))
        overlay('視聴中')
        if (reason === 'shared') {
          notice.value = '同時視聴中のため ' + quality + '・' + codecs[codec] + '・' + (bitrateKbps || recommended.value[quality][codec]) / 1000 + ' Mbps で再生します'
          noticeTimer = setTimeout(() => { notice.value = '' }, 4000)
        }
        playing.value = true
      }, retry => {
        overlay('再生待ち', 'タップして視聴を開始できます', '再生', () => {
          if (current !== player || video.value.srcObject !== stream) return
          manual = performance.now()
          performance.clearMarks('livue-play')
          performance.mark('livue-play', { startTime: manual })
          overlay('接続中', '映像を待っています')
          retry()
        })
      })
    }, error => {
      if (current !== player) return
      if (error.state === 'busy' && reason !== 'shared' && resolutions.includes(error.quality)) {
        if (reason === 'fallback' && error.codec && error.codec !== 'h264') {
          release()
          overlay('停止中', 'ほかの端末の視聴が終わると H.264 に変更できます', '再試行', () => tune('fallback'))
          return
        }
        preferences.bitrateKbps = rates.includes(error.bitrateKbps) ? error.bitrateKbps : 0
        preferences.quality = error.quality
        if (Object.hasOwn(codecs, error.codec)) preferences.codec = error.codec
        tune('shared')
        return
      }
      failed(error)
    }, { quality, codec, bitrateKbps, onAudio: audio.attach })
  }

  function stop() {
    stopped = true
    release()
    overlay('停止中', '視聴を停止しました', '再生', () => tune('resume'))
  }

  function restore() {
    if (document.hidden) return
    if (resume) tune('auto-retry')
    else if (player?.url) player.ping()
  }

  onMounted(() => {
    const { signal } = controller
    window.addEventListener('pagehide', () => {
      const wasActive = active.value
      release(true)
      resume = wasActive
    }, { signal })
    window.addEventListener('pageshow', restore, { signal })
    document.addEventListener('visibilitychange', restore, { signal })
    refreshTimer = setInterval(() => {
      if (!document.hidden && selected.value) loadChannels()
    }, 60000)
    loadChannels()
  })
  onBeforeUnmount(() => {
    controller.abort()
    clearInterval(refreshTimer)
    release()
  })

  return { active, playing, channels, selected, recommended, preferences, status, notice, select, apply, stop }
}
