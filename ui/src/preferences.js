export const codecs = { h264: 'H.264', h265: 'H.265', av1: 'AV1' }
export const resolutions = ['540p', '720p', '1080p']
export const rates = [0, 500, 1000, 1500, 2000, 2500, 5000, 8000]

export function save(key, value) {
  try { localStorage.setItem('livue.' + key, value) } catch {}
}

function read(key) {
  try {
    return localStorage.getItem('livue.' + key) ?? localStorage.getItem('sugutv.' + key)
  } catch {}
}

export function savedChannel() {
  return read('channel')
}

export function savedSettings() {
  try {
    const value = JSON.parse(read('playback'))
    if (resolutions.includes(value?.quality) && typeof value.codec === 'string' &&
        Object.hasOwn(codecs, value.codec) && rates.includes(value.bitrateKbps)) {
      const { quality, codec, bitrateKbps } = value
      const settings = { quality, codec, bitrateKbps }
      if (localStorage.getItem('livue.playback') == null) saveSettings(settings)
      return settings
    }
  } catch {}
}

export function saveSettings(settings) {
  save('playback', JSON.stringify(settings))
}

export const boostLevels = [0, 6, 12]

export function savedBoost() {
  const db = Number(read('boost'))
  return boostLevels.includes(db) ? db : 0
}
