<script module lang="ts">
  import type { Node } from '@/features/nodes/types';
  import type { FileEntry } from '@/features/files/api';
  import type { FileKind } from '@/features/files/editor/file-kind';
  export type OpenedFile = {
    id: number;
    node: Node;
    entry: FileEntry;
    kind: FileKind;
    forceText?: boolean;
    loading: boolean;
    link?: { path: string; pending: boolean; error?: string };
    dirty: boolean;
    saving: boolean;
    missing?: boolean;
    nodeMissing?: boolean;
    externalChanged?: boolean;
  };
</script>

<script lang="ts">
  import { tick } from 'svelte';
  import { allows } from '@/features/nodes/types';
  import { SvelteMap } from 'svelte/reactivity';
  import { sortableTabs, reorderTabs } from '@/shared/tab-sort';
  import { scrollTabs } from '@/shared/tab-scroll';
  import { dragWindow } from '@/shared/window-drag';
  import {
    X,
    Braces,
    FileText,
    Download,
    LoaderCircle,
    Lock,
    TriangleAlert,
    Check,
  } from '@lucide/svelte';
  import type { Transfers } from '@/features/transfers/store.svelte';
  import {
    browserSettings,
    saveSettings,
  } from '@/app/settings/preferences.svelte';
  import type { Confirmation } from '@/shared/components/ConfirmDialog.svelte';
  import MediaPreview from '@/features/files/editor/MediaPreview.svelte';
  import type FileEditor from '@/features/files/editor/FileEditor.svelte';
  const editors = new SvelteMap<number, FileEditor>();
  const previews = new SvelteMap<number, MediaPreview>();
  import EditorMenu from './EditorMenu.svelte';
  import SaveAsDialog from './SaveAsDialog.svelte';
  import { isMac, shortcutsFor, type Actions } from '@/app/settings/shortcuts';
  import EditorEmptyState from './EditorEmptyState.svelte';
  import FileLoadFeedback from './FileLoadFeedback.svelte';
  import FileOpenFallback from './FileOpenFallback.svelte';
  import TabContextMenu from '@/shared/components/TabContextMenu.svelte';
  import TabOverflowMenu from '@/shared/components/TabOverflowMenu.svelte';
  import WindowHeading from '@/shared/components/WindowHeading.svelte';
  import TextFormatMenu from './TextFormatMenu.svelte';
  import { t, bytes } from '@/shared/settings.svelte';
  let {
    files = $bindable(),
    visible,
    front,
    selected,
    manager,
    onactivate,
    onselect,
    onresolve,
    onminimize,
    onremove,
    onclose,
    onrequestconfirm,
    onerror,
  }: {
    files: OpenedFile[];
    visible: boolean;
    front: boolean;
    selected: number;
    manager: Transfers;
    onactivate: () => void;
    onselect: (id: number) => void;
    onresolve: (file: OpenedFile) => void;
    onminimize: () => void;
    onremove: (ids: number[]) => void;
    onclose: () => void;
    onrequestconfirm: (request: Confirmation) => void;
    onerror: (message: string) => void;
  } = $props();
  let pinned = $state(false),
    maximized = $state(false),
    content = $state<HTMLDivElement | null>(null);
  const style = $derived(browserSettings.editor);
  function changeStyle<
    Key extends 'line_numbers' | 'word_wrap' | 'font_size' | 'palette',
  >(key: Key, value: (typeof style)[Key]) {
    void saveSettings({ browser: { editor: { [key]: value } } }).catch(
      (failure: Error) => onerror(failure.message),
    );
  }
  let saveAs = $state<{ file: OpenedFile; editor: FileEditor }>();
  $effect(() => {
    if (saveAs && !allows(saveAs.file.node, 'file_manager')) saveAs = undefined;
  });
  let rectangle = $state({
    x: Math.max(8, (innerWidth - 920) / 2),
    y: Math.max(8, (innerHeight - 640) / 2),
    width: Math.min(920, innerWidth - 16),
    height: Math.min(640, innerHeight - 16),
  });
  const current = $derived(
    files.find((f) => f.id === selected) || files.at(-1),
  );
  const editor = $derived(current ? editors.get(current.id) : undefined);
  const status = $derived(editor?.status());
  const saveState = $derived(
    current?.loading
      ? 'loading'
      : current?.kind !== 'text' || status?.readonly
        ? 'readOnly'
        : current?.saving
          ? 'savingFile'
          : current?.dirty
            ? 'unsavedChanges'
            : 'savedFile',
  );
  const ids = $derived(files.map((file) => file.id));
  let editorModule =
    $state.raw<Promise<typeof import('./FileEditor.svelte')>>();
  let editorModuleFailed = $state(false);
  function loadEditorModule() {
    editorModuleFailed = false;
    editorModule = import('./FileEditor.svelte').catch((failure) => {
      editorModuleFailed = true;
      throw failure;
    });
  }
  $effect(() => {
    if (editorModuleFailed) {
      for (const file of files)
        if (file.kind === 'text' && !file.link?.pending) file.loading = false;
    } else if (
      !editorModule &&
      files.some((file) => file.kind === 'text' && !file.link?.pending)
    ) {
      loadEditorModule();
    }
  });
  function canReload(file: OpenedFile) {
    return (
      allows(file.node, 'file_manager') &&
      file.node.online &&
      !file.loading &&
      !file.saving &&
      (file.link?.pending || file.kind !== 'download')
    );
  }
  function reload(id: number) {
    const file = files.find((item) => item.id === id);
    if (!file || !canReload(file)) return;
    if (file.link?.pending) onresolve(file);
    else if (editors.has(id)) editors.get(id)!.reload();
    else if (file.kind === 'text') {
      file.loading = true;
      loadEditorModule();
    } else previews.get(id)?.reload();
  }
  function download(file = current) {
    if (file && allows(file.node, 'file_manager'))
      void manager
        .download(file.node, [file.entry])
        .catch((failure) => onerror(failure.message));
  }
  function openAsText(file: OpenedFile) {
    file.forceText = true;
    file.loading = true;
    file.kind = 'text';
  }
  const shown = $derived(visible);
  function move(dx: number, dy: number) {
    rectangle.x += dx;
    rectangle.y += dy;
  }
  function outside(event: PointerEvent) {
    const target = event.target as Element;
    if (
      visible &&
      !pinned &&
      !content?.contains(target) &&
      !saveAs &&
      !target.closest(
        '[data-file-window-menu],[role="alertdialog"],[data-placement="toast"]',
      )
    )
      onminimize();
  }
  function openSaveAs() {
    if (!editor || !current || !status?.canSaveAs) return;
    editor.prepareSaveAs();
    saveAs = { file: current, editor };
  }
  function confirmClose(targets: OpenedFile[], close: () => void) {
    const dirty = targets.filter((file) => file.dirty);
    if (!dirty.length) {
      close();
      return;
    }
    onrequestconfirm({
      title: 'saveChangesBeforeClosing',
      description: 'confirmCloseFiles',
      confirmLabel: 'save',
      detail: () =>
        dirty
          .filter((file) => file.dirty)
          .map((file) => file.node.name + ' · ' + file.entry.path)
          .join('\n'),
      secondary: { label: 'dontSave', action: close },
      async action() {
        for (const file of dirty) {
          if (!file.dirty) continue;
          await editors.get(file.id)?.save();
          if (file.dirty)
            throw new Error(
              t('fileSaveFailed').replace('{name}', () => file.entry.name),
            );
        }
        close();
      },
    });
  }
  function closeTabs(ids: number[]) {
    confirmClose(
      files.filter((file) => ids.includes(file.id)),
      () => onremove(ids),
    );
  }
  function closeWindow() {
    confirmClose(files, onclose);
  }
  const editorActions = $derived.by(() => {
    const actions: Actions = {};
    if (!current) return actions;
    if (status?.canSave) actions.save = () => void editor?.save();
    if (status?.canSaveAs) actions.save_as = openSaveAs;
    if (status?.loaded) actions.search_editor = () => editor?.search();
    if (canReload(current)) actions.reloadEditor = () => reload(current.id);
    if (
      allows(current.node, 'file_manager') &&
      current.node.online &&
      !current.link?.pending
    )
      actions.downloadEditor = download;
    return actions;
  });
  const handleShortcuts = shortcutsFor(
    'editor',
    () => browserSettings.shortcuts,
    () => editorActions,
  );
  function handleKeydown(event: KeyboardEvent) {
    if (event.defaultPrevented || saveAs || event.isComposing) return;
    if (handleShortcuts(event)) return;
    // CodeMirror's built-in search follows the configured Probex binding.
    if (
      event.key.toLowerCase() === 'f' &&
      (isMac() ? event.metaKey : event.ctrlKey) &&
      !event.shiftKey &&
      !event.altKey &&
      Object.hasOwn(browserSettings.shortcuts, 'search_editor')
    ) {
      event.stopPropagation();
      return;
    }
    if (event.key === 'Escape' && editor?.closeSearch()) event.preventDefault();
  }
  $effect(() => {
    if (shown) void tick().then(() => content?.focus({ preventScroll: true }));
  });
  $effect(() => {
    if (shown && current) {
      const id = current.id;
      void tick().then(() =>
        document
          .getElementById(`file-tab-${id}`)
          ?.scrollIntoView({ block: 'nearest', inline: 'nearest' }),
      );
    }
  });
  $effect(() => {
    if (!content) return;
    const observer = new ResizeObserver(() => {
      if (!maximized && shown) {
        rectangle.width = content!.offsetWidth;
        rectangle.height = content!.offsetHeight;
      }
    });
    observer.observe(content);
    return () => observer.disconnect();
  });
