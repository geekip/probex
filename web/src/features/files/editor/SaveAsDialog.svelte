<script lang="ts">
  import { onMount } from 'svelte';
  import { Dialog } from 'bits-ui';
  import { t } from '@/shared/settings.svelte';
  import { useWorkspace } from '@/shared/workspace.svelte';
  import { FileError } from '../api';
  import { fileMetadata } from '../directory';
  import type { OpenedFile } from './FileWindow.svelte';
  import Feedback from '@/shared/components/Feedback.svelte';
  import { formFields } from '@/shared/form-fields.svelte';

  let {
    file,
    onsave,
    onclose,
  }: {
    file: OpenedFile;
    onsave: (path: string) => Promise<boolean>;
    onclose: () => void;
  } = $props();
  const workspace = useWorkspace();
  const windows = $derived(file.node.info.os === 'windows');
  let path = $state('');
  let busy = $state(false);
  let error = $state('');
  let conflict = $state(false);
  const fields = formFields();
  let suggestedPath = '';
  let suggestionBase = '';
  const requests = new AbortController();

  async function suggest(target: string) {
    const result = await fileMetadata<{ path: string }>(
      file.node.id,
      { op: 'name.available', path: target },
      await workspace.session(),
      requests.signal,
    );
    path = result.path;
    suggestionBase = target;
    suggestedPath = result.path;
  }
  onMount(() => {
    path = file.entry.path;
    busy = true;
    void suggest(file.entry.path)
      .catch((failure: Error) => {
        if (!requests.signal.aborted) error = failure.message;
      })
      .finally(() => (busy = false));
    return () => requests.abort();
  });
  async function save(event: SubmitEvent) {
    event.preventDefault();
    if (busy || !fields.validate(event.currentTarget as HTMLFormElement))
      return;
    const name = path.split(windows ? /[\\/]/ : '/').at(-1);
    if (!name || name === '.' || name === '..') {
      fields.set('save-path', t('invalidSavePath'));
      return;
    }
    busy = true;
    error = '';
    conflict = false;
    try {
      if (await onsave(path)) onclose();
    } catch (failure) {
      error = (failure as Error).message;
      if (failure instanceof FileError && failure.code === 'exists') {
        try {
          await suggest(path === suggestedPath ? suggestionBase : path);
          error = '';
          conflict = true;
        } catch (reason) {
          error = (reason as Error).message;
        }
      }
    } finally {
      busy = false;
    }
  }
</script>

<Dialog.Root
  open
  onOpenChange={(open) => {
    if (!open && !busy) onclose();
  }}
>
  <Dialog.Portal>
    <Dialog.Overlay class="dialog-overlay" />
    <Dialog.Content
      class="join-dialog"
      onEscapeKeydown={(event) => {
        if (busy) event.preventDefault();
      }}
      onInteractOutside={(event) => {
        if (busy) event.preventDefault();
      }}
    >
      <div class="dialog-heading">
        <div>
          <Dialog.Title class="dialog-title">
            {t('saveAs')}
          </Dialog.Title><Dialog.Description class="dialog-description">
            {file.node.name}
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
          <label for="save-path">{t('savePath')}</label><input
            id="save-path"
            bind:value={path}
            disabled={busy}
            required
            {...fields.attrs(
              'save-path',
              conflict ? 'save-path-conflict' : undefined,
            )}
            oninput={() => (conflict = false)}
          />
          <Feedback
            id="save-path-feedback"
            message={fields.message('save-path')}
            placement="field"
          />
          {#if conflict}
            <Feedback
              id="save-path-conflict"
              message={t('saveAsConflict')}
              tone="warning"
              placement="field"
            />
          {/if}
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
            {t('save')}
          </button>
        </div>
      </form>
    </Dialog.Content>
  </Dialog.Portal>
</Dialog.Root>
