// @vitest-environment jsdom
import assert from 'node:assert/strict'
import { test, vi } from 'vitest'
import { setImmediate as settle } from 'node:timers/promises'
import { performance } from 'node:perf_hooks'
import { createApp, nextTick } from 'vue'
import App from '../src/App.vue'

class Peer extends EventTarget {
  iceGatheringState = 'complete'
  localDescription = { sdp: 'a=candidate:host' }
  addTransceiver() {}
  async createOffer() {}
  async setLocalDescription() {}
  async setRemoteDescription() { this.ontrack({ track: { kind: 'video' } }) }
  close() {}
}

async function launch(t, { creates = [], whep = [], storage = new Map() }) {
  vi.useFakeTimers({ toFake: ['setTimeout','clearTimeout','setInterval','clearInterval'] })
  vi.stubGlobal('performance', performance)
  vi.stubGlobal('localStorage', { getItem: key => storage.get(key) ?? null, setItem: (key, value) => storage.set(key, value) })
  vi.stubGlobal('RTCPeerConnection', Peer)
  vi.stubGlobal('MediaStream', class {    constructor(tracks = []) { this.tracks = tracks }    addTrack(track) { this.tracks.push(track) }    removeTrack(track) { this.tracks = this.tracks.filter(item => item !== track) }  })
  document.body.innerHTML = '<div id="app"></div>'
  const $ = selector => document.querySelector(selector)
  const proto = HTMLVideoElement.prototype
  proto.requestVideoFrameCallback = callback => { queueMicrotask(callback); return 1 }
  proto.cancelVideoFrameCallback = () => {}
  proto.play = async () => {}
  HTMLDialogElement.prototype.showModal = function () { this.open = true }
  HTMLDialogElement.prototype.close = function () { this.open = false }
  function change(name, value) {
    const radio = $('input[name="' + name + '"][value="' + value + '"]')
    radio.checked = true
    radio.dispatchEvent(new Event('change', { bubbles: true }))
  }
  function slide(index) {
    $('#bitrate').value = index
    $('#bitrate').dispatchEvent(new Event('input', { bubbles: true }))
  }
  function apply(quality, codec, index = 0) {
    $('#configure').click()
    change('quality', quality)
    change('codec', codec)
    slide(index)
    $('#options').dispatchEvent(new Event('submit', { cancelable: true }))
  }
  const requests = [], keys = [], qualities = [], codecs = [], rates = []
  vi.stubGlobal('fetch', async (input, options) => {
    const path = new URL(input, location).pathname
    if (path === '/api/channels') return Response.json([{ id: 1, name: '旧局' }, { id: 2, name: '新局' }], {
      headers: { 'Livue-Recommended-Kbps': JSON.stringify({
        '540p': { h264: 1400, h265: 1200, av1: 950 },
        '720p': { h264: 2500, h265: 2100, av1: 1700 },
        '1080p': { h264: 5000, h265: 4200, av1: 3500 },
      }) },
    })
    if (options.method === 'DELETE') {
      requests.push('DELETE ' + path)
      return new Response(null, { status: 204 })
    }
    if (path === '/api/sessions') {
      const channel = JSON.parse(options.body).serviceId
      codecs.push(JSON.parse(options.body).codec)
      rates.push(JSON.parse(options.body).bitrateKbps)
      qualities.push(JSON.parse(options.body).quality)
      const status = channel === 1 && requests.includes('create 1 400') ? 400 : creates.shift() ?? 201
      requests.push('create ' + channel + ' ' + status)
      keys.push(options.headers['Idempotency-Key'])
      if (status === 'shared') return new Response(null, { status: 409, headers: { 'Livue-Quality': '540p', 'Livue-Codec': 'h265', 'Livue-Bitrate-Kbps': '1500' } })
      if (status !== 201) return new Response(null, { status })
      const id = String(keys.length)
      return Response.json({ id, state: 'ready', whepUrl: path + '/' + id + '/whep' }, { status })
    }
    const status = whep.shift() ?? 201
    requests.push('WHEP ' + status)
    return new Response('answer', { status, headers: { Location: path + '/peer' } })
  })
  const app = createApp(App)
  t.onTestFinished(async () => {
    app.unmount()
    await settle()
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })
  app.mount('#app')
  await settle()
  return { $, requests, keys, qualities, codecs, rates, apply, change, slide,
    async advance(ms) { vi.advanceTimersByTime(ms); await settle() } }
}

