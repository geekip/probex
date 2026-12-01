<script lang="ts">
  import { Download, EyeOff } from '@lucide/svelte';
  import EditorEmptyState from './EditorEmptyState.svelte';
  import { t } from '@/shared/settings.svelte';

  let {
    tooLarge = false,
    disabled,
    onopen,
    ondownload,
  }: {
    tooLarge?: boolean;
    disabled: boolean;
    onopen: () => void;
    ondownload: () => void;
  } = $props();
</script>

<EditorEmptyState
  icon={EyeOff}
  message={t(tooLarge ? 'filePreviewTooLarge' : 'unsupportedFile')}
>
  <button class="quiet-button" {disabled} onclick={onopen}>
    {t('openAnyway')}
  </button>
  <button class="primary-button" {disabled} onclick={ondownload}>
    <Download size={14} aria-hidden="true" />{t('downloadFile')}
  </button>
</EditorEmptyState>
