<script lang="ts">
  import { ContextMenu } from 'bits-ui';
  import {
    File,
    Scissors,
    Copy,
    ClipboardPaste,
    FilePlus,
    FolderPlus,
    Upload,
    FolderUp,
    Pencil,
    PenLine,
    Shield,
    SquareDashedPlus,
    Link,
    Download,
    Trash2,
  } from '@lucide/svelte';
  import { t, type Message } from '@/shared/settings.svelte';
  import ShortcutHint from '@/shared/components/ShortcutHint.svelte';
  import type { Actions } from '@/app/settings/shortcuts';
  let { actions }: { actions: Actions } = $props();
  const sections = [
    [
      ['openFile', File, 'openFile'],
      ['cutFiles', Scissors, 'cutFiles'],
      ['copyFiles', Copy, 'copySelection'],
      ['pasteFiles', ClipboardPaste, 'paste'],
    ],
    [
      ['newFile', FilePlus, 'newFile'],
      ['newDirectory', FolderPlus, 'newDirectory'],
      ['createLink', SquareDashedPlus, 'createLink'],
      ['uploadFiles', Upload, 'uploadFiles'],
      ['uploadFolder', FolderUp, 'uploadFolder'],
    ],
    [
      ['renameFile', Pencil, 'rename'],
      ['editLink', PenLine, 'editLink'],
      ['managePermissions', Shield, 'managePermissions'],
      ['copyPath', Link, 'copyPath'],
      ['downloadFiles', Download, 'download'],
      ['deleteFiles', Trash2, 'deleteFiles'],
    ],
  ] satisfies [string, typeof File, Message][][];
</script>

<ContextMenu.Portal>
  <ContextMenu.Content class="menu file-context-menu">
    {#each sections as section, index (index)}
      {#if index}<ContextMenu.Separator class="menu-separator" />{/if}
      {#each section as [command, Icon, label] (command)}
        <ContextMenu.Item
          class={command === 'deleteFiles' ? 'menu-item danger' : 'menu-item'}
          disabled={!actions[command]}
          onSelect={() => actions[command]?.()}
        >
          <Icon size={14} />{t(label)}<ShortcutHint {command} />
        </ContextMenu.Item>
      {/each}
    {/each}
  </ContextMenu.Content>
</ContextMenu.Portal>