test('a removed channel returning 400 on recovery does not block another channel', async t => {
  const { $, requests, keys } = await launch(t, { creates: [502, 502, 400, 201] })
  assert.deepEqual(requests, ['create 1 502', 'create 1 502', 'create 1 400'])
  assert.equal(new Set(keys).size, 1)
  $('#channels').children[1].click()
  await settle()
  assert.deepEqual(requests.slice(3), ['create 2 201', 'WHEP 201'])
  assert.equal($('#name').textContent, '新局')
  assert.equal($('#state').textContent, '視聴中')
})

test('a 5xx during recovery retains the key until cleanup succeeds', async t => {
  const { $, requests, keys } = await launch(t, { creates: [502, 502, 502, 502, 201, 201] })
  $('#channels').children[1].click()
  await settle()
  assert.equal(new Set(keys.slice(0, 5)).size, 1)
  assert.deepEqual(requests.slice(4), ['create 1 201', 'DELETE /api/sessions/5', 'create 2 201', 'WHEP 201'])
  assert.equal($('#state').textContent, '視聴中')
})

test('WHEP conflict releases the session and reconnects automatically', async t => {
  const { $, requests, advance } = await launch(t, { whep: [409, 201] })
  assert.equal($('#state').textContent, '再接続中')
  await advance(1000)
  assert.deepEqual(requests, ['create 1 201', 'WHEP 409', 'DELETE /api/sessions/1', 'create 1 201', 'WHEP 201'])
  assert.equal($('#state').textContent, '視聴中')
})

test('repeated WHEP conflicts stop after three retries', async t => {
  const { $, requests, advance } = await launch(t, { whep: [409, 409, 409, 409] })
  for (const delay of [1000, 2000, 4000, 10000]) await advance(delay)
  assert.equal(requests.filter(r => r.startsWith('WHEP')).length, 4)
  assert.equal($('#message').textContent, '接続できませんでした')
  assert.equal($('#action').textContent, '再試行')
})

test('only a session creation conflict displays another viewer and stops', async t => {
  const { $, requests, advance } = await launch(t, { creates: [409] })
  await advance(10000)
  assert.deepEqual(requests, ['create 1 409'])
  assert.match($('#message').textContent, /ほかの端末/)
  assert.equal($('#state').textContent, '停止中')
})

function entries(name) {
  return performance.getEntriesByName('livue-' + name)
}

function timing(name) {
  const records = entries(name)
  assert.equal(records.length, 1, name)
  assert.equal(records[0].detail, null)
  return records[0]
}

test('selection starts before teardown and measures only the latest click', async t => {
  const { $ } = await launch(t, {})
  assert.equal(entries('select').length, 0)
  const initial = timing('request')
  const video = $('video')
  const frames = []
  video.requestVideoFrameCallback = fn => frames.push(fn)
  const buttons = $('#channels').children
  buttons[1].click()
  const first = timing('select')
  assert.equal(entries('request').length, 0)
  assert.equal(entries('frame').length, 0)
  await settle()
  assert.ok(timing('request').startTime >= first.startTime)
  assert.notEqual(timing('request'), initial)
  buttons[0].click()
  buttons[1].click()
  const last = timing('select')
  assert.notEqual(first, last)
  await settle()
  assert.equal(frames.length, 2)
  frames[0]()
  assert.equal(entries('select-to-frame').length, 0)
  frames[1]()
  const measurement = timing('select-to-frame')
  assert.equal(measurement.startTime, last.startTime)
  assert.equal(measurement.duration, timing('frame').startTime - last.startTime)
  buttons[0].click()
  await settle()
  $('#stop').click()
  frames[2]()
  assert.equal(entries('select-to-frame').length, 0)
  assert.equal(entries('frame').length, 0)
})