</script>

<svelte:window onpointerdown={outside} />
<div
  bind:this={content}
  role="dialog"
  aria-modal="false"
  aria-labelledby="file-window-title"
  aria-describedby="file-window-description"
  tabindex="-1"
  hidden={!shown}
  class="file-window"
  class:front
  class:maximized
  onpointerdowncapture={onactivate}
  onfocusin={onactivate}
  onkeydowncapture={handleKeydown}
  style:left={maximized ? '8px' : rectangle.x + 'px'}
  style:top={maximized ? '8px' : rectangle.y + 'px'}
  style:width={maximized ? 'calc(100vw - 16px)' : rectangle.width + 'px'}
  style:height={maximized ? 'calc(100dvh - 16px)' : rectangle.height + 'px'}
  use:dragWindow={{ enabled: !maximized && shown, move }}
>
  <WindowHeading
    titleId="file-window-title"
    title={t('editor')}
    icon={Braces}
    bind:pinned
    bind:maximized
    {onminimize}
    onclose={closeWindow}
  >
    <EditorMenu
      {editor}
      actions={editorActions}
      palette={style.palette}
      onpalette={(value) => changeStyle('palette', value)}
      bind:pinned
      bind:maximized
      bind:wrapLines={
        () => style.word_wrap, (value) => changeStyle('word_wrap', value)
      }
      bind:showLineNumbers={
        () => style.line_numbers, (value) => changeStyle('line_numbers', value)
      }
      bind:fontSize={
        () => style.font_size, (value) => changeStyle('font_size', value)
      }
      {onminimize}
      onclose={closeWindow}
    />
    <p id="file-window-description" class="sr-only">
      {t('fileWindowDescription')}
    </p>
  </WindowHeading>
  <div class="file-window-tabs">
    <div
      class="tabs-scroll"
      onwheel={scrollTabs}
      use:sortableTabs={(from, to) => (files = reorderTabs(files, from, to))}
      role="tablist"
      aria-label={t('openFiles')}
    >
      {#if !files.length}<div class="workspace-tab tab-wrap active">
          <button
            class="file-tab-title tab-title"
            role="tab"
            id="file-tab-welcome"
            aria-controls="file-content-welcome"
            aria-selected="true"
          >
            <span>{t('welcome')}</span>
          </button>
        </div>{/if}
      {#each files as file, index (file.id)}<TabContextMenu
          id={file.id}
          {ids}
          active={file.id === current?.id}
          reloadLabel="reload"
          canReload={!!canReload(file)}
          insideEditor
          onreload={reload}
          onclose={closeTabs}
        >
          <button
            class="file-tab-title tab-title"
            class:dirty={file.dirty}
            aria-label={`${file.entry.name}(${file.node.name})${file.dirty ? ' · ' + t('unsavedChanges') : ''}`}
            role="tab"
            id={`file-tab-${file.id}`}
            aria-controls={`file-content-${file.id}`}
            aria-selected={file.id === current?.id}
            tabindex={file.id === current?.id ? 0 : -1}
            onclick={() => onselect(file.id)}
            title={`${file.node.name} · ${file.entry.path}`}
            onkeydown={(e) => {
              if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') {
                e.preventDefault();
                const next =
                  files[
                    (index + (e.key === 'ArrowRight' ? 1 : files.length - 1)) %
                      files.length
                  ];
                onselect(next.id);
                document.getElementById(`file-tab-${next.id}`)?.focus();
              }
            }}
          >
            <span>{file.entry.name}({file.node.name})</span>
          </button><button
            class="tab-close"
            aria-label={`${t('close')} ${file.entry.name}`}
            onclick={() => closeTabs([file.id])}
          >
            <X size={13} />
          </button>
          {#if file.saving}<span
              class="file-tab-saving"
              aria-label={t('savingFile')}
            >
              <LoaderCircle class="spin" size={14} aria-hidden="true" />
            </span>{/if}
        </TabContextMenu>{/each}
    </div>
    <TabOverflowMenu
      {ids}
      active={current?.id}
      onclose={closeTabs}
      insideEditor
    />
  </div>
  {#if !files.length}<div
      class="file-window-content"
      role="tabpanel"
      id="file-content-welcome"
      aria-labelledby="file-tab-welcome"
    >
      <EditorEmptyState icon={FileText} message={t('editorWelcome')} />
    </div>{/if}
  {#each files as file (file.id)}<div
      class="file-window-content"
      role="tabpanel"
      id={`file-content-${file.id}`}
      aria-labelledby={`file-tab-${file.id}`}
      hidden={file.id !== current?.id}
    >
      {#if !allows(file.node, 'file_manager') && !(file.kind === 'text' && file.dirty)}
        <EditorEmptyState icon={Lock} message={t('fileManagerDisabled')} />
      {:else if file.link?.pending}
        {#if file.link.error}<FileLoadFeedback
            error={file.link.error}
            onretry={() => reload(file.id)}
            disabled={!file.node.online}
          />{/if}
      {:else if file.kind === 'text'}
        {#if editorModule}
          {#await editorModule then editor}<editor.default
              bind:this={
                () => editors.get(file.id),
                (value) => {
                  if (value) editors.set(file.id, value);
                  else editors.delete(file.id);
                }
              }
              {file}
              wrapLines={style.word_wrap}
              showLineNumbers={style.line_numbers}
              fontSize={style.font_size}
              active={shown && file.id === current?.id}
              {onrequestconfirm}
              {onerror}
              ondownload={() => download(file)}
            />{:catch failure}<FileLoadFeedback
              error={failure.message}
              onretry={() => reload(file.id)}
              disabled={!file.node.online}
            />{/await}
        {/if}
      {:else if file.kind === 'download'}
        <FileOpenFallback
          disabled={!file.node.online || !!file.missing || !!file.nodeMissing}
          onopen={() => openAsText(file)}
          ondownload={() => download(file)}
        />
      {:else}<MediaPreview
          bind:this={
            () => previews.get(file.id),
            (value) => {
              if (value) previews.set(file.id, value);
              else previews.delete(file.id);
            }
          }
          {file}
          active={shown && file.id === current?.id}
          {manager}
          {onerror}
        />{/if}
    </div>{/each}
  <footer class="file-window-footer window-drag-area">
    {#if current}<div class="editor-status-left">
        <span
          class="editor-save-state"
          class:dirty={saveState === 'unsavedChanges'}
        >
          {#if saveState === 'loading' || saveState === 'savingFile'}
            <LoaderCircle class="spin" size={12} aria-hidden="true" />
          {:else if saveState === 'readOnly'}
            <Lock size={12} aria-hidden="true" />
          {:else if saveState === 'unsavedChanges'}
            <TriangleAlert size={12} aria-hidden="true" />
          {:else}
            <Check size={12} aria-hidden="true" />
          {/if}
          {t(saveState)}
        </span>
        <span
          class="editor-status-path"
          title={`${current?.entry.path}(${current?.node.name})`}
        >
          {current?.entry.path}({current?.node.name})
        </span>
        <span class="editor-file-size">
          {current?.entry.size === undefined ? '—' : bytes(current.entry.size)}
        </span>
      </div>
      <div class="editor-status-right">
        {#if status?.loaded && current.kind === 'text'}
          <span>
            {t('editorLine').replace('{line}', String(status?.line || 1))}
          </span>
          <TextFormatMenu {editor} kind="encoding" />
          <TextFormatMenu {editor} kind="newline" />
        {/if}
        <button
          class="icon-button"
          aria-label={t('download')}
          title={t('download')}
          disabled={!allows(current.node, 'file_manager') ||
            !current.node.online ||
            current.link?.pending}
          onclick={() => download()}
        >
          <Download size={14} />
        </button>
      </div>{/if}
  </footer>
</div>

{#if saveAs}
  <SaveAsDialog
    file={saveAs.file}
    onsave={(path) => saveAs!.editor.saveAs(path)}
    onclose={() => {
      saveAs = undefined;
      content?.focus({ preventScroll: true });
    }}
  />
{/if}
