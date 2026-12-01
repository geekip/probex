<script lang="ts">
  import { browserSettings } from '@/app/settings/preferences.svelte';
  import {
    commands,
    shortcut,
    shortcutLabel,
    type Command,
  } from '@/app/settings/shortcuts';
  let { command }: { command: string } = $props();
  const binding = $derived(
    Object.hasOwn(commands, command)
      ? shortcut(browserSettings.shortcuts, command as Command)
      : '',
  );
</script>

{#if binding}<kbd aria-hidden="true">{shortcutLabel(binding)}</kbd>{/if}

<style>
  kbd {
    margin-inline-start: auto;
    padding-inline-start: 10px;
    font-size: 11px;
    color: var(--muted);
    white-space: nowrap;
  }
</style>