test('manual playback measures only a fresh frame, even if play resolves later', async t => {
  const { $ } = await launch(t, {})
  const video = $('video')
  Object.defineProperty(video, 'paused', { value: true })
  const frames = []
  video.requestVideoFrameCallback = fn => frames.push(fn)
  video.play = async () => { throw new Error('Denied') }
  $('#channels').children[1].click()
  await settle()
  const selection = timing('select')
  const request = timing('request')
  $('#action').click()
  await settle()
  const rejected = timing('play')
  let resolve
  video.play = () => new Promise(done => { resolve = done })
  $('#action').click()
  const play = timing('play')
  assert.notEqual(play, rejected)
  frames[0]()
  frames[1]()
  assert.equal(entries('frame').length, 0)
  frames[2]()
  const afterFrame = performance.now()
  assert.equal(entries('select-to-frame').length, 0)
  resolve()
  await settle()
  assert.equal(timing('request'), request)
  const end = timing('frame').startTime
  assert.ok(end <= afterFrame)
  assert.equal(timing('select-to-frame').duration, end - selection.startTime)
  assert.equal(timing('play-to-frame').duration, end - play.startTime)
})

for (const automatic of [true, false]) {
  test('a new request after a failed selection has separate timing, automatic=' + automatic, async t => {
    const { $, advance } = await launch(t, { whep: [201, 409, 201] })
    $('#channels').children[1].click()
    await settle()
    const failed = timing('request')
    assert.equal(entries('select-to-frame').length, 0)
    if (automatic) await advance(1000)
    else {
      $('#action').click()
      await advance(1000)
    }
    assert.notEqual(timing('request'), failed)
    assert.equal(entries('select').length, 0)
    assert.equal(entries('select-to-frame').length, 0)
    assert.equal(timing('retry-to-frame').duration, timing('frame').startTime - timing('retry').startTime)
  })
}

test('quality conflicts rejoin the active stream and stopped players stay stopped', async t => {
  const { $, qualities, codecs, apply, advance } = await launch(t, { creates: [201, 'shared', 201] })
  apply('1080p', 'av1')
  await settle()
  assert.deepEqual(qualities.slice(1), ['1080p', '540p'])
  assert.deepEqual(codecs, ['h264', 'av1', 'h265'])
  assert.equal($('#summary').textContent, '540p · H.265')
  assert.equal($('#notice').hidden, false)
  await advance(4000)
  assert.equal($('#notice').hidden, true)
  $('#stop').click()
  apply('720p', 'h264')
  await settle()
  assert.equal(qualities.length, 3)
})

test('experimental playback failures offer H.264 without changing quality', async t => {
  const { $, qualities, codecs, apply } = await launch(t, { whep: [201, 400, 201] })
  apply('540p', 'av1')
  await settle()
  assert.equal($('#action').textContent, 'H.264 で再生')
  $('#action').click()
  await settle()
  assert.deepEqual(qualities, ['720p', '540p', '540p'])
  assert.deepEqual(codecs, ['h264', 'av1', 'h264'])
  assert.equal($('#state').textContent, '視聴中')
})

test('H.264 recovery does not rejoin an incompatible shared codec', async t => {
  const { $, codecs, apply } = await launch(t, { creates: [201, 201, 'shared'], whep: [201, 400] })
  apply('720p', 'h265')
  await settle()
  $('#action').click()
  await settle()
  assert.deepEqual(codecs, ['h264', 'h265', 'h264'])
  assert.match($('#message').textContent, /ほかの端末/)
})

test('bitrate changes apply once, then follow the shared stream', async t => {
  const { $, rates, apply } = await launch(t, { creates: [201, 'shared', 201] })
  apply('720p', 'h264', 7)
  await settle()
  assert.deepEqual(rates, [0, 8000, 1500])
  $('#configure').click()
  await nextTick()
  assert.equal($('#rate').textContent, '1.5 Mbps')
  assert.equal($('#bitrate').value, '3')
})

test('preview uses the server recommendations and keeps manual rates independent', async t => {
  const { $, rates, change, slide } = await launch(t, {})
  $('#configure').click()
  await nextTick()
  assert.equal($('#rate').textContent, '推奨 · 2.5 Mbps')
  change('codec', 'av1')
  await nextTick()
  assert.equal($('#rate').textContent, '推奨 · 1.7 Mbps')
  assert.match($('#usage').textContent, /0\.81 GB/)
  change('quality', '540p')
  await nextTick()
  assert.equal($('#rate').textContent, '推奨 · 0.95 Mbps')
  slide(3)
  change('codec', 'h265')
  await nextTick()
  assert.equal($('#rate').textContent, '1.5 Mbps')
  assert.deepEqual(rates, [0])
})

