import { onBeforeUnmount, ref } from 'vue'
import { save, savedBoost } from './preferences.js'

// Keep quiet samples linear and round off peaks before they reach full scale.
function boostCurve(db) {
  const gain = 10 ** (db / 20)
  return Float32Array.from({ length: 8193 }, (_, i) => {
    const x = (i / 4096 - 1) * gain
    if (Math.abs(x) <= 0.8) return x
    return Math.sign(x) * (0.8 + 0.2 * Math.tanh((Math.abs(x) - 0.8) / 0.2))
  })
}

// WebKit (Safari and iOS/iPadOS browsers) can fail to unmute or crash the web
// process when a MediaStreamAudioDestinationNode track is swapped into a
// playing WebRTC video stream. Route WebKit directly to context.destination.
function isWebKit() {
  const ua = typeof navigator !== 'undefined' ? navigator.userAgent ?? '' : ''
  return /AppleWebKit\//.test(ua) &&
    !/\b(Chrome|Chromium|Edg|OPR|Android|jsdom)\b/.test(ua) &&
    /(Safari\/|CriOS\/|FxiOS\/|EdgiOS\/|iPhone|iPad|iPod)/.test(ua)
}

export function useAudioBoost(video = null) {
  const direct = isWebKit()
  const supported = typeof AudioContext !== 'undefined' &&
    !!AudioContext.prototype.createMediaStreamSource &&
    (direct || !!AudioContext.prototype.createMediaStreamDestination)
  const boost = ref(supported ? savedBoost() : 0)
  const error = ref(false)
  let context, stream, original, input, source, shaper, gain, destination, output, sink
  let appliedDb = 0
  let userMuted = true
  let paused = false

  function directActive() {
    return direct && !userMuted && !!(source && gain && context?.state === 'running')
  }

  function syncDirect() {
    if (!direct) return
    const el = video?.value
    const active = directActive()
    if (gain) {
      gain.gain.value = active && !paused ? (el?.volume ?? 1) : 0
    }
    if (el) {
      const wantMuted = active ? true : userMuted
      if (el.muted !== wantMuted) el.muted = wantMuted
    }
  }

  // Keep playback on the video element when track swapping is reliable so native
  // mute, pause and volume still work. On WebKit, keep the stream untouched.
  function disconnect(restore = true) {
    if (output) {
      stream.removeTrack(output)
      if (restore) stream.addTrack(original)
    }
    source?.disconnect()
    shaper?.disconnect()
    gain?.disconnect()
    destination?.disconnect()
    if (output) output.stop()
    if (sink) {
      sink.pause?.()
      sink.srcObject = null
    }
    input = source = shaper = gain = destination = output = sink = null
    appliedDb = 0
    if (restore) syncDirect()
  }

  function closeContext() {
    if (!context) return
    context.onstatechange = null
    context.close().catch(() => {})
    context = null
  }

  function fallback() {
    disconnect()
    closeContext()
    boost.value = 0
    error.value = true
    if (direct && !userMuted) video?.value?.play?.().catch(() => {})
  }

  function update() {
    if (!boost.value || !original || context?.state !== 'running') {
      syncDirect()
      return
    }
    try {
      if (shaper) {
        if (appliedDb !== boost.value) {
          shaper.curve = boostCurve(boost.value)
          appliedDb = boost.value
        }
        syncDirect()
        return
      }
      input = new MediaStream([original])
      source = context.createMediaStreamSource(input)
      shaper = context.createWaveShaper()
      shaper.curve = boostCurve(boost.value)
      appliedDb = boost.value
      if (direct) {
        gain = context.createGain()
        source.connect(shaper).connect(gain).connect(context.destination)
        syncDirect()
        return
      }
      // Chromium stops decoding remote WebRTC audio without a playing media element.
      sink = new Audio()
      sink.muted = true
      sink.srcObject = input
      const playing = sink
      sink.play().catch(() => {
        if (sink === playing) fallback()
      })
      destination = context.createMediaStreamDestination()
      source.connect(shaper).connect(destination)
      output = destination.stream.getAudioTracks()[0]
      stream.removeTrack(original)
      stream.addTrack(output)
    } catch { fallback() }
  }

  function enable() {
    if (!boost.value) return
    try {
      if (direct && typeof navigator !== 'undefined' && navigator.audioSession) {
        try { navigator.audioSession.type = 'playback' } catch {}
      }
      if (!context) {
        context = new AudioContext()
        context.onstatechange = () => {
          if (context.state === 'running') update()
          else if (direct) syncDirect()
          else disconnect()
        }
      }
      if (context.state === 'running') update()
      else {
        const pending = context
        pending.resume().then(() => {
          if (context === pending && context.state === 'running') update()
        }).catch(() => {
          if (context === pending) fallback()
        })
      }
    } catch { fallback() }
  }

  function setMuted(value) {
    userMuted = value
    if (!value && boost.value) enable()
    syncDirect()
  }

  function setPaused(value) {
    paused = value
    syncDirect()
  }

  function setBoost(db) {
    if (!supported) return
    error.value = false
    boost.value = db
    if (db) {
      if (!direct || !userMuted) enable()
    } else {
      disconnect()
      closeContext()
    }
    save('boost', String(boost.value))
  }

  function attach(media, track) {
    stream = media
    original = track
    paused = false
    update()
  }

  function detach() {
    disconnect(false)
    stream = original = null
  }

  function resumeVisible() {
    if (!direct || document.hidden || !boost.value || userMuted || !context || context.state === 'running') return
    context.resume().then(() => {
      if (context?.state === 'running') update()
    }).catch(() => {})
  }
  if (direct && typeof document !== 'undefined') {
    document.addEventListener('visibilitychange', resumeVisible)
  }

  onBeforeUnmount(() => {
    if (direct && typeof document !== 'undefined') {
      document.removeEventListener('visibilitychange', resumeVisible)
    }
    detach()
    closeContext()
  })
  return {
    supported, direct, boost, error,
    active: directActive,
    enable, setBoost, setMuted, setPaused, sync: syncDirect, attach, detach,
  }
}
