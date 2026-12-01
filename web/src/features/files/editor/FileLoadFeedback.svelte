<script lang="ts">
  import { CircleAlert, LoaderCircle, RotateCw } from '@lucide/svelte';
  import EditorEmptyState from './EditorEmptyState.svelte';
  import { t } from '@/shared/settings.svelte';

  let {
    error,
    onretry,
    disabled = false,
  }: {
    error?: string;
    onretry?: () => void;
    disabled?: boolean;
  } = $props();
</script>

{#if error}
  <EditorEmptyState
    icon={CircleAlert}
    role="alert"
    message={t('fileLoadFailed') + ' · ' + error}
  >
    {#if onretry}
      <button class="quiet-button" {disabled} onclick={onretry}>
        <RotateCw size={14} aria-hidden="true" />{t('reload')}
      </button>
    {/if}
  </EditorEmptyState>
{:else}
  <EditorEmptyState
    icon={LoaderCircle}
    role="status"
    message={t('loadingFile')}
    spinning
  />
{/if}