test('first request restores channel and manual playback settings', async t => {
  const storage = new Map([
    ['livue.channel', '2'],
    ['livue.playback', JSON.stringify({ quality: '1080p', codec: 'av1', bitrateKbps: 5000 })],
  ])
  const { $, requests, qualities, codecs, rates } = await launch(t, { storage })
  assert.equal(requests[0], 'create 2 201')
  assert.deepEqual([qualities, codecs, rates], [['1080p'], ['av1'], [5000]])
  $('#configure').click()
  await nextTick()
  assert.equal($('#rate').textContent, '5 Mbps')
  $('#cancel').click()
})

test('shared playback leaves the applied preference and recommended mode intact', async t => {
  const storage = new Map()
  const { $, apply } = await launch(t, { storage, creates: [201, 'shared', 201] })
  apply('1080p', 'av1')
  await settle()
  assert.equal($('#summary').textContent, '540p · H.265')
  assert.deepEqual(JSON.parse(storage.get('livue.playback')), { quality: '1080p', codec: 'av1', bitrateKbps: 0 })
  $('#stop').click()
  apply('540p', 'h265', 3)
  assert.deepEqual(JSON.parse(storage.get('livue.playback')), { quality: '540p', codec: 'h265', bitrateKbps: 1500 })
})

test('explicit H.264 recovery saves the codec and preserves bitrate', async t => {
  const storage = new Map()
  const { $, apply } = await launch(t, { storage, whep: [201, 400, 201] })
  apply('540p', 'av1', 1)
  await settle()
  $('#action').click()
  await settle()
  assert.deepEqual(JSON.parse(storage.get('livue.playback')), { quality: '540p', codec: 'h264', bitrateKbps: 500 })
})

for (const [name, storage] of [
  ['malformed', new Map([['livue.playback', '{']])],
  ['invalid', new Map([['livue.playback', JSON.stringify({ quality: '1080p', codec: 'av1', bitrateKbps: 123 })]])],
  ['blocked', { get() { throw Error() }, set() { throw Error() } }],
]) {
  test(name + ' storage does not prevent playback or settings changes', async t => {
    const { $, qualities, codecs, rates, apply } = await launch(t, { storage })
    assert.deepEqual([qualities, codecs, rates], [['720p'], ['h264'], [0]])
    apply('540p', 'h265', 2)
    await settle()
    assert.equal($('#state').textContent, '視聴中')
  })
}

test('migrate preferences from the previous name and prefer Livue on subsequent loads', async t => {
  const prefs = { quality: '540p', codec: 'h265', bitrateKbps: 1500 }
  const storage = new Map([['sugutv.playback', JSON.stringify(prefs)], ['sugutv.channel', '2']])
  const { requests, rates } = await launch(t, { storage })
  assert.equal(requests[0], 'create 2 201')
  assert.deepEqual(rates, [1500])
  assert.equal(storage.get('livue.channel'), '2')
  assert.deepEqual(JSON.parse(storage.get('livue.playback')), prefs)
})

test('Livue values win over previous settings', async t => {
  const storage = new Map([
    ['sugutv.playback', JSON.stringify({ quality: '540p', codec: 'av1', bitrateKbps: 8000 })],
    ['sugutv.channel', '2'], ['livue.channel', '1'],
    ['livue.playback', JSON.stringify({ quality: '720p', codec: 'h264', bitrateKbps: 0 })],
  ])
  const { requests, qualities, codecs, rates } = await launch(t, { storage })
  assert.equal(requests[0], 'create 1 201')
  assert.deepEqual([qualities, codecs, rates], [['720p'], ['h264'], [0]])
})

