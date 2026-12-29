// node --test ui/tests/player.test.mjs (Node 24+)
import test from 'node:test'
import assert from 'node:assert/strict'
import { setImmediate as settle } from 'node:timers/promises'
import { Player, gather, operationKey, playStream } from '../src/player.js'

// Keep the real ownership queue and HTTP handling, omitting only WebRTC.
function setup(t) {
  const calls = [], errors = [], started = []
  let owner
  const network = { loseCreates: 0, loseDeletes: 0, otherViewer: false }
  t.mock.method(globalThis, 'fetch', async (url, options) => {
    if (options.method === 'DELETE') {
      calls.push(['delete', url])
      if (network.loseDeletes > 0) {
        network.loseDeletes--
        throw new TypeError('Offline')
      }
      if (url === '/api/sessions/' + owner?.key) owner = null
      return new Response(null, { status: 204 })
    }
    const { serviceId } = JSON.parse(options.body)
    const key = options.headers['Idempotency-Key']
    calls.push(['create', serviceId, key])
    if (network.otherViewer || (owner && owner.key !== key)) return new Response(null, { status: 409 })
    owner ??= { key, serviceId }
    if (network.loseCreates > 0) {
      network.loseCreates--
      throw new TypeError('Response lost')
    }
    return Response.json({ id: key, state: 'ready' }, { status: 201 })
  })
  class Viewer extends Player {
    async prepare() {}
    async start(session) { started.push(owner.serviceId) }
  }
  let viewer
  function select(id) {
    viewer?.close()
    viewer = new Viewer(id, null, error => {
      errors.push(error.state || error.status)
      viewer.close()
    })
  }
  t.after(async () => {
    network.loseCreates = network.loseDeletes = 0
    viewer?.close()
    await settle()
  })
  return { network, select, calls, errors, started }
}

test('retry a lost DELETE before creating the next session', async t => {
  const { network, select, calls, errors, started } = setup(t)
  select(1)
  await settle()
  network.loseDeletes = 1
  select(2)
  await settle()
  assert.deepEqual(calls.map(c => c[0]), ['create', 'delete', 'delete', 'create'])
  assert.deepEqual(started, [1, 2])
  assert.deepEqual(errors, [])
})

test('recover a superseded create after losing both successful responses', async t => {
  const { network, select, calls, errors, started } = setup(t)
  network.loseCreates = 2
  select(1)
  await Promise.resolve() // first request in flight
  select(2)
  select(3)
  await settle()
  const key = calls[0][2]
  assert.deepEqual(calls.slice(0, 3), Array(3).fill(['create', 1, key]))
  assert.deepEqual(calls[3], ['delete', '/api/sessions/' + key])
  assert.deepEqual(started, [3])
  assert.deepEqual(errors, [])
})

for (const failure of ['loseDeletes', 'loseCreates']) {
  test(failure + ': bounded attempts, then recover only the latest selection', async t => {
    const { network, select, calls, errors, started } = setup(t)
    network[failure] = Infinity
    select(1)
    await settle()
    select(2)
    await settle()
    assert.equal(errors.at(-1), 'unresolved')
    assert.ok(calls.length <= 6)
    assert.ok(!calls.some(c => c[1] === 2))
    network[failure] = 0
    select(2)
    select(3)
    await settle()
    assert.equal(started.at(-1), 3)
    assert.ok(!started.includes(2))
    assert.ok(!errors.includes('busy'))
    const recovery = calls.slice(0, -1).filter(c => c[0] === 'create')
    assert.ok(recovery.every(c => c[2] === calls[0][2]))
  })
}

test('an independent viewer still returns a real 409', async t => {
  const { network, select, calls, errors } = setup(t)
  network.otherViewer = true
  select(1)
  await settle()
  assert.deepEqual(errors, ['busy'])
  assert.equal(calls.length, 1)
})

test('a candidate at 4.8 s without complete still gets the full 400 ms', async t => {
  t.mock.timers.enable({ apis: ['setInterval', 'Date'], now: 0 })
  t.mock.method(performance, 'now', () => Date.now())
  const pc = Object.assign(new EventTarget(), { iceGatheringState: 'gathering', localDescription: { sdp: '' } })
  let ready = false
  const done = gather(pc, new AbortController().signal).then(() => { ready = true })
  t.mock.timers.tick(4750)
  pc.localDescription.sdp = 'a=candidate:host'
  t.mock.timers.tick(50)
  t.mock.timers.tick(350)
  await Promise.resolve()
  assert.equal(ready, false)
  t.mock.timers.tick(50)
  await done
  assert.equal(ready, true)
})

for (const fresh of [true, false]) {
  test('manual playback after denial, fresh frame = ' + fresh, async t => {
    t.mock.timers.enable({ apis: ['setTimeout'] })
    let retry, callback, live = 0, failed = 0
    const player = Object.assign(Object.create(Player.prototype), {
      signal: new AbortController().signal, onError: () => failed++,
    })
    const video = {
      paused: true,
      requestVideoFrameCallback(fn) { callback = fn; return 1 },
      cancelVideoFrameCallback() {},
      async play() {
        if (!retry) {
          callback() // poster before autoplay rejection
          throw new Error('Denied')
        }
      },
    }
    playStream(player, video, {}, () => live++, fn => { retry = fn })
    await settle()
    t.mock.timers.tick(25000)
    assert.equal(failed, 0)
    const stale = callback
    await retry()
    stale()
    assert.equal(live, 0)
    if (fresh) callback()
    t.mock.timers.tick(20000)
    assert.equal(live, fresh ? 1 : 0)
    assert.equal(failed, fresh ? 0 : 1)
  })
}

test('LAN HTTP uses 16 random bytes with UUID v4 version and variant bits', () => {
  const httpCrypto = {
    getRandomValues(bytes) {
      assert.equal(bytes.length, 16)
      return bytes.map((_, i) => i)
    },
  }
  assert.equal(operationKey(httpCrypto), '00010203-0405-4607-8809-0a0b0c0d0e0f')
  assert.equal(operationKey({ getRandomValues: bytes => bytes.fill(255) }),
    'ffffffff-ffff-4fff-bfff-ffffffffffff')
  assert.throws(() => operationKey({}), TypeError)
})

test('secure origins continue to use native randomUUID', () => {
  assert.equal(operationKey({ randomUUID: () => 'native' }), 'native')
})
