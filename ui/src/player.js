// Keep server-side ownership changes serialized, including a late POST response.
// A cancelled POST may still create a session, so wait for its ID before moving on.
let ownership = Promise.resolve()
// At most one session can be unresolved. Only the ownership queue changes it.
let pending

export async function request(url, options = {}) {
  const response = await fetch(url, {
    cache: 'no-store', redirect: 'error', mode: 'same-origin',
    signal: AbortSignal.timeout(12000), ...options,
  })
  if (!response.ok) throw Object.assign(new Error('HTTP error'), {
    status: response.status,
    quality: response.headers.get('Livue-Quality'),
    codec: response.headers.get('Livue-Codec'),
    bitrateKbps: Number(response.headers.get('Livue-Bitrate-Kbps')),
  })
  return response
}

async function remove(url) {
  if (!url) return true
  try {
    await request(url, { method: 'DELETE', keepalive: true, signal: AbortSignal.timeout(3000) })
    return true
  } catch (error) {
    return error.status === 404 || error.status === 410
  }
}

function localURL(path, base = location.href) {
  if (!path) throw new Error('Missing URL')
  const url = new URL(path, base)
  if (url.origin !== location.origin) throw new Error('Invalid origin')
  return url.href
}

// Some WebKit builds emit host candidates but never signal completion.
// Wait for candidates in the actual SDP, then allow a short gathering window.
export function gather(pc, signal) {
  return new Promise((resolve, reject) => {
    let first
    const started = performance.now()
    const poll = setInterval(check, 50)
    function check() {
      const now = performance.now()
      const hasCandidate = /^a=candidate:\S+/m.test(pc.localDescription?.sdp)
      if (hasCandidate) first ??= now
      const complete = pc.iceGatheringState === 'complete'
      if (signal.aborted) reject(signal.reason)
      else if (hasCandidate && (complete || now - first >= 400)) resolve()
      else if (!hasCandidate && (complete || now - started >= 5000)) {
        reject(Object.assign(new Error('No ICE candidates'), { state: 'no-candidates' }))
      } else return
      clearInterval(poll)
      signal.removeEventListener('abort', check)
      pc.removeEventListener('icegatheringstatechange', check)
    }
    signal.addEventListener('abort', check)
    pc.addEventListener('icegatheringstatechange', check)
    check()
  })
}

function unresolved() {
  return Object.assign(new Error('Session release unconfirmed'), { state: 'unresolved' })
}

// LAN HTTP origins lack randomUUID(), but still expose getRandomValues().
export function operationKey(random = crypto) {
  if (typeof random.randomUUID === 'function') return random.randomUUID()
  const bytes = random.getRandomValues(new Uint8Array(16))
  bytes[6] = (bytes[6] & 0x0f) | 0x40
  bytes[8] = (bytes[8] & 0x3f) | 0x80
  const hex = Array.from(bytes, byte => byte.toString(16).padStart(2, '0')).join('')
  return [hex.slice(0, 8), hex.slice(8, 12), hex.slice(12, 16), hex.slice(16, 20), hex.slice(20)].join('-')
}

async function createSession(operation) {
  const options = {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'Idempotency-Key': operation.key },
    body: JSON.stringify({ serviceId: operation.serviceId, quality: operation.quality, codec: operation.codec, bitrateKbps: operation.bitrateKbps }),
  }
  for (let attempt = 0; attempt < 2; attempt++) {
    try {
      const session = await (await request('/api/sessions', options)).json()
      if (!session.id) throw new Error('Missing session')
      operation.url = '/api/sessions/' + encodeURIComponent(session.id)
      return session
    } catch (error) {
      if (error.status === 409) error.state = 'busy'
      if (error.status && error.status < 500) throw error
      if (!attempt && error.status === 503) throw error
    }
  }
  pending = operation
  throw unresolved()
}

// Replay the original operation if the server may have created an unknown ID.
// The server checks existing keys before validating channel availability.
// With unchanged valid JSON and UUID, a 400 here means the channel disappeared.
// A 409 or 410 likewise leaves no matching live session to release.
async function releaseSession(operation) {
  if (!operation.url) {
    try {
      await createSession(operation)
    } catch (error) {
      if ([400, 409, 410].includes(error.status)) pending = null
      return
    }
  }
  for (let attempt = 0; attempt < 2; attempt++) {
    if (await remove(operation.url)) {
      pending = null
      return
    }
  }
  pending = operation
}

export class Player {
  constructor(serviceId, onStream, onError, { quality, codec, bitrateKbps, onAudio } = {}) {
    this.onStream = onStream
    this.onAudio = onAudio
    this.onError = onError
    this.controller = new AbortController()
    this.signal = this.controller.signal
    ownership = ownership.then(async () => {
      if (this.signal.aborted) return
      if (pending) {
        await releaseSession(pending)
        this.signal.throwIfAborted()
        if (pending) throw unresolved()
      }
      performance.mark('livue-request')
      const offer = this.prepare()
      offer.catch(error => this.fail(error))
      this.operation = { serviceId, quality, codec, bitrateKbps, key: operationKey() }
      const session = await createSession(this.operation)
      this.url = this.operation.url
      if (this.signal.aborted) return
      this.heartbeat = setInterval(() => this.ping(), 10000)
      this.start(session, offer).catch(error => this.fail(error))
    }).catch(error => this.fail(error))
  }

