<script lang="ts">
  import PendingLabel from '@/shared/components/PendingLabel.svelte';
  import { untrack } from 'svelte';
  import { Dialog } from 'bits-ui';
  import { rpc } from '@/shared/rpc';
  import type { Node } from '@/features/nodes/types';
  import { t } from '@/shared/settings.svelte';
  import { ApiError } from '@/shared/api';
  import Feedback from '@/shared/components/Feedback.svelte';
  import { formFields } from '@/shared/form-fields.svelte';
  import { useNotice } from '@/shared/notice';

  let {
    node,
    onclose,
    onrenamed,
  }: {
    node: Node;
    onclose: () => void;
    onrenamed: (node: Node) => void;
  } = $props();
  let open = $state(true);
  let name = $state(untrack(() => node.name));
  let busy = $state(false);
  let error = $state('');
  const id = 'rename-node';
  const fields = formFields();
  const notify = useNotice();

  async function rename(event: SubmitEvent) {
    event.preventDefault();
    if (busy || !fields.validate(event.currentTarget as HTMLFormElement))
      return;
    busy = true;
    error = '';
    try {
      const renamed = await rpc<Node>('nodes.rename', {
        node: node.id,

        params: { name },
      });
      onrenamed(renamed);
      onclose();
      notify(t('changesSaved'), 'success');
    } catch (failure) {
      if (
        failure instanceof ApiError &&
        (failure.code === 'name_exists' || failure.code === 'invalid_name')
      )
        fields.set(id, failure.message);
      else error = (failure as Error).message;
    } finally {
      busy = false;
    }
  }
</script>

<Dialog.Root
  bind:open
  onOpenChange={(value) => {
    if (!value) onclose();
  }}
>
  <Dialog.Portal>
    <Dialog.Overlay class="dialog-overlay" />
    <Dialog.Content
      class="join-dialog rename-dialog"
      aria-busy={busy}
      onEscapeKeydown={(event) => {
        if (busy) event.preventDefault();
      }}
      onInteractOutside={(event) => {
        if (busy) event.preventDefault();
      }}
    >
      <div class="dialog-heading">
        <div>
          <Dialog.Title class="dialog-title">{t('renameNode')}</Dialog.Title>
          <Dialog.Description class="dialog-description">
            {t('renameHint')}
          </Dialog.Description>
        </div>
      </div>
      <form
        class="join-content"
        novalidate
        onsubmit={rename}
        oninput={fields.clearInput}
      >
        <div class="form-field">
          <label for={id}>{t('name')}</label>
          <input
            {id}
            bind:value={name}
            required
            maxlength="64"
            autocomplete="off"
            disabled={busy}
            {...fields.attrs(id)}
          />
          <Feedback
            id={id + '-feedback'}
            message={fields.message(id)}
            placement="field"
          />
        </div>
        <Feedback message={error} />
        <div class="dialog-actions">
          <Dialog.Close class="quiet-button" disabled={busy}>
            {t('cancel')}
          </Dialog.Close>
          <button class="primary-button" disabled={busy}>
            {#if busy}<PendingLabel />{:else}{t('save')}{/if}
          </button>
        </div>
      </form>
    </Dialog.Content>
  </Dialog.Portal>
</Dialog.Root>
