<script lang="ts">
  import Feedback from '@/shared/components/Feedback.svelte';
  import { tick } from 'svelte';
  import { t } from '@/shared/settings.svelte';
  import {
    browserReserved,
    commands,
    defaultShortcut,
    keystroke,
    shortcut,
    shortcutConflicts,
    shortcutGroups,
    shortcutLabel,
    type Command,
  } from './shortcuts';

  let { value = $bindable() }: { value: Record<string, string> } = $props();
  let query = $state('');
  let editing = $state<Command>();
  let stroke = $state('');
  let capture = $state<HTMLInputElement>();
  let conflict = $derived(
    editing ? shortcutConflicts(value, editing, stroke) : [],
  );
  let reserved = $derived(browserReserved(stroke));
  let normalized = $derived(query.trim().toLowerCase());
  const ids = Object.keys(commands) as Command[];
  const groups = Object.entries(shortcutGroups);

  function matches(id: Command) {
    const binding = shortcut(value, id);
    return [t(commands[id][1]), binding, shortcutLabel(binding)].some((text) =>
      text.toLowerCase().includes(normalized),
    );
  }
  function edit(id: Command) {
    editing = id;
    stroke = '';
    void tick().then(() => capture?.focus());
  }
  function record(event: KeyboardEvent) {
    if (event.key === 'Tab') return;
    event.stopPropagation();
    if (event.key === 'Escape') {
      event.preventDefault();
      editing = undefined;
      return;
    }
    const key = keystroke(event);
    if (!key) return;
    event.preventDefault();
    if (!event.repeat) stroke = key;
  }
  function assign(id: Command) {
    if (!stroke || reserved) return;
    for (const command of conflict) value[command] = '';
    if (stroke === defaultShortcut(id)) delete value[id];
    else value[id] = stroke;
    editing = undefined;
  }
</script>

<div class="shortcut-tools">
  <input
    type="search"
    aria-label={t('findShortcut')}
    placeholder={t('findShortcut')}
    bind:value={query}
  />
  <button
    type="button"
    class="quiet-button"
    disabled={!Object.keys(value).length}
    onclick={() => {
      value = {};
      editing = undefined;
    }}
  >
    {t('resetShortcuts')}
  </button>
</div>
{#each groups as [scope, group] (scope)}
  {@const listed = ids.filter((id) => commands[id][0] === scope && matches(id))}
  {#if listed.length}
    <h3>{t(group)}</h3>
    {#each listed as id (id)}
      {@const assigned = shortcut(value, id)}
      <div class="shortcut-row">
        <span>
          {t(commands[id][1])}{#if Object.hasOwn(value, id)}
            <small>{t('customShortcut')}</small>{/if}
        </span>
        {#if editing === id}
          <div class="shortcut-editor">
            <div class="form-field">
              <input
                aria-label={t('recordShortcut')}
                placeholder={t('recordShortcut')}
                bind:this={capture}
                value={shortcutLabel(stroke)}
                readonly
                onkeydown={record}
              />
              {#if reserved}
                <Feedback
                  message={t('reservedShortcut')}
                  tone="warning"
                  placement="field"
                />
              {/if}
              {#if conflict.length}
                <Feedback
                  tone="warning"
                  placement="field"
                  message={t('shortcutConflict').replace(
                    '{name}',
                    conflict.map((other) => t(commands[other][1])).join(', '),
                  )}
                />
              {/if}
            </div>
            <button
              type="button"
              class="quiet-button"
              disabled={!stroke || reserved}
              onclick={() => assign(id)}
            >
              {t(conflict.length ? 'replaceShortcut' : 'save')}
            </button>
            <button
              type="button"
              class="quiet-button"
              onclick={() => (editing = undefined)}
            >
              {t('cancel')}
            </button>
          </div>
        {:else}
          <div class="shortcut-editor">
            <button
              type="button"
              class="quiet-button"
              aria-label={`${t('recordKeys')} · ${t(commands[id][1])}`}
              onclick={() => edit(id)}
            >
              <kbd>
                {assigned ? shortcutLabel(assigned) : t('unassignedShortcut')}
              </kbd>
            </button>
            {#if assigned}<button
                type="button"
                class="quiet-button"
                onclick={() => (value[id] = '')}
              >
                {t('unbindShortcut')}
              </button>{/if}
            {#if Object.hasOwn(value, id)}<button
                type="button"
                class="quiet-button"
                onclick={() => delete value[id]}
              >
                {t('resetShortcut')}
              </button>{/if}
          </div>
        {/if}
      </div>
    {/each}
  {/if}
{/each}

<style>
  .shortcut-tools,
  .shortcut-row,
  .shortcut-editor {
    display: flex;
    align-items: center;
    gap: 5px;
  }
  .shortcut-tools,
  .shortcut-row {
    justify-content: space-between;
  }
  .shortcut-tools input,
  .shortcut-editor input {
    border: 1px solid var(--border);
    border-radius: 6px;
    min-height: var(--settings-control-height);
    padding: 2px 6px;
    font-size: 12px;
    min-width: 0;
  }
  .shortcut-tools input {
    flex: 1;
  }
  .shortcut-row {
    min-height: calc(var(--settings-control-height) + 10px);
    padding: 1px 0;
    border-bottom: 1px solid var(--border);
    font-size: 12px;
    flex-wrap: wrap;
  }
  .shortcut-row:last-child {
    border-bottom: none;
  }
  .shortcut-row:has(.form-field > :global(.feedback)) {
    padding-bottom: 8px;
  }
  .shortcut-editor {
    flex-wrap: wrap;
  }
  .shortcut-editor:has(.form-field) {
    align-items: flex-start;
  }
  .shortcut-tools .quiet-button,
  .shortcut-editor .quiet-button {
    min-height: var(--settings-control-height);
    font-size: 11px;
    padding: 2px 6px;
  }
  small {
    color: var(--muted);
  }
  h3 {
    font-size: 12px;
    font-weight: 650;
    margin: 9px 0 2px;
  }
</style>
