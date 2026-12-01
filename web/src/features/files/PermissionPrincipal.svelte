<script lang="ts">
  import { Combobox } from 'bits-ui';
  import { ChevronDown } from '@lucide/svelte';
  import { principalLabel, type Principal } from './permissions';
  let {
    id,
    label,
    accounts,
    value = $bindable(),
    disabled,
  }: {
    id: string;
    label: string;
    accounts: Principal[];
    value: string;
    disabled: boolean;
  } = $props();
  const items = $derived(
    accounts.map((account) => {
      const label = principalLabel(account);
      return { value: label, label };
    }),
  );
  const selected = $derived(items.find((item) => item.value === value));
  const filtered = $derived(
    selected
      ? items
      : items.filter((item) =>
          item.label.toLowerCase().includes(value.trim().toLowerCase()),
        ),
  );
  let ref = $state<HTMLInputElement | null>(null);
</script>

<Combobox.Root
  type="single"
  {disabled}
  items={filtered}
  inputValue={value}
  value={selected?.value ?? ''}
  allowDeselect={false}
  onValueChange={(next) => (value = next)}
>
  <div class="principal">
    <Combobox.Input
      {id}
      bind:ref
      autocomplete="off"
      spellcheck={false}
      required
      oninput={(event) => (value = event.currentTarget.value)}
    />
    <Combobox.Trigger
      type="button"
      aria-label={label}
      onclick={() => ref?.focus()}
    >
      <ChevronDown size={14} />
    </Combobox.Trigger>
  </div>
  <Combobox.Portal>
    <Combobox.Content
      class="menu permission-accounts"
      sideOffset={4}
      align="start"
    >
      <Combobox.Viewport>
        {#each filtered as item (item.value)}
          <Combobox.Item class="menu-item" {...item}>
            {item.label}
          </Combobox.Item>
        {/each}
      </Combobox.Viewport>
    </Combobox.Content>
  </Combobox.Portal>
</Combobox.Root>

<style>
  .principal {
    position: relative;
  }
  .principal :global(input) {
    padding-right: 34px;
  }
  .principal :global(button) {
    position: absolute;
    right: 3px;
    top: 3px;
    bottom: 3px;
    width: 27px;
    display: grid;
    place-items: center;
    border: 0;
    border-radius: 4px;
    color: var(--muted);
    background: transparent;
  }
  .principal :global(button:hover:not(:disabled)) {
    background: var(--surface-hover);
  }
  :global(.menu.permission-accounts) {
    z-index: 115;
    min-width: var(--bits-combobox-anchor-width);
    max-height: min(250px, var(--bits-combobox-content-available-height));
  }
  :global(.permission-accounts [data-combobox-viewport]) {
    max-height: inherit;
    overflow: auto;
  }
  :global(.permission-accounts .menu-item) {
    min-height: 28px;
    padding: 4px 8px;
  }
</style>