function mockAudio(t, { fail = false, initialState = 'running', failResume = false } = {}) {
  const sinks = []
  vi.stubGlobal('Audio', class {
    constructor() { sinks.push(this) }
    pause() {}
    async play() {}
  })
  const curves = [], outputs = [], gains = [], contexts = [], connectedToDestination = []
  vi.spyOn(Peer.prototype, 'setRemoteDescription').mockImplementation(async function () {
    this.ontrack({ track: { kind: 'video' } })
    this.ontrack({ track: { kind: 'audio', original: true } })
  })
  t.onTestFinished(() => vi.restoreAllMocks())
  vi.stubGlobal('AudioContext', class {
    state = initialState
    destination = { kind: 'speaker' }
    constructor() { contexts.push(this) }
    createMediaStreamSource() {
      if (fail) throw new Error('Audio processing unavailable')
      return { connect: node => node, disconnect() {} }
    }
    createWaveShaper() {
      return { set curve(value) { curves.push(value) }, connect: node => node, disconnect() {} }
    }
    createGain() {
      const node = {
        gain: { value: 1 },
        connect: target => {
          if (target === this.destination) connectedToDestination.push(node)
          return target
        },
        disconnect() {},
      }
      gains.push(node)
      return node
    }
    createMediaStreamDestination() {
      const track = { kind: 'audio', stop: vi.fn() }
      outputs.push(track)
      return { stream: { getAudioTracks: () => [track] }, disconnect() {} }
    }
    async resume() {
      if (failResume) throw new Error('Resume blocked')
      this.state = 'running'
      this.onstatechange?.()
    }
    async close() {
      this.state = 'closed'
    }
  })
  return { curves, outputs, gains, contexts, sinks, connectedToDestination }
}

test('audio boost changes locally, limits peaks and follows channel switches', async t => {
  const { curves, outputs } = mockAudio(t)
  const storage = new Map()
  const { $, change, requests } = await launch(t, { storage })
  function selectBoost(db) {
    $('#configure').click()
    change('boost', db)
    $('#options').dispatchEvent(new Event('submit', { cancelable: true }))
  }
  const tracks = () => $('video').srcObject.tracks.filter(track => track.kind === 'audio')
  const original = tracks()[0]
  selectBoost(6)
  assert.equal($('video').muted, true)
  $('#sound').click()
  selectBoost(12)
  assert.deepEqual(tracks(), [outputs[0]])
  assert.deepEqual(requests, ['create 1 201', 'WHEP 201'])
  assert.equal(storage.get('livue.boost'), '12')
  for (const db of [6, 12]) {
    const curve = curves.find(c => Math.abs(c[(c.length - 1) * 9 / 16] - 0.125 * 10 ** (db / 20)) < 0.0001)
    assert.ok(curve)
    assert.ok(Math.max(...curve) <= 1 && Math.min(...curve) >= -1)
  }
  selectBoost(0)
  assert.deepEqual(tracks(), [original])
  assert.equal(outputs[0].stop.mock.calls.length, 1)
  selectBoost(6)
  $('#channels').children[1].click()
  await settle()
  assert.equal(outputs[1].stop.mock.calls.length, 1)
  assert.deepEqual(tracks(), [outputs[2]])
  assert.equal($('video').muted, false)
})

test('saved boost waits for unmute and keeps normal audio if processing fails', async t => {
  mockAudio(t, { fail: true })
  const { $ } = await launch(t, { storage: new Map([['livue.boost', '6']]) })
  assert.match($('#sound').textContent, /\+6 dB/)
  $('#sound').click()
  await nextTick()
  assert.equal($('video').muted, false)
  assert.ok($('video').srcObject.tracks.some(track => track.original))
  assert.doesNotMatch($('#sound').textContent, /dB/)
  assert.ok($('#settings [role=alert]'))
})

