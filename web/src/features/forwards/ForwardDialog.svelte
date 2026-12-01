<script lang="ts">
  import { rpc } from '@/shared/rpc';
  import PendingLabel from '@/shared/components/PendingLabel.svelte';
  import { untrack } from 'svelte';
  import { Dialog, DropdownMenu } from 'bits-ui';
  import { Check, ChevronDown } from '@lucide/svelte';
  import { ApiError } from '@/shared/api';
  import Feedback from '@/shared/components/Feedback.svelte';
  import { formFields } from '@/shared/form-fields.svelte';
  import { useNotice } from '@/shared/notice';
  import type { Node } from '@/features/nodes/types';
  import {
    parseAddress,
    targetAddress,
    type Forward,
    type ForwardProtocol,
  } from './types';
  import { t } from '@/shared/settings.svelte';
  let {
    node,
    mapping,
    onclose,
  }: {
    node: Node;
    mapping?: Forward;
    onclose: () => void;
  } = $props();
  const initial = untrack(() => mapping);
  const protocols = [
    { value: 'tcp', label: 'TCP' },
    { value: 'udp', label: 'UDP' },
    { value: 'tcp+udp', label: 'TCP+UDP' },
  ] as const;
  let open = $state(true),
    name = $state(initial?.name || ''),
    protocol = $state<ForwardProtocol>(initial?.protocol || 'tcp'),
    listen = $state(initial?.listen_addr || '127.0.0.1:'),
    target = $state(initial ? targetAddress(initial) : '127.0.0.1:'),
    busy = $state(false),
    error = $state('');
  const id = $props.id();
  const fields = formFields();
  const notify = useNotice();
  async function save(event: SubmitEvent) {
    event.preventDefault();
    if (busy || !fields.validate(event.currentTarget as HTMLFormElement))
      return;
    error = '';
    const destination = parseAddress(target);
    const source = parseAddress(listen);
    if (!source || !destination) {
      fields.set(
        id + (source ? '-target' : '-listen'),
        t('forwardAddressField'),
      );
      return;
    }
    busy = true;
    try {
      await rpc(initial ? 'forwards.update' : 'forwards.create', {
        target: initial?.id,
        params: {
          node_id: node.id,
          name: name.trim(),
          protocol,
          listen_addr: listen.trim(),
          target_host: destination.host,
          target_port: destination.port,
        },
      });
      onclose();
      notify(t('changesSaved'), 'success');
    } catch (failure) {
      if (
        failure instanceof ApiError &&
        failure.code === 'forward_port_unavailable'
      )
        fields.set(id + '-listen', failure.message);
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
      class="join-dialog forward-dialog"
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
            {t(initial ? 'editForward' : 'addForward')}
          </Dialog.Title><Dialog.Description class="dialog-description">
            {node.name}
          </Dialog.Description>
        </div>
      </div>
      <form
        class="join-content forward-form"
        novalidate
        onsubmit={save}
        oninput={fields.clearInput}
      >
        <div class="form-field">
          <label for={id + '-name'}>{t('forwardName')}</label><input
            id={id + '-name'}
            bind:value={name}
            required
            disabled={busy}
            autocomplete="off"
            {...fields.attrs(id + '-name')}
          />
          <Feedback
            id={id + '-name-feedback'}
            message={fields.message(id + '-name')}
            placement="field"
          />
        </div>
        <div class="form-field">
          <label for={id + '-protocol'}>{t('forwardProtocol')}</label>
          <DropdownMenu.Root>
            <DropdownMenu.Trigger
              id={id + '-protocol'}
              class="forward-select"
              disabled={busy}
            >
              {protocol.toUpperCase()}<ChevronDown size={14} />
            </DropdownMenu.Trigger>
            <DropdownMenu.Portal>
              <DropdownMenu.Content
                class="menu forward-protocol-menu"
                sideOffset={4}
                align="start"
              >
                <DropdownMenu.RadioGroup
                  value={protocol}
                  onValueChange={(value) => {
                    protocol = value as ForwardProtocol;
                    fields.clear(id + '-listen');
                  }}
                >
                  {#each protocols as option}<DropdownMenu.RadioItem
                      class="menu-item"
                      value={option.value}
                    >
                      <span>
                        {option.label}
                      </span>{#if protocol === option.value}<Check
                          size={13}
                        />{/if}
                    </DropdownMenu.RadioItem>{/each}
                </DropdownMenu.RadioGroup>
              </DropdownMenu.Content>
            </DropdownMenu.Portal>
          </DropdownMenu.Root>
        </div>
        <div class="form-field">
          <label for={id + '-listen'}>{t('listenAddress')}</label><input
            id={id + '-listen'}
            bind:value={listen}
            placeholder="127.0.0.1:2222"
            required
            disabled={busy}
            {...fields.attrs(id + '-listen')}
            autocomplete="off"
          />
          <Feedback
            id={id + '-listen-feedback'}
            message={fields.message(id + '-listen')}
            placement="field"
          />
        </div>
        <div class="form-field">
          <label for={id + '-target'}>{t('nodeTarget')}</label><input
            id={id + '-target'}
            bind:value={target}
            placeholder="127.0.0.1:22"
            required
            disabled={busy}
            autocomplete="off"
            {...fields.attrs(id + '-target')}
          />
          <Feedback
            id={id + '-target-feedback'}
            message={fields.message(id + '-target')}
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
            {#if busy}<PendingLabel />{:else}{t(
                initial ? 'save' : 'addForward',
              )}{/if}
          </button>
        </div>
      </form>
    </Dialog.Content>
  </Dialog.Portal>
</Dialog.Root>
