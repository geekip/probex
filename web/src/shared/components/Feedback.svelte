<script lang="ts">
  import {
    CircleAlert,
    CircleCheck,
    Info,
    TriangleAlert,
    X,
  } from '@lucide/svelte';
  import { t } from '@/shared/settings.svelte';
  import type { Tone } from '@/shared/notice';

  let {
    message,
    id,
    tone = 'error',
    placement = 'form',
    ondismiss,
  }: {
    message?: string;
    id?: string;
    tone?: Tone;
    placement?: 'field' | 'form' | 'toast';
    ondismiss?: () => void;
  } = $props();

  const icons = {
    success: CircleCheck,
    error: CircleAlert,
    warning: TriangleAlert,
    info: Info,
  };
  const Icon = $derived(icons[tone]);
</script>

{#if message}
  <div class="feedback" {id} data-tone={tone} data-placement={placement}>
    <Icon size={placement === 'toast' ? 16 : 14} aria-hidden="true" />
    <span
      role={tone === 'error'
        ? 'alert'
        : tone === 'info' && placement === 'field'
          ? undefined
          : 'status'}
    >
      {message}
    </span>
    {#if ondismiss}
      <button
        class="icon-button"
        aria-label={t('close')}
        onclick={ondismiss}
        type="button"
      >
        <X size={14} aria-hidden="true" />
      </button>
    {/if}
  </div>
{/if}
