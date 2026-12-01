<script lang="ts" generics="Value extends string | string[]">
  import { Select } from 'bits-ui';
  import { Check, ChevronDown } from '@lucide/svelte';

  let {
    value = $bindable(),
    items,
    label,
  }: {
    value: Value;
    items: { value: string; label: string }[];
    label: string;
  } = $props();
  const selected = $derived(
    items.filter((item) =>
      Array.isArray(value) ? value.includes(item.value) : value === item.value,
    ),
  );
</script>

{#snippet control()}
  <Select.Trigger class="settings-select" aria-label={label}>
    <span>{selected.map((item) => item.label).join(', ') || '—'}</span>
    <ChevronDown size={14} aria-hidden="true" />
  </Select.Trigger>
  <Select.Portal>
    <Select.Content
      class="menu settings-select-menu"
      sideOffset={4}
      align="end"
    >
      <Select.Viewport>
        {#each items as item (item.value)}
          <Select.Item class="menu-item" value={item.value} label={item.label}>
            {#snippet children({ selected: checked })}
              <span>{item.label}</span>
              {#if checked}<Check size={14} aria-hidden="true" />{/if}
            {/snippet}
          </Select.Item>
        {/each}
      </Select.Viewport>
    </Select.Content>
  </Select.Portal>
{/snippet}

{#if Array.isArray(value)}
  <Select.Root
    type="multiple"
    {items}
    bind:value={() => value as string[], (next) => (value = next as Value)}
  >
    {@render control()}
  </Select.Root>
{:else}
  <Select.Root
    type="single"
    {items}
    bind:value={() => value as string, (next) => (value = next as Value)}
  >
    {@render control()}
  </Select.Root>
{/if}

<style>
  :global(.settings-select) {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 5px;
    border: 1px solid var(--border);
    border-radius: 5px;
    width: 100%;
    min-width: 0;
    min-height: var(--settings-control-height);
    padding: 2px 7px;
    color: var(--text);
    background: var(--surface);
    text-align: left;
  }
  :global(.settings-select span) {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  :global(.menu.settings-select-menu) {
    z-index: 115;
    min-width: max(128px, var(--bits-select-anchor-width));
    max-height: min(280px, var(--bits-select-content-available-height));
  }
  :global(.settings-select-menu [data-select-viewport]) {
    max-height: inherit;
    overflow-y: auto;
  }
  :global(.settings-select-menu .menu-item) {
    justify-content: space-between;
    gap: 12px;
    min-height: 28px;
    padding: 3px 7px;
  }
</style>
