<script setup>
import { computed, nextTick, ref } from 'vue'
import { boostLevels, codecs, rates, resolutions } from '../preferences.js'
import Button from './Button.vue'

const props = defineProps({ preferences: Object, recommended: Object, boost: Number, supported: Boolean, boostError: Boolean })
const emit = defineEmits(['apply'])
const dialog = ref(null)
const quality = ref('720p')
const codec = ref('h264')
const boost = ref(0)
const index = ref(0)
const rate = computed(() => rates[index.value] || props.recommended[quality.value][codec.value])
const label = computed(() => (index.value ? '' : '推奨 · ') + rate.value / 1000 + ' Mbps')
const usage = computed(() => ((rate.value + 96) * 0.00045).toFixed(2))

function open() {
  boost.value = props.boost
  quality.value = props.preferences.quality
  codec.value = props.preferences.codec
  index.value = rates.indexOf(props.preferences.bitrateKbps)
  nextTick(() => dialog.value?.showModal())
}
function submit() {
  dialog.value.close()
  emit('apply', { quality: quality.value, codec: codec.value, bitrateKbps: rates[index.value] }, boost.value)
}
defineExpose({ open, isOpen: () => dialog.value.open })
</script>

<template>
  <dialog ref="dialog" id="settings" aria-labelledby="title" class="m-auto w-[424px] max-w-[calc(100vw-24px)] rounded-2xl border border-white/10 bg-[#1a1c22] text-zinc-100 shadow-2xl backdrop:bg-black/65 backdrop:backdrop-blur-sm">
    <form id="options" @submit.prevent="submit">
      <h2 id="title" class="text-lg leading-6 font-bold">再生設定</h2>
      <div class="preferences">
        <fieldset>
          <legend>解像度</legend>
          <div class="segments">
            <label v-for="item in resolutions" :key="item">
              <input v-model="quality" type="radio" name="quality" :value="item">{{ item }}
            </label>
          </div>
        </fieldset>
        <fieldset>
          <legend>映像コーデック</legend>
          <div class="segments">
            <label v-for="(name, key) in codecs" :key="key">
              <input v-model="codec" type="radio" name="codec" :value="key">{{ name }}
            </label>
          </div>
          <p class="mt-2 text-xs leading-5 text-zinc-400">H.265 と AV1 は実験機能です。</p>
        </fieldset>
        <div>
          <div class="flex flex-wrap items-baseline justify-between gap-x-2 gap-y-1 text-sm">
            <label for="bitrate" class="font-medium">映像ビットレート</label>
            <output id="rate" for="bitrate" class="font-semibold text-sky-300 tabular-nums">{{ label }}</output>
          </div>
          <input id="bitrate" type="range" min="0" :max="rates.length - 1" step="1" v-model.number="index"
                 :aria-valuetext="label" :style="{ '--fill': index / (rates.length - 1) * 100 + '%' }" aria-describedby="usage">
          <div class="ticks" aria-hidden="true">
            <span v-for="value in rates" :key="value">{{ value ? value / 1000 : '推奨' }}</span>
          </div>
          <p id="usage" class="mt-4 text-xs text-zinc-400 tabular-nums">音声込みで約 {{ usage }} GB / 時間</p>
        </div>
        <fieldset>
          <legend>音量ブースト</legend>
          <div v-if="supported" class="segments">
            <label v-for="db in boostLevels" :key="db">
              <input v-model="boost" type="radio" name="boost" :value="db">{{ db ? '+' + db + ' dB' : 'オフ' }}
            </label>
          </div>
          <p v-if="!supported" class="text-xs text-zinc-400">このブラウザでは利用できません。</p>
          <p v-else-if="boostError" role="alert" class="mt-2 text-xs text-amber-300">ブーストを開始できなかったため、通常の音量で再生します。</p>
        </fieldset>
      </div>
      <div class="actions grid grid-cols-2 gap-3">
        <Button id="cancel" variant="secondary" @click="dialog.close()" type="button">キャンセル</Button>
        <Button type="submit">適用</Button>
      </div>
    </form>
  </dialog>
</template>
