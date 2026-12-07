<script lang="ts">
  import { untrack, onMount } from 'svelte';
  import { basicSetup } from 'codemirror';
  import { Compartment, EditorState } from '@codemirror/state';
  import { EditorView, keymap } from '@codemirror/view';
  import { indentWithTab } from '@codemirror/commands';
  import { openSearchPanel, closeSearchPanel } from '@codemirror/search';
  import {
    HighlightStyle,
    indentUnit,
    LanguageDescription,
    syntaxHighlighting,
  } from '@codemirror/language';
  import { languages } from '@codemirror/language-data';
  import { editorColors, editorSyntaxStyles } from '@/app/settings/palettes';
  import { browserSettings } from '@/app/settings/preferences.svelte';
  import EditorNotice from './EditorNotice.svelte';
  import FileLoadFeedback from './FileLoadFeedback.svelte';
  import FileOpenFallback from './FileOpenFallback.svelte';
  import PendingLabel from '@/shared/components/PendingLabel.svelte';
  import { FileError } from '@/features/files/api';
  import { exchangeFile } from '@/features/files/stream';
  import { coalesce } from '@/shared/coalesce';
  import { useWorkspace } from '@/shared/workspace.svelte';
  import type { TextMeta } from './types';
  import { allows } from '@/features/nodes/types';
  import type { OpenedFile } from '@/features/files/editor/FileWindow.svelte';
  import type { Confirmation } from '@/shared/components/ConfirmDialog.svelte';
  import {
    editorDocument,
    editorContent,
    sameEditorContent,
    newlineLabel,
    chooseNewline,
    newlineState,
  } from '@/features/files/editor/newlines';
  import { t, bytes, dark, language } from '@/shared/settings.svelte';
  let {
    file,
    active,
    onrequestconfirm,
    onerror,
    ondownload,
    showLineNumbers,
    wrapLines,
    fontSize,
  }: {
    file: OpenedFile;
    active: boolean;
    onrequestconfirm: (request: Confirmation) => void;
    onerror: (message: string) => void;
    ondownload: () => void;
    showLineNumbers: boolean;
    wrapLines: boolean;
    fontSize: number;
  } = $props();
  const workspace = useWorkspace();
  let host: HTMLDivElement, previewHost: HTMLDivElement;
  let previewVisible = $state(false);
  let view: EditorView | undefined;
  let savedState: EditorState;
  let document = $state<TextMeta>(),
    loadError = $state(''),
    blocked = $state<'encoding' | 'size'>(),
    previewBytes = $state(0),
    error = $state(''),
    conflict = $state(false),
    hasLongLines = $state(false);
  let encoding = $state<'utf-8' | 'gbk'>('utf-8'),
    bom = $state(false),
    separator = $state('LF'),
    line = $state(1);
  let controller: AbortController | undefined,
    disposed = false;
  let autoSaveTimer: ReturnType<typeof setTimeout> | undefined;
  const input = new Compartment(),
    theme = new Compartment(),
    syntax = new Compartment(),
    syntaxColors = new Compartment(),
    indentation = new Compartment(),
    phrases = new Compartment(),
    wrapping = new Compartment();
  const filesEnabled = $derived(allows(file.node, 'file_manager'));
  const readonly = $derived(!filesEnabled || (document?.readonly ?? true));
  $effect(() => {
    if (!filesEnabled) {
      clearTimeout(autoSaveTimer);
      saves.cancel();
      controller?.abort();
    }
    view?.dispatch({ effects: input.reconfigure(inputMode(readonly)) });
  });
  const unavailable = $derived(!!blocked || !!loadError);
  const saves = coalesce(200, saveDocument);
  export function status() {
    const loaded = !!document && !file.loading && !unavailable;
    const editable = loaded && !readonly;
    return {
      encoding,
      bom,
      separator,
      line,
      loaded,
      readonly: unavailable || readonly,
      canEdit: editable,
      canWrap: !hasLongLines,
      canSaveAs:
        editable && file.node.online && !file.nodeMissing && !file.saving,
      canSave:
        editable && file.node.online && !file.missing && !file.nodeMissing,
      canReload:
        filesEnabled && !file.loading && !file.saving && file.node.online,
    };
  }
  export function search() {
    if (view && !file.loading && !unavailable) openSearchPanel(view);
  }
  export function clearBOM() {
    bom = false;
    changed();
  }
  export function saveEncoding(next: 'utf-8' | 'gbk') {
    encoding = next;
    if (next === 'gbk') bom = false;
    changed();
    return save();
  }
  export function setNewline(next: string) {
    view?.dispatch({
      effects: chooseNewline.of(
        next === 'CRLF' ? '\r\n' : next === 'CR' ? '\r' : '\n',
      ),
    });
  }
  export function closeSearch() {
    if (!view || !closeSearchPanel(view)) return false;
    view.focus();
    return true;
  }
  function changed() {
    if (!document || !view) return;
    file.dirty =
      !sameEditorContent(view.state, savedState) ||
      encoding !== document.encoding ||
      bom !== document.bom;
    separator = newlineLabel(view.state);
  }
  function editorTheme() {
    const isDark = dark();
    const { foreground } = editorColors(browserSettings.editor.palette, isDark);
    return EditorView.theme(
      {
        '&': {
          height: '100%',
          fontSize: fontSize + 'px',
          backgroundColor: 'var(--surface)',
          color: foreground ?? 'var(--text)',
        },
        '.cm-scroller': {
          fontFamily: browserSettings.editor.font,
          overflow: 'auto',
        },
        '.cm-content, .cm-gutters': {
          lineHeight: String(browserSettings.editor.line_height),
        },
        '.cm-lineNumbers': {
          display: showLineNumbers ? 'flex !important' : 'none !important',
        },
        '.cm-gutters': {
          backgroundColor: 'var(--bg)',
          color: 'var(--muted)',
          borderRight: '1px solid var(--border)',
        },
        '.cm-activeLine, .cm-activeLineGutter': {
          backgroundColor: 'color-mix(in srgb, var(--accent) 7%, transparent)',
        },
        '.cm-cursor, .cm-dropCursor': { borderLeftColor: 'var(--text)' },
        '.cm-selectionBackground, &.cm-focused .cm-selectionBackground': {
          backgroundColor: 'color-mix(in srgb, var(--accent) 20%, transparent)',
        },
        '.cm-panels': { backgroundColor: 'var(--bg)', color: 'var(--text)' },
      },
      { dark: isDark },
    );
  }
  function highlighting() {
    const colors = editorColors(browserSettings.editor.palette, dark());
    return syntaxHighlighting(
      HighlightStyle.define(editorSyntaxStyles(colors)),
    );
  }
  function indentationSettings() {
    const { tab_width: tabWidth, indentation } = browserSettings.editor;
    return [
      EditorState.tabSize.of(tabWidth),
      indentUnit.of(indentation === 'tabs' ? '\t' : ' '.repeat(tabWidth)),
    ];
  }
  function editorPhrases() {
    return EditorState.phrases.of(
      language() === 'zh'
        ? {
            Find: '查找',
            Replace: '替换',
            next: '下一个',
            previous: '上一个',
            all: '全部',
            'match case': '区分大小写',
            regexp: '正则表达式',
            'by word': '全字匹配',
            replace: '替换',
            'replace all': '全部替换',
            close: '关闭',
            'Go to line': '跳转到行',
            go: '跳转',
            'current match': '当前匹配',
            'on line': '位于行',
          }
        : {},
    );
  }
  function inputMode(locked: boolean) {
    return [EditorState.readOnly.of(locked), EditorView.editable.of(!locked)];
  }
  async function load(
    requested = file.forceText ? encoding : 'auto',
    forced = !!file.forceText,
  ) {
    if (!filesEnabled) return;
    saves.cancel();
    controller?.abort();
    const request = new AbortController();
    controller = request;
    file.loading = true;
    loadError = '';
    blocked = undefined;
    view?.dispatch({ effects: input.reconfigure(inputMode(true)) });
    error = '';
    conflict = false;
    previewVisible = false;
    const parts: string[] = [];
    const previewEncoding = requested === 'gbk' ? 'gbk' : 'utf-8';
    const decoder = new TextDecoder(forced ? previewEncoding : 'utf-8', {
      fatal: !forced,
    });
    let preview: EditorView | undefined;
    let waiting = '';
    let frame = 0;
    let previewLines = browserSettings.editor.preview_lines;
    function paint() {
      frame = 0;
      if (disposed || request.signal.aborted || !waiting) return;
      // Keep a trailing CR until its possible LF arrives. Very long lines
      // render incrementally with wrapping off.
      const last = waiting.length - (waiting.endsWith('\r') ? 1 : 0);
      let end =
        Math.max(
          waiting.lastIndexOf('\n', last - 1),
          waiting.lastIndexOf('\r', last - 1),
        ) + 1;
      if (end === 0 && last >= 10_000) end = last;
      if (!end || !last) return;
      {
        for (const newline of waiting.slice(0, end).matchAll(/\r\n|\r|\n/g)) {
          if (--previewLines === 0) {
            end = newline.index;
            break;
          }
        }
      }
      const insert = waiting.slice(0, end);
      waiting = previewLines ? waiting.slice(end) : '';
      if (!preview) {
        preview = new EditorView({
          parent: previewHost,
          extensions: [
            inputMode(true),
            editorTheme(),
            EditorView.contentAttributes.of({ 'aria-label': file.entry.name }),
          ],
        });
      }
      preview.dispatch({ changes: { from: preview.state.doc.length, insert } });
      previewVisible = true;
    }
    try {
      const reply = await exchangeFile(
        file.node.id,
        forced
          ? { op: 'text.preview', path: file.entry.path }
          : {
              op: 'text.read',
              path: file.entry.path,
              text: { encoding: requested },
            },
        {
          owner: await workspace.session(),
          signal: request.signal,
          onChunk(bytes) {
            if (disposed || request.signal.aborted) return;
            const part = decoder.decode(bytes, { stream: true });
            parts.push(part);
            if (!previewLines) return;
            waiting += part;
            if (!preview) paint();
            else if (!frame) frame = requestAnimationFrame(paint);
          },
        },
      );
      const tail = decoder.decode();
      if (tail) parts.push(tail);
      const next: TextMeta | undefined = forced
        ? {
            path: file.entry.path,
            size: reply.size ?? 0,
            encoding: previewEncoding,
            bom: false,
            version: '',
            readonly: true,
            download_only: false,
          }
        : reply.text;
      if (
        !next ||
        (!forced &&
          !next.download_only &&
          (next.encoding === 'auto' || !next.version))
      )
        throw new Error('Incomplete file text response');
      if (disposed || request.signal.aborted) return;
      file.entry.size = next.size;
      if (next.download_only) {
        blocked = 'size';
        return;
      }
      document = next;
      file.forceText = forced;
      previewBytes = forced && reply.length < next.size ? reply.length : 0;
      file.missing = false;
      encoding = next.encoding === 'gbk' ? 'gbk' : 'utf-8';
      bom = next.bom;
      file.dirty = false;
      const source = editorDocument(parts.join(''));
      hasLongLines = source.hasLongLines;
      const state = EditorState.create({
        doc: source.doc,
        extensions: [
          basicSetup,
          wrapping.of(
            wrapLines && !hasLongLines ? EditorView.lineWrapping : [],
          ),
          source.extensions,
          theme.of(editorTheme()),
          syntax.of([]),
          syntaxColors.of(highlighting()),
          indentation.of(indentationSettings()),
          phrases.of(editorPhrases()),
          input.of(inputMode(true)),
          EditorView.contentAttributes.of({
            'aria-label': file.entry.name,
            tabindex: '0',
          }),
          keymap.of([indentWithTab]),
          EditorView.updateListener.of((update) => {
            if (update.selectionSet || update.docChanged)
              line = update.state.doc.lineAt(
                update.state.selection.main.head,
              ).number;
            if (
              update.docChanged ||
              update.startState.field(newlineState) !==
                update.state.field(newlineState)
            ) {
              changed();
              if (browserSettings.editor.auto_save) {
                clearTimeout(autoSaveTimer);
                autoSaveTimer = setTimeout(() => {
                  if (
                    browserSettings.editor.auto_save &&
                    file.dirty &&
                    !file.externalChanged &&
                    !conflict
                  )
                    void save();
                }, 1000);
              }
            }
          }),
        ],
      });
      savedState = state;
      view?.destroy();
      const created = new EditorView({ state, parent: host });
      view = created;
      separator = newlineLabel(state);
      line = 1;
      const language = LanguageDescription.matchFilename(
        languages,
        file.entry.name,
      );
      if (!forced && language && !source.hasLongLines)
        void language
          .load()
          .then((support) => {
            if (!disposed && view === created)
              view.dispatch({ effects: syntax.reconfigure(support) });
          })
          .catch((failure) => {
            if (!disposed && view === created)
              error = (failure as Error).message;
          });
    } catch (failure) {
      if (!request.signal.aborted) {
        if (failure instanceof FileError && failure.code === 'invalid_text')
          blocked = 'encoding';
        else loadError = (failure as Error).message;
      }
    } finally {
      if (frame) cancelAnimationFrame(frame);
      preview?.destroy();
      if (controller === request) {
        previewVisible = false;
        file.loading = false;
        if (!disposed)
          view?.dispatch({ effects: input.reconfigure(inputMode(readonly)) });
      }
    }
  }
  export function reload(requested?: 'utf-8' | 'gbk', forced?: boolean) {
    if (file.dirty)
      onrequestconfirm({
        title: 'reloadFile',
        description: 'confirmDiscardEdits',
        confirmLabel: 'reloadFile',
        detail: file.node.name + ' · ' + file.entry.path,
        action: () => load(requested, forced),
      });
    else void load(requested, forced);
  }
  export function save(overwrite = false) {
    clearTimeout(autoSaveTimer);
    return saves.request(overwrite, overwrite);
  }
  export function prepareSaveAs() {
    clearTimeout(autoSaveTimer);
    saves.cancel();
  }
  export function saveAs(path: string) {
    prepareSaveAs();
    if (file.saving) return Promise.resolve(false);
    return saveDocument(false, path);
  }
  async function saveDocument(overwrite: boolean, destination?: string) {
    if (
      !document ||
      !view ||
      readonly ||
      !file.node.online ||
      (!destination && file.missing) ||
      file.nodeMissing ||
      file.loading ||
      unavailable
    )
      return false;
    if (!destination && !file.dirty && !overwrite) return true;
    const savingState = view.state,
      text = editorContent(savingState),
      selectedEncoding = encoding,
      selectedBOM = bom;
    // Reject unpaired UTF-16 surrogates before TextEncoder replaces them on the wire.
    if (
      /[\uD800-\uDFFF]/u.test(
        text.replace(/[\uD800-\uDBFF][\uDC00-\uDFFF]/g, ''),
      )
    ) {
      if (destination) throw new Error(t('invalidUnicode'));
      error = t('invalidUnicode');
      onerror(t('fileSaveFailed').replace('{name}', () => file.entry.name));
      return false;
    }
    controller?.abort();
    const request = new AbortController();
    controller = request;
    file.saving = true;
    error = '';
    try {
      const data = new TextEncoder().encode(text);
      const reply = await exchangeFile(
        file.node.id,
        {
          op: destination ? 'text.create' : 'text.save',
          path: destination ?? file.entry.path,
          length: data.byteLength,
          text: {
            encoding: selectedEncoding,
            bom: selectedBOM,
            version: destination ? undefined : document.version,
            overwrite,
          },
        },
        {
          owner: await workspace.session(),
          signal: request.signal,
          input: data,
        },
      );
      const saved = reply.text;
      if (!saved?.version) throw new Error('Incomplete file save response');
      if (disposed || request.signal.aborted) return false;
      savedState = savingState;
      document = saved;
      file.missing = false;
      if (destination) {
        const name = saved.path
          .split(file.node.info.os === 'windows' ? /[\\/]/ : '/')
          .at(-1)!;
        file.entry = { name, path: saved.path, type: 'file', size: saved.size };
        file.link = undefined;
        file.externalChanged = false;
      }
      file.entry.size = saved.size;
      conflict = false;
      changed();
      return true;
    } catch (failure) {
      if (destination) throw failure;
      if (!request.signal.aborted) {
        error = (failure as Error).message;
        conflict =
          failure instanceof FileError && failure.code === 'version_conflict';
        onerror(t('fileSaveFailed').replace('{name}', () => file.entry.name));
      }
      return false;
    } finally {
      file.saving = false;
    }
  }
  function overwrite() {
    onrequestconfirm({
      title: 'overwriteFile',
      description: 'confirmOverwriteFile',
      confirmLabel: 'overwrite',
      detail: file.node.name + ' · ' + file.entry.path,
      danger: true,
      action: () => save(true),
    });
  }
  $effect(() => {
    language();
    view?.dispatch({ effects: phrases.reconfigure(editorPhrases()) });
  });
  $effect(() => {
    const appearance = editorTheme();
    view?.dispatch({ effects: theme.reconfigure(appearance) });
  });
  $effect(() => {
    const colors = highlighting(),
      indent = indentationSettings();
    view?.dispatch({
      effects: [
        syntaxColors.reconfigure(colors),
        indentation.reconfigure(indent),
      ],
    });
  });
  $effect(() => {
    const extension = wrapLines && !hasLongLines ? EditorView.lineWrapping : [];
    view?.dispatch({ effects: wrapping.reconfigure(extension) });
  });
  $effect(() => {
    if (active && !file.loading) view?.requestMeasure();
  });
  $effect(() => {
    if (
      !file.externalChanged ||
      !file.node.online ||
      file.dirty ||
      file.saving ||
      file.loading ||
      file.missing
    )
      return;
    file.externalChanged = false;
    untrack(() => void load());
  });
  onMount(() => {
    void load();
    return () => {
      disposed = true;
      clearTimeout(autoSaveTimer);
      saves.cancel();
      controller?.abort();
      view?.destroy();
    };
  });
