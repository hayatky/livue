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

export function useAudioBoost() {
  const supported = typeof AudioContext !== 'undefined' &&
    !!AudioContext.prototype.createMediaStreamSource && !!AudioContext.prototype.createMediaStreamDestination
  const boost = ref(supported ? savedBoost() : 0)
  const error = ref(false)
  let context, stream, original, source, shaper, output, sink

  // Keep playback on the video element so native mute, pause and volume still work.
  function disconnect(restore = true) {
    if (output) {
      stream.removeTrack(output)
      if (restore) stream.addTrack(original)
      output.stop()
    }
    if (sink) sink.srcObject = null
    sink = null
    source?.disconnect()
    shaper?.disconnect()
    source = shaper = output = null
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
  }

  function update() {
    if (!boost.value || !original || context?.state !== 'running') return
    try {
      if (shaper) {
        shaper.curve = boostCurve(boost.value)
        return
      }
      const input = new MediaStream([original])
      // Chromium stops decoding remote WebRTC audio without a playing media element.
      sink = new Audio()
      sink.muted = true
      sink.srcObject = input
      const playing = sink
      sink.play().catch(() => {
        if (sink === playing) fallback()
      })
      source = context.createMediaStreamSource(input)
      shaper = context.createWaveShaper()
      shaper.curve = boostCurve(boost.value)
      const destination = context.createMediaStreamDestination()
      source.connect(shaper).connect(destination)
      output = destination.stream.getAudioTracks()[0]
      stream.removeTrack(original)
      stream.addTrack(output)
    } catch { fallback() }
  }

  function enable() {
    if (!boost.value) return
    try {
      if (!context) {
        context = new AudioContext()
        context.onstatechange = () => {
          if (context.state === 'running') update()
          else disconnect()
        }
      }
      if (context.state === 'running') update()
      else {
        const pending = context
        pending.resume().catch(() => {
          if (context === pending) fallback()
        })
      }
    } catch { fallback() }
  }

  function setBoost(db) {
    error.value = false
    boost.value = db
    if (db) enable()
    else {
      disconnect()
      closeContext()
    }
    save('boost', String(boost.value))
  }

  function attach(media, track) {
    stream = media
    original = track
    update()
  }

  function detach() {
    disconnect(false)
    stream = original = null
  }

  onBeforeUnmount(() => {
    detach()
    closeContext()
  })
  return { supported, boost, error, enable, setBoost, attach, detach }
}
