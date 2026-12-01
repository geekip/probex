<script lang="ts">
  import PendingLabel from '@/shared/components/PendingLabel.svelte';
  import { untrack } from 'svelte';
  import { Dialog } from 'bits-ui';
  import { FileError, validFileName } from './api';
  import Feedback from '@/shared/components/Feedback.svelte';
  import { formFields } from '@/shared/form-fields.svelte';
  import { useNotice } from '@/shared/notice';
  import { t } from '@/shared/settings.svelte';
  let {
    title,
    initial,
    target,
    windows,
    onsave,
    onclose,
  }: {
    title: 'rename' | 'newFile' | 'newDirectory';
    initial: string;
    target: string;
    windows: boolean;
    onsave: (name: string) => Promise<void>;
    onclose: () => void;
  } = $props();
  const notify = useNotice();
  const fields = formFields();
  const id = 'file-name';
  let open = $state(true),
    name = $state(untrack(() => initial)),
    busy = $state(false),
    error = $state('');
  async function save(event: SubmitEvent) {
    event.preventDefault();
    if (busy || !fields.validate(event.currentTarget as HTMLFormElement))
      return;
    if (!validFileName(name, windows)) {
      fields.set(id, t('invalidFileName'));
      return;
    }
    busy = true;
    error = '';
    try {
      await onsave(name);
      notify(t(title === 'rename' ? 'changesSaved' : 'fileCreated'), 'success');
      onclose();
    } catch (failure) {
      if (failure instanceof FileError && failure.code === 'exists')
        fields.set(id, t('fileNameExists'));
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
    <Dialog.Overlay class="dialog-overlay" /><Dialog.Content
      class="join-dialog rename-dialog"
      aria-busy={busy}
      onInteractOutside={(e) => {
        if (busy) e.preventDefault();
      }}
      onEscapeKeydown={(e) => {
        if (busy) e.preventDefault();
      }}
    >
      <div class="dialog-heading">
        <div>
          <Dialog.Title class="dialog-title">
            {t(title)}
          </Dialog.Title><Dialog.Description class="dialog-description">
            {target}
          </Dialog.Description>
        </div>
      </div>
      <form
        class="join-content"
        novalidate
        onsubmit={save}
        oninput={fields.clearInput}
      >
        <div class="form-field">
          <label for={id}>{t('fileName')}</label><input
            {id}
            bind:value={name}
            required
            disabled={busy}
            autocomplete="off"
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
          <button
            type="button"
            class="quiet-button"
            disabled={busy}
            onclick={onclose}
          >
            {t('cancel')}
          </button><button class="primary-button" disabled={busy}>
            {#if busy}<PendingLabel />{:else}{t('save')}{/if}
          </button>
        </div>
      </form>
    </Dialog.Content>
  </Dialog.Portal>
</Dialog.Root>
