<script lang="ts">
  import { Dialog } from 'bits-ui';
  import PendingLabel from '@/shared/components/PendingLabel.svelte';
  import Feedback from '@/shared/components/Feedback.svelte';
  import { formFields } from '@/shared/form-fields.svelte';
  import { ApiError } from '@/shared/api';
  import { KeyRound, Copy, Check, Plus } from '@lucide/svelte';
  import copyText from 'clipboard-copy';
  import { rpc } from '@/shared/rpc';
  import type { Node, Enrollment } from '@/features/nodes/types';
  import { t, date } from '@/shared/settings.svelte';
  let {
    node,
    onclose,
  }: {
    node?: Node;
    onclose: () => void;
  } = $props();
  let open = $state(true);
  let name = $state('');
  let enrollment = $state<Enrollment | null>(null);
  let busy = $state(false);
  let copied = $state(false);
  let error = $state('');
  const fields = formFields();
  async function create(event: SubmitEvent) {
    event.preventDefault();
    if (busy || !fields.validate(event.currentTarget as HTMLFormElement))
      return;
    busy = true;
    error = '';
    try {
      enrollment = await rpc<Enrollment>(node ? 'nodes.enroll' : 'nodes.add', {
        node: node?.id,
        params: { name },
      });
    } catch (failure) {
      if (
        failure instanceof ApiError &&
        (failure.code === 'name_exists' || failure.code === 'invalid_name')
      )
        fields.set('new-node-name', failure.message);
      else error = (failure as Error).message;
    } finally {
      busy = false;
    }
  }
  async function copy() {
    if (!enrollment) return;
    copied = false;
    error = '';
    try {
      await copyText(enrollment.token);
      copied = true;
    } catch {
      error = t('copyFailed');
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
      class="join-dialog"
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
          <Dialog.Title class="dialog-title">
            {enrollment ? t('joinToken') : t(node ? 'regenerate' : 'addNode')}
          </Dialog.Title><Dialog.Description class="dialog-description">
            {enrollment
              ? t('joinTokenHint')
              : t(node ? 'regenerateHint' : 'joinHint')}
          </Dialog.Description>
        </div>
      </div>
      <div class="join-content">
        {#if !enrollment}<form
            novalidate
            onsubmit={create}
            oninput={fields.clearInput}
          >
            <div class="form-field">
              <label for="new-node-name">{t('name')}</label><input
                id="new-node-name"
                value={node ? node.name : name}
                oninput={(event) => (name = event.currentTarget.value)}
                disabled={busy || !!node}
                required
                maxlength="64"
                placeholder="node1"
                autocomplete="off"
                {...fields.attrs('new-node-name')}
              />
              <Feedback
                id="new-node-name-feedback"
                message={fields.message('new-node-name')}
                placement="field"
              />
            </div>
            <Feedback message={error} />
            <div class="dialog-actions">
              <Dialog.Close class="quiet-button" disabled={busy}>
                {t('cancel')}
              </Dialog.Close>
              <button class="primary-button" disabled={busy}>
                {#if busy}<PendingLabel />{:else}
                  {#if node}<KeyRound size={15} />{:else}<Plus
                      size={15}
                    />{/if}{t(node ? 'regenerate' : 'create')}
                {/if}
              </button>
            </div>
          </form>
        {:else}<div class="join-node">
            <KeyRound size={18} /><strong>{enrollment.node.name}</strong><span
              class="node-badge"
            >
              {t('pending')}
            </span>
          </div>
          <label for="join-token">{t('joinToken')}</label><textarea
            id="join-token"
            readonly
            value={enrollment.token}
            rows="2"
            spellcheck="false"></textarea>
          <div class="join-expiry">
            {t('firstConnectionBy')}
            {date(enrollment.expires_at)}
          </div>
          <Feedback message={error} />
          <div class="dialog-actions">
            <Dialog.Close class="quiet-button">{t('close')}</Dialog.Close>
            <button class="primary-button" onclick={copy}>
              {#if copied}<Check size={15} />{:else}<Copy size={15} />{/if}{t(
                copied ? 'copied' : 'copyToken',
              )}
            </button>
          </div>{/if}
      </div>
    </Dialog.Content>
  </Dialog.Portal>
</Dialog.Root>