for (const [mode, userAgent] of Object.entries({
  desktop: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Safari/605.1.15',
  mobile: 'Mozilla/5.0 (iPad; CPU OS 18_6 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.6 Mobile/15E148 Safari/604.1',
})) {
  test('iPad Safari in ' + mode + ' mode boosts directly without mutating the video stream', async t => {
    const audioSession = { type: 'auto' }
    vi.stubGlobal('navigator', { userAgent, audioSession })
    const { curves, outputs, gains, contexts, sinks, connectedToDestination } = mockAudio(t, { initialState: 'suspended' })
    const storage = new Map()
    const { $, change, requests } = await launch(t, { storage })
    function selectBoost(db) {
      $('#configure').click()
      change('boost', db)
      $('#options').dispatchEvent(new Event('submit', { cancelable: true }))
    }
    const video = $('video')
    const original = video.srcObject.tracks.find(track => track.original)
    assert.ok(original)

    // Selecting boost while muted defers AudioContext startup until unmute.
    selectBoost(6)
    assert.equal(contexts.length, 0)
    assert.equal(video.muted, true)

    // Unmuting resumes AudioContext and routes directly to context.destination.
    $('#sound').click()
    await settle()
    await nextTick()
    assert.equal(audioSession.type, 'playback')
    assert.equal(contexts.length, 1)
    assert.equal(outputs.length, 0)
    assert.equal(sinks.length, 0)
    assert.equal(connectedToDestination.length, 1)
    assert.equal(gains[0].gain.value, 1)
    assert.equal(video.muted, true)
    assert.equal($('#sound').getAttribute('aria-label'), '消音')
    assert.deepEqual(video.srcObject.tracks.filter(track => track.kind === 'audio'), [original])

    // Volumechange from keeping the video element muted does not revert UI state.
    video.dispatchEvent(new Event('volumechange'))
    await nextTick()
    assert.equal($('#sound').getAttribute('aria-label'), '消音')
    assert.equal(gains[0].gain.value, 1)

    // Pause and play sync with the direct Web Audio gain.
    video.dispatchEvent(new Event('pause'))
    assert.equal(gains[0].gain.value, 0)
    video.dispatchEvent(new Event('play'))
    assert.equal(gains[0].gain.value, 1)

    // Muting silences via GainNode without disconnecting or swapping tracks.
    $('#sound').click()
    await nextTick()
    assert.equal($('#sound').getAttribute('aria-label'), '音声をオン')
    assert.equal(gains[0].gain.value, 0)
    $('#sound').click()
    await nextTick()
    assert.equal($('#sound').getAttribute('aria-label'), '消音')
    assert.equal(gains[0].gain.value, 1)

    // Raising boost updates curve locally without recreating the session.
    selectBoost(12)
    assert.equal(curves.length, 2)
    assert.deepEqual(requests, ['create 1 201', 'WHEP 201'])
    contexts[0].state = 'interrupted'
    contexts[0].onstatechange()
    assert.equal(gains[0].gain.value, 0)
    assert.equal(video.muted, false)
    document.dispatchEvent(new Event('visibilitychange'))
    await settle()
    assert.equal(contexts[0].state, 'running')
    assert.equal(gains[0].gain.value, 1)
    assert.equal(video.muted, true)

    // Channel switch keeps the original audio track untouched and boosts the new track.
    $('#channels').children[1].click()
    await settle()
    assert.equal(outputs.length, 0)
    assert.equal(sinks.length, 0)
    assert.equal(gains.at(-1).gain.value, 1)
    assert.equal(video.muted, true)
    assert.equal(video.srcObject.tracks.filter(track => track.kind === 'audio').length, 1)
    assert.equal(video.srcObject.tracks.find(track => track.kind === 'audio').original, true)

    // Turning boost off restores normal playback on the video element.
    selectBoost(0)
    assert.equal(video.muted, false)
    assert.equal($('#sound').getAttribute('aria-label'), '消音')
    assert.deepEqual(requests.filter(r => r.startsWith('create ')), ['create 1 201', 'create 2 201'])
  })
}

test('iPad Safari unmutes with normal audio if resuming saved boost fails', async t => {
  vi.stubGlobal('navigator', {
    userAgent: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Safari/605.1.15',
  })
  const { outputs, sinks } = mockAudio(t, { initialState: 'suspended', failResume: true })
  const { $ } = await launch(t, { storage: new Map([['livue.boost', '12']]) })
  $('#sound').click()
  await settle()
  await nextTick()
  assert.equal(outputs.length, 0)
  assert.equal(sinks.length, 0)
  assert.equal($('video').muted, false)
  assert.equal($('#sound').getAttribute('aria-label'), '消音')
  assert.doesNotMatch($('#sound').textContent, /dB/)
  assert.ok($('#settings [role=alert]'))
})