</script>

<div class="text-editor">
  <div class="editor-notices">
    {#if error}<EditorNotice message={error} tone="error">
        {#if conflict}<button class="quiet-button" onclick={() => reload()}>
            {t('reloadFile')}
          </button><button
            class="quiet-button danger"
            disabled={!file.node.online || file.saving || file.loading}
            onclick={overwrite}
          >
            {#if file.saving}<PendingLabel />{:else}{t('overwriteFile')}{/if}
          </button>{/if}
      </EditorNotice>{/if}
    {#if file.externalChanged && file.dirty && !conflict}<EditorNotice
        message={t('editorExternalChange')}
        tone="warning"
      />{/if}
    {#if file.missing || file.nodeMissing}<EditorNotice
        message={t('editorFileMissing')}
        tone="warning"
      />{/if}
    {#if !filesEnabled}<EditorNotice
        message={t('fileManagerDisabled')}
        tone="warning"
      />{:else if !file.node.online}<EditorNotice
        message={t('editorOffline')}
        tone="warning"
      />{/if}
    {#if hasLongLines && !file.loading && !unavailable}
      <EditorNotice message={t('longLineDisplay')} />
    {/if}
    {#if readonly && document && !unavailable}
      {#if file.forceText}
        <EditorNotice
          message={previewBytes
            ? t('forcedTextPreviewPartial').replace(
                '{size}',
                bytes(previewBytes),
              )
            : t('forcedTextPreview')}
        />
      {:else}<EditorNotice message={t('textReadOnly')} />{/if}
    {/if}
  </div>
  {#if blocked}
    <FileOpenFallback
      tooLarge={blocked === 'size'}
      disabled={!file.node.online || !!file.missing || !!file.nodeMissing}
      onopen={() => reload('utf-8', true)}
      {ondownload}
    />
  {:else if loadError}
    <FileLoadFeedback
      error={loadError}
      onretry={() => reload()}
      disabled={!file.node.online}
    />
  {/if}
  <div
    class="editor-host"
    bind:this={previewHost}
    hidden={!file.loading || !previewVisible || unavailable}
  ></div>
  <div
    class="editor-host"
    bind:this={host}
    hidden={file.loading || unavailable}
  ></div>
</div>
