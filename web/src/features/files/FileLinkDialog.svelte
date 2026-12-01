<script lang="ts">
  import PendingLabel from '@/shared/components/PendingLabel.svelte';
  import Feedback from '@/shared/components/Feedback.svelte';
  import { formFields } from '@/shared/form-fields.svelte';
  import { useNotice } from '@/shared/notice';
  import { onMount } from 'svelte';
  import { Dialog, Switch } from 'bits-ui';
  import { FileError, validFileName, type FileLink } from './api';
  import { t } from '@/shared/settings.svelte';
  let {
    source,
    directory,
    windows,
    onload,
    onsave,
    onclose,
  }: {
    source?: string;
    directory: string;
    windows: boolean;
    onload: (source: string, signal: AbortSignal) => Promise<FileLink>;
    onsave: (
      name: string,
      target: string,
      hard: boolean,
      link: FileLink | null,
    ) => Promise<void>;
    onclose: () => void;
  } = $props();
  const fields = formFields();
  const notify = useNotice();
  let open = $state(true),
    link = $state<FileLink | null>(null),
    name = $state(''),
    target = $state(''),
    hard = $state(false),
    busy = $state(false),
    error = $state('');
  const loading = $derived(!!source && !link && !error);
  const disabled = $derived(busy || (!!source && !link));

  async function load(path: string, signal: AbortSignal) {
    try {
      const result = await onload(path, signal);
      if (signal.aborted) return;
      if (!result.kind) {
        error = t('notFileLink');
        return;
      }
      name = result.name;
      target = result.target;
      hard = result.hard;
      link = result;
    } catch (failure) {
      if (!signal.aborted) error = (failure as Error).message;
    }
  }

  onMount(() => {
    if (!source) return;
    const request = new AbortController();
    void load(source, request.signal);
    return () => request.abort();
  });

  async function save(event: SubmitEvent) {
    event.preventDefault();
    if (disabled || !fields.validate(event.currentTarget as HTMLFormElement))
      return;
    if (!validFileName(name, windows)) {
      fields.set('link-name', t('invalidFileName'));
      return;
    }
    busy = true;
    error = '';
    try {
      await onsave(name, target, hard, link);
      notify(t(source ? 'changesSaved' : 'fileCreated'), 'success');
      onclose();
    } catch (failure) {
      if (failure instanceof FileError && failure.code === 'exists')
        fields.set('link-name', t('fileNameExists'));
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
      aria-busy={busy || loading}
      onInteractOutside={(event) => {
        if (busy) event.preventDefault();
      }}
      onEscapeKeydown={(event) => {
        if (busy) event.preventDefault();
      }}
    >
      <div class="dialog-heading">
        <div>
          <Dialog.Title class="dialog-title">
            {t(source ? 'editLink' : 'createLink')}
          </Dialog.Title>
          <Dialog.Description class="dialog-description">
            {directory}
          </Dialog.Description>
        </div>
      </div>
      <form
        class="join-content"
        novalidate
        onsubmit={save}
        oninput={fields.clearInput}
      >
        <div>
          <div class="form-field">
            <label for="link-name">{t('linkName')}</label>
            <input
              id="link-name"
              bind:value={name}
              required
              {disabled}
              autocomplete="off"
              {...fields.attrs('link-name')}
            />
            <Feedback
              id="link-name-feedback"
              message={fields.message('link-name')}
              placement="field"
            />
          </div>
          <div class="form-field">
            <label for="link-target">{t('linkTarget')}</label>
            <input
              id="link-target"
              bind:value={target}
              required={!(link?.hard && hard)}
              {disabled}
              autocomplete="off"
              {...fields.attrs('link-target', 'link-target-hint')}
            />
            <Feedback
              id="link-target-feedback"
              message={fields.message('link-target')}
              placement="field"
            />
            <Feedback
              id="link-target-hint"
              tone="info"
              placement="field"
              message={t(
                hard
                  ? link?.hard
                    ? 'editHardLinkHint'
                    : 'hardLinkHint'
                  : windows
                    ? 'windowsLinkHint'
                    : 'symbolicLinkHint',
              )}
            />
          </div>
          <div class="link-switch-row">
            <label for="link-hard">{t('hardLink')}</label>
            <Switch.Root
              id="link-hard"
              class="ui-switch"
              bind:checked={hard}
              {disabled}
            >
              <Switch.Thumb class="ui-switch-thumb" />
            </Switch.Root>
          </div>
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
          </button>
          <button class="primary-button" {disabled}>
            {#if busy}<PendingLabel />{:else}{t('save')}{/if}
          </button>
        </div>
      </form>
    </Dialog.Content>
  </Dialog.Portal>
</Dialog.Root>

<style>
  .link-switch-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    margin-top: 12px;
  }
  .link-switch-row label {
    margin: 0;
  }
</style>
