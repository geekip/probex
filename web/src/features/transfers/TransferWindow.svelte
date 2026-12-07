<script lang="ts">
  import { tick } from 'svelte';
  import { DropdownMenu, RadioGroup } from 'bits-ui';
  import {
    FolderInput,
    Check,
    ChevronDown,
    LoaderCircle,
    Server,
    Trash,
  } from '@lucide/svelte';
  import type { Transfers } from '@/features/transfers/store.svelte';
  import TransferRows, {
    transferStatusLabels,
    transferType,
    transferTypeLabels,
  } from './TransferRows.svelte';
  import WindowHeading from '@/shared/components/WindowHeading.svelte';
  import { dragWindow } from '@/shared/window-drag';
  import { t } from '@/shared/settings.svelte';
  import type { Confirmation } from '@/shared/components/ConfirmDialog.svelte';
  let {
    manager,
    front,
    onactivate,
    onrequestconfirm,
  }: {
    manager: Transfers;
    front: boolean;
    onactivate: () => void;
    onrequestconfirm: (request: Confirmation) => void;
  } = $props();
  let pinned = $state(false);
  let maximized = $state(false);
  let offset = $state({ x: 0, y: 0 });
  let content: HTMLDivElement;
  let removing = $state(false);
  const filterLabels = {
    all: 'allTransfers',
    ...transferStatusLabels,
  } as const;
  type Filter = keyof typeof filterLabels;
  const filters = Object.keys(filterLabels) as Filter[];
  let filter = $state<Filter>('all');
  const typeLabels = {
    all: 'allTransferTypes',
    ...transferTypeLabels,
  } as const;
  type TypeFilter = keyof typeof typeLabels;
  const types = Object.keys(typeLabels) as TypeFilter[];
  let typeFilter = $state<TypeFilter>('all');
  const matchingType = $derived(
    typeFilter === 'all'
      ? manager.tasks
      : manager.tasks.filter((task) => transferType(task) === typeFilter),
  );
  const counts = $derived.by(() => {
    const counts: Partial<Record<Filter, number>> = {
      all: matchingType.length,
    };
    for (const task of matchingType)
      counts[task.state] = (counts[task.state] ?? 0) + 1;
    return counts;
  });
  const filteredTasks = $derived(
    filter === 'all'
      ? matchingType
      : matchingType.filter((task) => task.state === filter),
  );
  function filterText(value: Filter) {
    return `${t(filterLabels[value])}(${counts[value] ?? 0})`;
  }
  function move(dx: number, dy: number) {
    offset.x += dx;
    offset.y += dy;
  }
  function minimize() {
    manager.visible = false;
    document
      .getElementById('transfer-window-trigger')
      ?.focus({ preventScroll: true });
  }
  function close() {
    pinned = false;
    maximized = false;
    offset = { x: 0, y: 0 };
    typeFilter = 'all';
    filter = 'all';
    minimize();
  }
  function outside(event: PointerEvent) {
    const target = event.target as Element;
    if (
      manager.visible &&
      !pinned &&
      !content.contains(target) &&
      !target.closest(
        '#transfer-window-trigger,.transfer-toolbar-menu,.transfer-tooltip,[role="alertdialog"],.confirmation-overlay,[data-placement="toast"]',
      )
    )
      manager.visible = false;
  }
  $effect(() => {
    if (manager.visible)
      void tick().then(() => content.focus({ preventScroll: true }));
  });
  async function remove(completedOnly: boolean) {
    if (removing) return;
    removing = true;
    try {
      if (completedOnly) await manager.removeCompleted();
      else await manager.removeAll();
    } finally {
      removing = false;
    }
  }
  function removeAll() {
    if (
      manager.tasks.some(
        (task) => task.state === 'running' || task.state === 'queued',
      )
    ) {
      onrequestconfirm({
        title: 'removeAllTransfers',
        description: 'removeAllTransfersWarning',
        confirmLabel: 'removeAllTransfers',
        danger: true,
        action: () => remove(false),
      });
    } else void remove(false);
  }
</script>