  fail(error) {
    if (!this.signal.aborted) this.onError(error)
  }

  async ping() {
    if (this.pinging || this.signal.aborted) return
    this.pinging = true
    try {
      await request(this.url + '/heartbeat', { method: 'POST', signal: AbortSignal.timeout(8000) })
    } catch (error) {
      this.fail(error)
    } finally {
      this.pinging = false
    }
  }

  async start(session, offer) {
    const { signal } = this
    this.watchStartup()
    while (session.state === 'starting') {
      session = await (await request(this.url + '?wait=ready', { signal })).json()
    }
    signal.throwIfAborted()
    if (session.state !== 'ready') {
      throw Object.assign(new Error('Unavailable'), { state: session.state })
    }

    const url = localURL(session.whepUrl)
    const pc = await offer
    signal.throwIfAborted()
    const response = await request(url, {
      method: 'POST', headers: { 'Content-Type': 'application/sdp' },
      body: pc.localDescription.sdp,
    })
    if (response.status !== 201) throw new Error('Invalid answer')
    this.resource = localURL(response.headers.get('Location'), url)
    if (signal.aborted) return remove(this.resource)
    const sdp = await response.text()
    signal.throwIfAborted()
    await pc.setRemoteDescription({ type: 'answer', sdp })
  }

  async prepare() {
    const { signal } = this
    const pc = this.pc = new RTCPeerConnection({ iceServers: [] })
    const stream = new MediaStream()
    pc.ontrack = ({ track }) => {
      if (signal.aborted) return
      stream.addTrack(track)
      track.onended = () => this.fail(new Error('Track ended'))
      if (track.kind === 'audio') this.onAudio?.(stream, track)
      if (track.kind === 'video') this.onStream(stream)
    }
    pc.oniceconnectionstatechange = () => {
      if (signal.aborted) return
      clearTimeout(this.disconnected)
      switch (pc.iceConnectionState) {
        case 'connected':
        case 'completed':
          if (!this.connected) performance.mark('livue-ice')
          this.connected = true
          break
        case 'failed':
          this.fail(new Error('ICE failed'))
          break
        case 'disconnected':
          this.disconnected = setTimeout(() => this.fail(new Error('Disconnected')), 3000)
      }
    }
    pc.addTransceiver('video', { direction: 'recvonly' })
    pc.addTransceiver('audio', { direction: 'recvonly' })
    await pc.setLocalDescription(await pc.createOffer())
    signal.throwIfAborted()
    await gather(pc, signal)
    signal.throwIfAborted()
    return pc
  }

  watchStartup() {
    clearTimeout(this.timer)
    this.timer = setTimeout(() => this.fail(new Error('Startup timeout')), 20000)
  }

  ready() {
    clearTimeout(this.timer)
  }

  close(leaving) {
    if (this.signal.aborted) return
    this.controller.abort()
    clearInterval(this.heartbeat)
    clearTimeout(this.timer)
    clearTimeout(this.disconnected)
    if (this.pc) {
      this.pc.ontrack = this.pc.oniceconnectionstatechange = null
      this.pc.close()
    }
    // Start both keepalive requests before the page can be frozen.
    if (leaving && this.url) {
      ownership = Promise.all([ownership, remove(this.resource), releaseSession(this.operation)])
      return
    }
    ownership = ownership.then(async () => {
      await remove(this.resource)
      if (this.url || (this.operation && pending === this.operation)) await releaseSession(this.operation)
    })
  }
}

// Each play attempt must receive its own frame. A blocked autoplay can still
// render a poster frame, which must never confirm the subsequent manual play.
export function playStream(player, video, stream, onLive, onBlocked) {
  video.srcObject = stream
  let frame
  let attempt = 0
  function cancel() {
    attempt++
    if (frame != null) video.cancelVideoFrameCallback(frame)
    frame = null
    video.onplaying = null
  }
  player.signal.addEventListener('abort', cancel, { once: true })
  async function play() {
    if (player.signal.aborted) return
    cancel()
    const generation = attempt
    player.watchStartup()
    let playing = false
    let renderedAt
    function check() {
      if (generation !== attempt || !playing || renderedAt == null) return
      cancel()
      player.ready()
      onLive(renderedAt)
    }
    function firstFrame() {
      if (generation !== attempt) return
      frame = null
      renderedAt = performance.now()
      check()
    }
    if (video.requestVideoFrameCallback) frame = video.requestVideoFrameCallback(firstFrame)
    else video.onplaying = firstFrame
    try {
      await video.play()
      playing = true
      check()
    } catch {
      if (generation !== attempt || !video.paused) return
      cancel()
      player.ready()
      onBlocked(play)
    }
  }
  play()
}
