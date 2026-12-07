<script lang="ts">
  import { DropdownMenu } from 'bits-ui';
  import Feedback from '@/shared/components/Feedback.svelte';
  import {
    Plus,
    RotateCw,
    Ellipsis,
    Pencil,
    Trash,
    TriangleAlert,
  } from '@lucide/svelte';
  import { rpc } from '@/shared/rpc';
  import { ApiError } from '@/shared/api';
  import { reconcileRows, updateFields } from '@/shared/update-fields';
  import { useWorkspace } from '@/shared/workspace.svelte';
  import type { Node } from '@/features/nodes/types';
  import type { Confirmation } from '@/shared/components/ConfirmDialog.svelte';
  import ForwardDialog from './ForwardDialog.svelte';
  import { targetAddress, type Forward } from './types';
  import { t } from '@/shared/settings.svelte';
  let {
    node,
    active,
    onrequestconfirm,
  }: {
    node: Node;
    active: boolean;
    onrequestconfirm: (request: Confirmation) => void;
  } = $props();
  const workspace = useWorkspace();
  let mappings = $state<Forward[]>([]),
    refreshing = $state(false),
    loaded = $state(false),
    error = $state('');
  let dialog = $state<{ mapping?: Forward } | null>(null);
  let controller = new AbortController();
  let reading = false;
  let snapshotQueued = false;
  const changed = new Set<string>();
  const nodeID = $derived(node.id);
  const statuses = {
    ready: 'forwardListening',
    stopped: 'forwardStopped',
    target_error: 'forwardTargetError',
    node_offline: 'forwardNodeOffline',
    disabled: 'forwardDisabled',
    listen_error: 'forwardPortUnavailable',
  } as const;
  function mergeMapping(mapping: Forward) {
    const current = mappings.find((item) => item.id === mapping.id);
    if (!current) return mapping;
    updateFields(current, mapping);
    return current;
  }
  async function readMapping(id: string, signal: AbortSignal) {
    try {
      const mapping = await rpc<Forward>('forwards.get', {
        node: nodeID,
        target: id,
        signal,
      });
      if (!signal.aborted && mergeMapping(mapping) === mapping)
        mappings.push(mapping);
    } catch (failure) {
      if (signal.aborted) return;
      if (failure instanceof ApiError && failure.status === 404) {
        const index = mappings.findIndex((item) => item.id === id);
        if (index >= 0) mappings.splice(index, 1);
      } else {
        throw failure;
      }
    }
  }
  async function drainChanges() {
    if (reading) return;
    const signal = controller.signal;
    reading = true;
    try {
      while (!signal.aborted && (snapshotQueued || changed.size)) {
        try {
          if (snapshotQueued) {
            snapshotQueued = false;
            changed.clear();
            const result = await rpc<Forward[]>('forwards.list', {
              node: nodeID,
              signal,
            });
            if (!signal.aborted)
              mappings = reconcileRows(mappings, result, (item) => item.id);
          } else {
            const ids = [...changed];
            changed.clear();
            const results = await Promise.allSettled(
              ids.map((id) => readMapping(id, signal)),
            );
            const failed = results.find(
              (result) => result.status === 'rejected',
            );
            if (failed?.status === 'rejected') throw failed.reason;
          }
          if (!signal.aborted) error = '';
        } catch (failure) {
          if (!signal.aborted) error = (failure as Error).message;
        }
        if (!signal.aborted) loaded = true;
      }
    } finally {
      if (controller.signal === signal) {
        reading = false;
        refreshing = false;
      }
    }
  }
  function refresh() {
    refreshing = true;
    snapshotQueued = true;
    void drainChanges();
  }
  function remove(mapping: Forward) {
    onrequestconfirm({
      title: 'removeForward',
      description: 'confirmRemoveForward',
      confirmLabel: 'removeForward',
      danger: true,
      detail: `${mapping.name} · ${mapping.protocol.toUpperCase()} · ${mapping.listen_addr} → ${targetAddress(mapping)}`,
      action: async () => {
        await rpc('forwards.remove', { target: mapping.id });
      },
    });
  }
  $effect(() => {
    if (!active) return;
    const requests = new AbortController();
    controller = requests;
    const unsubscribe = workspace.subscribe(
      { topic: 'forwards', node_id: nodeID },
      (event) => {
        if (event.type === 'subscribed') snapshotQueued = true;
        else if (event.id) changed.add(event.id);
        else for (const mapping of mappings) changed.add(mapping.id);
        void drainChanges();
      },
    );
    return () => {
      unsubscribe();
      requests.abort();
      reading = false;
      snapshotQueued = false;
      changed.clear();
      refreshing = false;
    };
  });
</script>

<div class="forwards-panel">
  <div class="forwards-heading">
    <button
      class="quiet-button"
      disabled={node.admission !== 'approved'}
      onclick={() => (dialog = {})}
    >
      <Plus size={13} />{t('addForward')}
    </button>
    <button
      class="icon-button"
      aria-label={t('refresh')}
      title={t('refresh')}
      disabled={refreshing}
      aria-busy={refreshing}
      onclick={refresh}
    >
      <RotateCw size={14} class={refreshing ? 'spin' : undefined} />
    </button>
  </div>
  <div class="forwards-list">
    <Feedback message={error} />
    {#each mappings as mapping (mapping.id)}
      <article class="forward-card" data-forward={mapping.id}>
        <header>
          <span class="forward-name" title={mapping.name}>{mapping.name}</span>
          <span class="forward-protocols">
            {#each mapping.protocol.split('+') as protocol}
              <span
                class="forward-protocol"
                data-status={mapping.status}
                title={mapping.error || t(statuses[mapping.status])}
              >
                {protocol.toUpperCase()}
              </span>
            {/each}
          </span>
          <DropdownMenu.Root>
            <DropdownMenu.Trigger
              class="icon-button"
              aria-label={`${mapping.name} ${t('actions')}`}
              title={t('actions')}
            >
              <Ellipsis size={15} aria-hidden="true" />
            </DropdownMenu.Trigger>
            <DropdownMenu.Portal>
              <DropdownMenu.Content class="menu" align="end" sideOffset={6}>
                <DropdownMenu.Item
                  class="menu-item"
                  onSelect={() => (dialog = { mapping })}
                >
                  <Pencil size={14} aria-hidden="true" />{t('editForward')}
                </DropdownMenu.Item>
                <DropdownMenu.Item
                  class="menu-item danger"
                  onSelect={() => remove(mapping)}
                >
                  <Trash size={14} aria-hidden="true" />{t('removeForward')}
                </DropdownMenu.Item>
              </DropdownMenu.Content>
            </DropdownMenu.Portal>
          </DropdownMenu.Root>
        </header>
        {#if mapping.status === 'listen_error'}
          <p class="forward-warning" title={mapping.error}>
            <TriangleAlert size={13} />{t('forwardPortUnavailable')}
          </p>
        {/if}
        <dl>
          <div>
            <dt>{t('listenAddress')}</dt>
            <dd>{mapping.listen_addr}</dd>
          </div>
          <div>
            <dt>{t('nodeTarget')}</dt>
            <dd>{targetAddress(mapping)}</dd>
          </div>
        </dl>
      </article>
    {/each}
    {#if !loaded}<p class="file-empty" role="status">{t('loading')}</p>
    {:else if !error && !mappings.length}<p class="file-empty">
        {t('noForwards')}
      </p>{/if}
  </div>
</div>
{#if dialog}<ForwardDialog
    {node}
    mapping={dialog.mapping}
    onclose={() => (dialog = null)}
  />{/if}