<svelte:window onpointerdown={outside} />
<div
  bind:this={content}
  id="transfer-window"
  class="transfer-window"
  class:front
  class:maximized
  role="dialog"
  aria-modal="false"
  aria-labelledby="transfer-window-title"
  tabindex="-1"
  hidden={!manager.visible}
  onpointerdowncapture={onactivate}
  onfocusin={onactivate}
  style:--transfer-x={offset.x + 'px'}
  style:--transfer-y={offset.y + 'px'}
  use:dragWindow={{ enabled: manager.visible && !maximized, move }}
>
  <WindowHeading
    titleId="transfer-window-title"
    title={t('fileTransfers')}
    icon={FolderInput}
    bind:pinned
    bind:maximized
    onminimize={minimize}
    onclose={close}
  />
  <div class="transfer-body">
    <div class="transfer-toolbar">
      <RadioGroup.Root
        class="transfer-filter transfer-status-filter"
        aria-label={t('filterTransferStatus')}
        orientation="horizontal"
        value={filter}
        onValueChange={(value) => (filter = value as Filter)}
      >
        {#each filters as value}
          <RadioGroup.Item
            class="transfer-filter-item"
            {value}
            title={filterText(value)}
          >
            <span>{filterText(value)}</span>
          </RadioGroup.Item>
        {/each}
      </RadioGroup.Root>
      <DropdownMenu.Root>
        <DropdownMenu.Trigger
          class="quiet-button transfer-type-filter"
          aria-label={`${t('filterTransferType')} · ${t(typeLabels[typeFilter])}`}
        >
          {t(typeLabels[typeFilter])}<ChevronDown
            size={13}
            aria-hidden="true"
          />
        </DropdownMenu.Trigger>
        <DropdownMenu.Portal>
          <DropdownMenu.Content
            preventScroll={false}
            strategy="fixed"
            class="menu transfer-toolbar-menu"
            sideOffset={4}
            align="end"
          >
            <DropdownMenu.RadioGroup
              value={typeFilter}
              aria-label={t('filterTransferType')}
              onValueChange={(value) => (typeFilter = value as TypeFilter)}
            >
              {#each types as value (value)}
                <DropdownMenu.RadioItem class="menu-item" {value}>
                  <span class="check-slot">
                    {#if typeFilter === value}<Check
                        size={14}
                        aria-hidden="true"
                      />{/if}
                  </span>
                  {t(typeLabels[value])}
                </DropdownMenu.RadioItem>
              {/each}
            </DropdownMenu.RadioGroup>
          </DropdownMenu.Content>
        </DropdownMenu.Portal>
      </DropdownMenu.Root>
      <DropdownMenu.Root>
        <DropdownMenu.Trigger
          class="quiet-button transfer-remove"
          disabled={removing || !manager.tasks.length}
          aria-busy={removing}
        >
          {#if removing}
            <LoaderCircle size={14} class="spin" aria-hidden="true" />
          {:else}
            <Trash size={14} aria-hidden="true" />
          {/if}
          {t('removeTransfers')}
        </DropdownMenu.Trigger>
        <DropdownMenu.Portal>
          <DropdownMenu.Content
            preventScroll={false}
            strategy="fixed"
            class="menu transfer-toolbar-menu"
            sideOffset={4}
            align="end"
          >
            <DropdownMenu.Item
              class="menu-item"
              disabled={!manager.tasks.some(
                (task) => task.state === 'completed',
              )}
              onSelect={() => void remove(true)}
            >
              {t('removeCompletedTransfers')}
            </DropdownMenu.Item>
            <DropdownMenu.Item class="menu-item" onSelect={removeAll}>
              {t('removeAllTransfers')}
            </DropdownMenu.Item>
          </DropdownMenu.Content>
        </DropdownMenu.Portal>
      </DropdownMenu.Root>
    </div>
    <TransferRows items={filteredTasks} {manager} disabled={removing} />
    {#if !filteredTasks.length}
      <div class="transfer-empty">
        <Server size={32} aria-hidden="true" />
        <span>
          {t(manager.tasks.length ? 'noMatchingTransfers' : 'noTransfers')}
        </span>
      </div>
    {/if}
  </div>
</div>
