<script lang="ts">
  import { DropdownMenu } from 'bits-ui';
  import { Check, ChevronRight } from '@lucide/svelte';
  import type FileEditor from './FileEditor.svelte';
  import TextFormatMenu from './TextFormatMenu.svelte';
  import { language, t } from '@/shared/settings.svelte';
  import { editorThemes } from '@/app/settings/palettes';
  import type { Actions } from '@/app/settings/shortcuts';
  import ShortcutHint from '@/shared/components/ShortcutHint.svelte';
  let {
    editor,
    actions,
    palette,
    onpalette,
    pinned = $bindable(),
    maximized = $bindable(),
    showLineNumbers = $bindable(),
    wrapLines = $bindable(),
    fontSize = $bindable(),
    onminimize,
    onclose,
  }: {
    editor: FileEditor | undefined;
    actions: Actions;
    palette: string;
    onpalette: (value: string) => void;
    pinned: boolean;
    maximized: boolean;
    showLineNumbers: boolean;
    wrapLines: boolean;
    fontSize: number;
    onminimize: () => void;
    onclose: () => void;
  } = $props();
  const status = $derived(editor?.status());
  let searchRequested = false;
</script>

<div class="editor-menus">
  <DropdownMenu.Root>
    <DropdownMenu.Trigger class="editor-menu-trigger">
      {t('fileMenu')}
    </DropdownMenu.Trigger>
    <DropdownMenu.Portal>
      <DropdownMenu.Content
        preventScroll={false}
        class="menu editor-menu"
        data-file-window-menu
        sideOffset={6}
        align="start"
        onCloseAutoFocus={(event) => {
          if (searchRequested) {
            event.preventDefault();
            actions.search_editor?.();
            searchRequested = false;
          }
        }}
      >
        <DropdownMenu.Item
          class="menu-item"
          disabled={!actions.save}
          onSelect={() => actions.save?.()}
        >
          {t('save')}<ShortcutHint command="save" />
        </DropdownMenu.Item>
        <DropdownMenu.Item
          class="menu-item"
          disabled={!actions.save_as}
          onSelect={() => actions.save_as?.()}
        >
          {t('saveAs')}<ShortcutHint command="save_as" />
        </DropdownMenu.Item>
        <DropdownMenu.Item
          class="menu-item"
          disabled={!actions.search_editor}
          onSelect={() => (searchRequested = true)}
        >
          {t('search')}<ShortcutHint command="search_editor" />
        </DropdownMenu.Item>
        <DropdownMenu.Item
          class="menu-item"
          disabled={!actions.reloadEditor}
          onSelect={() => actions.reloadEditor?.()}
        >
          {t('reload')}
        </DropdownMenu.Item>
        <DropdownMenu.Item
          class="menu-item"
          disabled={!actions.downloadEditor}
          onSelect={() => actions.downloadEditor?.()}
        >
          {t('download')}
        </DropdownMenu.Item>
        <DropdownMenu.Separator class="menu-separator" />
        <TextFormatMenu {editor} kind="encoding" submenu />
        <DropdownMenu.Item
          class="menu-item"
          disabled={!status?.canEdit || !status.bom}
          onSelect={() => editor?.clearBOM()}
        >
          {t('clearBOM')}
        </DropdownMenu.Item>
        <TextFormatMenu {editor} kind="newline" submenu />
      </DropdownMenu.Content>
    </DropdownMenu.Portal>
  </DropdownMenu.Root>
  <DropdownMenu.Root>
    <DropdownMenu.Trigger class="editor-menu-trigger">
      {t('viewMenu')}
    </DropdownMenu.Trigger>
    <DropdownMenu.Portal>
      <DropdownMenu.Content
        preventScroll={false}
        class="menu editor-menu"
        data-file-window-menu
        sideOffset={6}
        align="start"
      >
        <DropdownMenu.CheckboxItem class="menu-item" bind:checked={pinned}>
          {t('pin')}<span class="menu-arrow">
            {#if pinned}<Check size={13} />{/if}
          </span>
        </DropdownMenu.CheckboxItem>
        <DropdownMenu.Item class="menu-item" onSelect={onminimize}>
          {t('minimize')}
        </DropdownMenu.Item>
        <DropdownMenu.Item
          class="menu-item"
          onSelect={() => (maximized = !maximized)}
        >
          {t(maximized ? 'restore' : 'maximize')}
        </DropdownMenu.Item>
        <DropdownMenu.Item class="menu-item" onSelect={onclose}>
          {t('close')}
        </DropdownMenu.Item>
        <DropdownMenu.Separator class="menu-separator" />
        <DropdownMenu.Sub>
          <DropdownMenu.SubTrigger
            class="menu-item"
            disabled={!status?.canWrap}
          >
            {t('wordWrap')}<span class="editor-menu-value">
              {t(wrapLines && status?.canWrap ? 'yes' : 'no')}
            </span><ChevronRight size={13} />
          </DropdownMenu.SubTrigger>
          <DropdownMenu.Portal>
            <DropdownMenu.SubContent
              class="menu editor-menu"
              data-file-window-menu
              sideOffset={4}
            >
              <DropdownMenu.RadioGroup
                value={wrapLines ? 'yes' : 'no'}
                onValueChange={(value) => (wrapLines = value === 'yes')}
              >
                {#each ['yes', 'no'] as value}
                  <DropdownMenu.RadioItem class="menu-item" {value}>
                    <span class="check-slot">
                      {#if (wrapLines ? 'yes' : 'no') === value}<Check
                          size={13}
                        />{/if}
                    </span>{t(value as 'yes' | 'no')}
                  </DropdownMenu.RadioItem>
                {/each}
              </DropdownMenu.RadioGroup>
            </DropdownMenu.SubContent>
          </DropdownMenu.Portal>
        </DropdownMenu.Sub>
        <DropdownMenu.Item
          class="menu-item"
          disabled={!editor}
          onSelect={() => (showLineNumbers = !showLineNumbers)}
        >
          {t(showLineNumbers ? 'hideLineNumbers' : 'showLineNumbers')}
        </DropdownMenu.Item>
        <DropdownMenu.Separator class="menu-separator" />
        <DropdownMenu.Item
          class="menu-item"
          disabled={!editor}
          onSelect={() => fontSize++}
        >
          {t('increaseFontSize')}
        </DropdownMenu.Item>
        <DropdownMenu.Item
          class="menu-item"
          disabled={!editor || fontSize <= 8}
          onSelect={() => fontSize--}
        >
          {t('decreaseFontSize')}
        </DropdownMenu.Item>
        <DropdownMenu.Item
          class="menu-item"
          disabled={!editor}
          onSelect={() => (fontSize = 12)}
        >
          {t('defaultFontSize')}
        </DropdownMenu.Item>
        <DropdownMenu.Separator class="menu-separator" />
        <DropdownMenu.Sub>
          <DropdownMenu.SubTrigger class="menu-item">
            {t('theme')}<ChevronRight class="menu-arrow" size={14} />
          </DropdownMenu.SubTrigger>
          <DropdownMenu.SubContent
            class="menu"
            data-file-window-menu
            sideOffset={4}
          >
            <DropdownMenu.RadioGroup value={palette} onValueChange={onpalette}>
              {#each Object.entries(editorThemes) as [id, theme] (id)}
                <DropdownMenu.RadioItem value={id} class="menu-item">
                  <span class="check-slot">
                    {#if palette === id}<Check size={13} />{/if}
                  </span>{language() === 'zh'
                    ? (theme.nameZh ?? theme.name)
                    : theme.name}
                </DropdownMenu.RadioItem>
              {/each}
            </DropdownMenu.RadioGroup>
          </DropdownMenu.SubContent>
        </DropdownMenu.Sub>
      </DropdownMenu.Content>
    </DropdownMenu.Portal>
  </DropdownMenu.Root>
</div>
