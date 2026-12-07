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
      ['open_file', File, 'openFile'],
      ['cut_files', Scissors, 'cutFiles'],
      ['copy_files', Copy, 'copySelection'],
      ['paste_files', ClipboardPaste, 'paste'],
      ['pasteLocal', ClipboardPaste, 'pasteLocalFiles'],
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
      ['copy_path', Link, 'copyPath'],
      ['downloadFiles', Download, 'download'],
      ['delete_files', Trash2, 'deleteFiles'],
    ],
  ] satisfies [string, typeof File, Message][][];
</script>

<ContextMenu.Portal>
  <ContextMenu.Content class="menu file-context-menu">
    {#each sections as section, index (index)}
      {#if index}<ContextMenu.Separator class="menu-separator" />{/if}
      {#each section as [command, Icon, label] (command)}
        <ContextMenu.Item
          class={command === 'delete_files' ? 'menu-item danger' : 'menu-item'}
          disabled={!actions[command]}
          onSelect={() => actions[command]?.()}
        >
          <Icon size={14} />{t(label)}<ShortcutHint {command} />
        </ContextMenu.Item>
      {/each}
    {/each}
  </ContextMenu.Content>
</ContextMenu.Portal>
