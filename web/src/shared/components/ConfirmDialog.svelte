<script module lang="ts">
  import type { Message } from '@/shared/settings.svelte';

  export type Confirmation = {
    title: Message;
    description: Message;
    confirmLabel: Message;
    detail?: string | (() => string);
    danger?: boolean;
    action: () => void | Promise<void>;
    secondary?: { label: Message; action: () => void };
  };
</script>

<script lang="ts">
  import PendingLabel from '@/shared/components/PendingLabel.svelte';
  import Feedback from '@/shared/components/Feedback.svelte';
  import { AlertDialog } from 'bits-ui';
  import { t } from '@/shared/settings.svelte';

  let { request, onclose }: { request: Confirmation; onclose: () => void } =
    $props();
  let open = $state(true);
  let busy = $state(false);
  let error = $state('');
  const detail = $derived(
    typeof request.detail === 'function' ? request.detail() : request.detail,
  );
  const secondary = $derived(request.secondary);

  async function runAction(action: Confirmation['action']) {
    if (busy) return;
    busy = true;
    error = '';
    try {
      await action();
      onclose();
    } catch (failure) {
      error = (failure as Error).message;
    } finally {
      busy = false;
    }
  }
</script>

<AlertDialog.Root
  bind:open
  onOpenChange={(value) => {
    if (!value) onclose();
  }}
>
  <AlertDialog.Portal>
    <AlertDialog.Overlay class="dialog-overlay confirmation-overlay" />
    <AlertDialog.Content
      class="confirmation-dialog"
      aria-busy={busy}
      onEscapeKeydown={(event) => {
        if (busy) event.preventDefault();
      }}
    >
      <AlertDialog.Title class="dialog-title">
        {t(request.title)}
      </AlertDialog.Title>
      <AlertDialog.Description class="dialog-description">
        {t(request.description)}
      </AlertDialog.Description>
      {#if detail}<p class="confirmation-detail">
          {detail}
        </p>{/if}
      <Feedback message={error} />
      <div class="dialog-actions">
        <AlertDialog.Cancel class="quiet-button" disabled={busy}>
          {t('cancel')}
        </AlertDialog.Cancel>
        {#if secondary}<button
            class="quiet-button"
            disabled={busy}
            onclick={() => runAction(secondary.action)}
          >
            {t(secondary.label)}
          </button>{/if}
        <button
          class={`primary-button ${request.danger ? 'danger-button' : ''}`}
          disabled={busy}
          onclick={() => runAction(request.action)}
        >
          {#if busy}<PendingLabel />{:else}{t(request.confirmLabel)}{/if}
        </button>
      </div>
    </AlertDialog.Content>
  </AlertDialog.Portal>
</AlertDialog.Root>
