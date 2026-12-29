<script setup>
// Adapted from shadcn-vue's new-york-v4 Button (see LICENSE.shadcn-vue).
import { Primitive } from 'reka-ui'
import { cva } from 'class-variance-authority'

defineProps({ variant: { type: String, default: 'primary' } })

const buttonVariants = cva(
  'inline-flex min-h-11 items-center justify-center gap-2 rounded-lg text-sm transition-colors disabled:pointer-events-none',
  {
    variants: {
      variant: {
        primary: 'bg-sky-300 px-5 font-bold text-sky-950 hover:bg-sky-200',
        secondary: 'bg-white/5 hover:bg-white/10',
        control: 'size-11 shrink-0 enabled:hover:bg-white/10',
      },
    },
  },
)
</script>

<template>
  <Primitive as="button" data-slot="button" :data-variant="variant" :class="buttonVariants({ variant })">
    <slot />
  </Primitive>
</template>
