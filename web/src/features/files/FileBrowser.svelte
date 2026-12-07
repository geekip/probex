<script lang="ts">
  import { onDestroy, tick, untrack } from 'svelte';
  import { SvelteMap } from 'svelte/reactivity';
  import { ContextMenu, DropdownMenu } from 'bits-ui';
  import {
    ChevronLeft,
    ChevronRight,
    RotateCw,
    ListChecks,
    Check,
    CircleAlert,
    TriangleAlert,
    FolderOpen,
  } from '@lucide/svelte';
  import copyText from 'clipboard-copy';
  import type { Node } from '@/features/nodes/types';
  import {
    FileError,
    directoryTarget,
    parentPath,
    pathWithin,
    remoteJoin,
    type FileEntry,
    type FileLink,
  } from '@/features/files/api';
  import type { Transfers } from '@/features/transfers/store.svelte';
  import type { Confirmation } from '@/shared/components/ConfirmDialog.svelte';
  import SearchPopover from '@/shared/components/SearchPopover.svelte';
  import PendingLabel from '@/shared/components/PendingLabel.svelte';
  import FileNameDialog from '@/features/files/FileNameDialog.svelte';
  import FileLinkDialog from './FileLinkDialog.svelte';
  import FilePermissionsDialog from './FilePermissionsDialog.svelte';
  import UploadPicker from './UploadPicker.svelte';
  import UploadConflictDialog from './UploadConflictDialog.svelte';
  import {
    checkUpload,
    createUploadDirectories,
    type UploadPlan,
    type UploadSelection,
  } from './upload-preflight';
  import FileList from './FileList.svelte';
  import { compareFileEntries, isDirectory } from './entry-sort';
  import { listDirectory, fileBatch, fileMetadata } from './directory';
  import { selectRows } from './selection';
  import FileActions from './FileActions.svelte';
  import { clipboard, copyNodeEntries } from './clipboard.svelte';
  import { droppedFiles } from '@/features/transfers/picker';
  import { t } from '@/shared/settings.svelte';
  import EditorEmptyState from './editor/EditorEmptyState.svelte';
  import { useNotice } from '@/shared/notice';
  import { useWorkspace } from '@/shared/workspace.svelte';
  import type { FileChange } from '@/shared/updates';
  import { fileColumns, type BrowserSettings } from '@/app/settings/model';
  import {
    browserSettings,
    saveSettings,
  } from '@/app/settings/preferences.svelte';
  import {
    defaultShortcut,
    keystroke,
    shortcut,
    shortcutLabel,
    shortcutsFor,
    type Actions,
  } from '@/app/settings/shortcuts';
  let {
    node,
    active,
    manager,
    onerror,
    onrequestconfirm,
    onrefreshnode,
    onopen,
  }: {
    node: Node;
    active: boolean;
    manager: Transfers;
    onerror: (message: string) => void;
    onrequestconfirm: (request: Confirmation) => void;
    onrefreshnode: () => Promise<void>;
    onopen: (entry: FileEntry) => void;
  } = $props();
  const workspace = useWorkspace();
  const notify = useNotice();
  const windows = $derived(node.info.os === 'windows');
  let scrollTop = $state(0),
    viewport = $state(0),
    statusHeight = $state(0);
  let scroller: HTMLDivElement;
  let path = $state(''),
    address = $state(''),
    entries = $state.raw<FileEntry[]>([]);
  let history = $state<string[]>([]),
    index = $state(-1),
    selection = $state<string[]>([]),
    anchor = $state('');
  const view = $derived(browserSettings.files);
  const {
    hidden,
    columns,
    sort,
    order,
    row_height: rowHeight,
  } = $derived(view);
  let query = $state('');
  let fileSearch: SearchPopover;
  let operating = $state(false),
    reconnecting = $state(false),
    busy = $state(false),
    loadFailure = $state<
      | { kind: 'offline' | 'connection' }
      | { kind: 'directory'; message: string }
    >(),
    contextEntry = $state<FileEntry | null>(null);
  const changedRows = new SvelteMap<string, boolean>();
  let updating = $state(false);
  let invalid = $state(false);
  let redirect = $state<string>();
  let patchTimer: ReturnType<typeof setTimeout> | undefined;
  let patchController: AbortController | undefined;
  let dialog = $state<{
    kind: 'rename' | 'newFile' | 'newDirectory';
    target: string;
    entry?: FileEntry;
  } | null>(null);
  let linkDialog = $state<{ source?: string; directory: string } | null>(null);
  let permissionEntry = $state.raw<FileEntry | null>(null);
  let controller: AbortController | undefined;
  let opened = false;
  let pendingDirectoryLink = '';
  let uploadPicker: UploadPicker;
  let operationController: AbortController | undefined;
  let uploadPlan = $state.raw<UploadPlan | null>(null);
  onDestroy(() => {
    operationController?.abort();
    patchController?.abort();
    clearTimeout(patchTimer);
  });
  const searchText = $derived(query.toLowerCase());
  const matches = $derived(
    entries.filter(
      (entry) =>
        (hidden || !entry.hidden) &&
        entry.name.toLowerCase().includes(searchText),
    ),
  );
  const visibleEntries = $derived(
    [...matches].sort((a, b) =>
      compareFileEntries(a, b, sort, order, view.directories_first),
    ),
  );
  const visibleDirectories = $derived(
    matches.reduce((count, entry) => count + Number(isDirectory(entry)), 0),
  );
  const visibleFiles = $derived(matches.length - visibleDirectories);
  const selectedPaths = $derived(new Set(selection));
  const selected = $derived(
    selectedPaths.size
      ? visibleEntries.filter((entry) => selectedPaths.has(entry.path))
      : [],
  );
  const contextItems = $derived(
    contextEntry
      ? selectedPaths.has(contextEntry.path)
        ? selected
        : [contextEntry]
      : selected,
  );
  const target = $derived(
    directoryTarget(contextEntry)
      ? contextEntry!
      : { name: '', path, type: 'directory' as const },
  );
  const status = $derived.by(() => {
    if (!workspace.owner || (node.online && loadFailure?.kind === 'connection'))
      return {
        icon: CircleAlert,
        tone: 'error',
        message: t('fileServiceFailed'),
        action: 'reconnect',
      } as const;
    if (!node.online || loadFailure?.kind === 'offline')
      return {
        icon: TriangleAlert,
        tone: 'warning',
        message: t('nodeOffline'),
        action: 'refreshNodeStatus',
      } as const;
    if (loadFailure?.kind === 'directory')
      return {
        icon: CircleAlert,
        tone: 'error',
        message: t('directoryLoadFailed') + ' · ' + loadFailure.message,
        action: 'retryLoad',
      } as const;
    if (index >= 0 && !busy && !visibleEntries.length)
      return { icon: FolderOpen, message: t('emptyDirectory') } as const;
  });

  const statusOffset = $derived(status ? statusHeight : 0);

  async function load(
    destination: string,
    mode: 'push' | 'refresh' | 'history' = 'push',
    nextIndex = index,
    resolveLink = false,
  ) {
    if (!node.online || !workspace.owner) return;
    controller?.abort();
    patchController?.abort();
    const request = new AbortController();
    controller = request;
    busy = true;
    loadFailure = undefined;
    const initial = index < 0 && !destination;
    const keepRows = mode === 'refresh' && entries.length > 0;
    if (resolveLink) pendingDirectoryLink = destination;
    else if (destination !== path) pendingDirectoryLink = '';
    const resolving = !!destination && destination === pendingDirectoryLink;
    if (mode === 'push' || mode === 'history') {
      if (destination !== path) {
        if (scroller) scroller.scrollTop = 0;
        entries = [];
        selection = [];
        contextEntry = null;
        anchor = '';
      }
      path = address = destination;
      if (mode === 'history') index = nextIndex;
      else if (!initial && history[index] !== destination) {
        history = [...history.slice(0, index + 1), destination];
        index = history.length - 1;
      }
    }
    const arrived: FileEntry[] = [];
    let pendingUpdate: ReturnType<typeof setTimeout> | undefined;
    try {
      const owner = await workspace.session();
      request.signal.throwIfAborted();
      await listDirectory(
        node.id,
        destination,
        initial,
        resolving,
        {
          owner,
          signal: request.signal,
          onStart(meta) {
            if (request.signal.aborted) return;
            pendingDirectoryLink = '';
            path = meta.path ?? '';
            if (address === destination) address = path;
            if (index < 0) index = 0;
            history[index] = path;
            if (!keepRows) {
              entries = [];
              anchor = '';
            }
          },
        },
        (chunk) => {
          if (request.signal.aborted) return;
          arrived.push(...chunk);
          if (!keepRows && pendingUpdate === undefined)
            pendingUpdate = setTimeout(
              () => {
                pendingUpdate = undefined;
                if (!request.signal.aborted) entries = arrived.slice();
              },
              entries.length ? 75 : 0,
            );
        },
      );
      if (request.signal.aborted) return;
      await applyRows(arrived, request.signal, keepRows);
    } catch (failure) {
      if (!request.signal.aborted) {
        const code = failure instanceof FileError ? failure.code : undefined;
        loadFailure =
          code === 'node_offline'
            ? { kind: 'offline' }
            : !workspace.owner || code === 'node_unavailable'
              ? { kind: 'connection' }
              : { kind: 'directory', message: (failure as Error).message };
      }
    } finally {
      clearTimeout(pendingUpdate);
      if (controller === request) busy = false;
    }
  }
  function select(
    entry: FileEntry,
    event: Pick<MouseEvent, 'shiftKey' | 'metaKey' | 'ctrlKey'>,
  ) {
    scroller.querySelector('table')?.focus({ preventScroll: true });
    if (event.shiftKey && anchor) {
      const a = visibleEntries.findIndex((e) => e.path === anchor),
        b = visibleEntries.indexOf(entry);
      if (a < 0) {
        selection = [entry.path];
        anchor = entry.path;
        return;
      }
      selection = visibleEntries
        .slice(Math.min(a, b), Math.max(a, b) + 1)
        .map((e) => e.path);
    } else if (event.metaKey || event.ctrlKey) {
      selection = selection.includes(entry.path)
        ? selection.filter((path) => path !== entry.path)
        : [...selection, entry.path];
      anchor = entry.path;
    } else {
      selection = [entry.path];
      anchor = entry.path;
    }
  }
  async function resolveEntry(entry: FileEntry) {
    return entry.type === 'directory'
      ? entry
      : fileMetadata<FileEntry>(
          node.id,
          { op: 'resolve', path: entry.path },
          await workspace.session(),
        );
  }
  async function resolveDirectory(entry: FileEntry) {
    const resolved = await resolveEntry(entry);
    if (resolved.type !== 'directory') throw new Error(t('notDirectory'));
    return resolved.path;
  }
  function open(entry: FileEntry) {
    if (entry.type === 'directory' || entry.link_target_type === 'directory') {
      void load(entry.path, 'push', index, entry.type !== 'directory');
    } else onopen(entry);
  }
  function context(event: MouseEvent) {
    const row = (event.target as Element).closest<HTMLElement>(
      '[data-file-path]:not([data-parent])',
    );
    contextEntry = row
      ? entries.find((e) => e.path === row.dataset.filePath) || {
          path: row.dataset.filePath!,
          name: row.dataset.fileName!,
          type: 'directory',
        }
      : null;
    if (!contextEntry) selection = [];
    if (contextEntry && !selection.includes(contextEntry.path))
      selection = entries.some((e) => e.path === contextEntry!.path)
        ? [contextEntry.path]
        : [];
  }
  function openLinkDialog(source?: string) {
    linkDialog = {
      source,
      directory: source ? parentPath(source, windows) : path,
    };
  }
  async function loadLink(source: string, signal: AbortSignal) {
    const link = await fileMetadata<FileLink>(
      node.id,
      { op: 'link.get', path: source },
      await workspace.session(),
      signal,
    );
    if (!signal.aborted && link.hard)
      entries = entries.map((entry) =>
        entry.path === source && !entry.link_kind
          ? { ...entry, link_kind: 'hard' }
          : entry,
      );
    return link;
  }
  async function saveLink(
    name: string,
    target: string,
    hard: boolean,
    link: FileLink | null,
  ) {
    if (
      link?.kind === 'shortcut' &&
      !hard &&
      !name.toLowerCase().endsWith('.lnk')
    )
      name += '.lnk';
    const destination = remoteJoin(linkDialog!.directory, name, windows);
    await fileMetadata(
      node.id,
      {
        op: link ? 'link.edit' : 'link.create',
        path: link?.path || destination,
        destination,
        target,
        hard,
      },
      await workspace.session(),
    );
  }
  function refresh() {
    void load(path, 'refresh');
  }
  async function applyRows(
    rows: FileEntry[],
    signal: AbortSignal,
    preserve = true,
    moved = new Set<string>(),
  ) {
    const top = scroller?.scrollTop ?? 0;
    const start = Math.floor((top - statusOffset) / rowHeight) - 1;
    const first = visibleEntries[start];
    entries = rows;
    if (selection.length || contextEntry) {
      const byPath = new Map(rows.map((entry) => [entry.path, entry]));
      selection = selection.filter((entry) => byPath.has(entry));
      if (contextEntry) contextEntry = byPath.get(contextEntry.path) ?? null;
    }
    if (!preserve || !top || !first || moved.has(first.path)) return;
    const next = visibleEntries.findIndex((entry) => entry.path === first.path);
    if (next < 0) return;
    await tick();
    if (!signal.aborted && scroller) {
      scroller.scrollTop = top + (next - start) * rowHeight;
      scrollTop = scroller.scrollTop;
    }
  }
  function queueChange(change: FileChange) {
    const directory = redirect ?? path;
    function mark(file: string, remove = false) {
      const parent = parentPath(file, windows);
      if (parent === directory) changedRows.set(file, remove);
      else if (parent && parentPath(parent, windows) === directory)
        changedRows.set(parent, false);
    }
    switch (change.kind) {
      case 'invalidate':
        invalid = true;
        break;
      case 'permissions':
        if (change.recursive && pathWithin(directory, change.path, windows))
          invalid = true;
        else mark(change.path);
        break;
      case 'rename':
        if (pathWithin(directory, change.path, windows)) {
          redirect = change.destination + directory.slice(change.path.length);
        } else {
          if (parentPath(change.destination, windows) === directory)
            selection = selection.map((file) =>
              file === change.path ? change.destination : file,
            );
          mark(change.path, true);
          mark(change.destination);
        }
        break;
      case 'remove':
        if (pathWithin(directory, change.path, windows))
          redirect = parentPath(change.path, windows);
        else mark(change.path, true);
        break;
      default:
        mark(change.path);
    }
  }
  async function applyChanges() {
    patchTimer = undefined;
    if (
      !active ||
      !node.online ||
      !workspace.owner ||
      reconnecting ||
      busy ||
      updating
    )
      return;
    if (redirect !== undefined) {
      const directory = redirect;
      redirect = undefined;
      invalid = false;
      changedRows.clear();
      await load(directory);
      return;
    }
    if (invalid) {
      invalid = false;
      changedRows.clear();
      await load(path, 'refresh');
      return;
    }
    const batch = [...changedRows].slice(0, 8);
    for (const [file] of batch) changedRows.delete(file);
    const directory = path;
    const changes = batch.filter(
      ([file]) => parentPath(file, windows) === directory,
    );
    if (!changes.length) return;
    const request = new AbortController();
    patchController = request;
    updating = true;
    try {
      const owner = await workspace.session();
      const results = await Promise.allSettled(
        changes.map(([file, remove]) =>
          remove
            ? null
            : fileMetadata<FileEntry>(
                node.id,
                { op: 'stat', path: file },
                owner,
                request.signal,
              ),
        ),
      );
      if (request.signal.aborted || path !== directory) return;
      const rows = new Map(entries.map((entry) => [entry.path, entry]));
      results.forEach((result, index) => {
        const file = changes[index][0];
        if (result.status === 'fulfilled') {
          if (result.value) rows.set(file, result.value);
          else rows.delete(file);
        } else if (
          result.reason instanceof FileError &&
          result.reason.status === 404
        ) {
          rows.delete(file);
        } else onerror((result.reason as Error).message);
      });
      await applyRows(
        [...rows.values()],
        request.signal,
        true,
        new Set(changes.map(([file]) => file)),
      );
    } catch (failure) {
      if (!request.signal.aborted) onerror((failure as Error).message);
    } finally {
      patchController = undefined;
      updating = false;
    }
  }
  async function copyPaths(items: FileEntry[]) {
    try {
      await copyText(
        (items.length ? items.map((e) => e.path) : [path]).join('\n'),
      );
      notify(t('copied'), 'success');
    } catch {
      onerror(t('copyFailed'));
    }
  }
  function removeFiles(items: FileEntry[]) {
    if (!items.length) return;
    onrequestconfirm({
      title: 'deleteFiles',
      description: 'confirmDeleteFiles',
      confirmLabel: 'deleteFiles',
      detail: items.map((e) => e.path).join('\n'),
      danger: true,
      action: async () => {
        const results = await fileBatch(
          node.id,
          'remove',
          items.map((entry) => ({
            path: entry.path,
            recursive: entry.type === 'directory',
          })),
          await workspace.session(),
        );
        const failures = results
          .filter((r) => r.failure)
          .map((r) => r.path + ': ' + r.failure!.error);
        if (failures.length) onerror(failures.join('\n'));
      },
    });
  }
  function download(items: FileEntry[]) {
    const regular = items.filter((e) => e.type === 'file'),
      unsupported = items.filter((e) => e.type !== 'file');
    if (unsupported.length)
      onrequestconfirm({
        title: 'download',
        description: 'directoryDownloadHint',
        confirmLabel: 'close',
        detail: unsupported.map((e) => e.path).join('\n'),
        action: () => {},
      });
    if (regular.length)
      void manager
        .download(node, regular)
        .catch((failure) => onerror(failure.message));
  }
  async function save(name: string) {
    const request = dialog!;
    const destination = remoteJoin(request.target, name, windows);
    const owner = await workspace.session();
    if (request.kind === 'rename') {
      await fileMetadata(
        node.id,
        { op: 'rename', path: request.entry!.path, destination },
        owner,
      );
    } else {
      await fileMetadata(
        node.id,
        {
          op: request.kind === 'newFile' ? 'create' : 'mkdir',
          path: destination,
        },
        owner,
      );
    }
  }
  function setClipboard(cut: boolean, items: FileEntry[]) {
    copyNodeEntries(node.id, node.name, cut, items);
  }
  function pasteNodes(target: FileEntry) {
    const source = { id: clipboard.nodeID, name: clipboard.nodeName };
    const items = [...clipboard.entries];
    if (source.id === node.id) return transfer(items, target, clipboard.cut);
    if (clipboard.cut) return;
    return fileOperation(async () => {
      const destination = await resolveDirectory(target);
      const supported = items.filter(
        (entry) =>
          (entry.type === 'file' || entry.type === 'directory') &&
          entry.link_kind !== 'shortcut',
      );
      if (supported.length !== items.length) {
        notify(t('crossNodeFilesOnly'), 'warning');
      }
      if (supported.length)
        await manager.copy(source, node, destination, supported);
    });
  }
  function promptLocalPaste(target: FileEntry) {
    return fileOperation(async () => {
      const destination = await resolveDirectory(target);
      if (destination !== path) await load(destination);
      if (path !== destination || loadFailure) return;
      await tick();
      scroller.querySelector('table')?.focus({ preventScroll: true });
      notify(
        t('localPasteHint').replace('{shortcut}', shortcutLabel('Mod+V')),
        'info',
      );
    });
  }
  function listPaste(event: ClipboardEvent) {
    const data = event.clipboardData;
    if (!data || !path || !active || !node.online || operating) return;
    const destination: FileEntry = { name: '', path, type: 'directory' };
    const items = [...data.items].filter((item) => item.kind === 'file');
    if (items.length || data.files.length) {
      event.preventDefault();
      upload(items, destination, [...data.files]);
    } else if (
      clipboard.entries.length &&
      data.getData('text/plain') === clipboard.marker
    ) {
      event.preventDefault();
      void pasteNodes(destination);
    } else if (
      data.types.includes('Files') ||
      data
        .getData('text/uri-list')
        .split(/\r?\n/)
        .some((uri) => uri.startsWith('file:'))
    ) {
      event.preventDefault();
      notify(t('localPasteUnavailable'), 'warning');
    }
  }
  async function transfer(items: FileEntry[], target: FileEntry, cut: boolean) {
    if (operating) return;
    operating = true;
    try {
      const destination = await resolveDirectory(target);
      const results = await fileBatch(
        node.id,
        cut ? 'rename' : 'copy',
        items.map((entry) => ({
          path: entry.path,
          destination: remoteJoin(destination, entry.name, windows),
        })),
        await workspace.session(),
        { keepBoth: !cut },
      );
      const failures = results
        .filter((r) => r.failure)
        .map((r) => r.path + ': ' + r.failure!.error);
      if (failures.length) onerror(failures.join('\n'));
    } catch (failure) {
      onerror((failure as Error).message);
    } finally {
      operating = false;
    }
  }
  function sorting(field: string) {
    changeView({
      sort: field,
      order: sort === field && order === 'asc' ? 'desc' : 'asc',
    });
  }
  function changeView(changes: Partial<BrowserSettings['files']>) {
    void saveSettings({ browser: { files: changes } }).catch((failure: Error) =>
      onerror(failure.message),
    );
  }
  function fileActions(items: FileEntry[], destination: FileEntry): Actions {
    const actions: Actions = { search_files: () => void fileSearch.search() };
    if (visibleEntries.length)
      actions.select_files = () => {
        selection =
          selected.length === visibleEntries.length
            ? []
            : visibleEntries.map((entry) => entry.path);
        anchor = selection.at(-1) || '';
      };
    if (!node.online || operating) return actions;
    if (!busy) actions.refreshFiles = refresh;
    if (path) {
      actions.parentDirectory = () => void load(parentPath(path, windows));
      actions.newFile = () => (dialog = { kind: 'newFile', target: path });
      actions.newDirectory = () =>
        (dialog = { kind: 'newDirectory', target: path });
      actions.createLink = () => openLinkDialog();
      actions.uploadFiles = () => uploadPicker.choose(path, 'files');
      actions.uploadFolder = () => uploadPicker.choose(path, 'folder');
    }
    if (path) {
      actions.pasteLocal = () => void promptLocalPaste(destination);
      if (
        clipboard.entries.length &&
        (!clipboard.cut || clipboard.nodeID === node.id)
      )
        actions.paste_files = () => void pasteNodes(destination);
    }
    if (items.length) {
      actions.cut_files = () => setClipboard(true, items);
      actions.copy_files = () => setClipboard(false, items);
      actions.copy_path = () => void copyPaths(items);
      actions.downloadFiles = () => download(items);
      actions.delete_files = () => removeFiles(items);
    }
    if (items.length === 1) {
      const entry = items[0];
      actions.open_file = () => open(entry);
      actions.renameFile = () =>
        (dialog = {
          kind: 'rename',
          target: parentPath(entry.path, windows),
          entry,
        });
      if (entry.link_kind || (windows && entry.type === 'file'))
        actions.editLink = () => openLinkDialog(entry.path);
      actions.managePermissions = () => (permissionEntry = entry);
    }
    return actions;
  }
  const fileShortcuts = shortcutsFor(
    'files',
    () => browserSettings.shortcuts,
    (event) => {
      const row = (event.target as Element).closest<HTMLTableRowElement>(
        'tr[data-file-path]',
      );
      const focused = row?.hasAttribute('data-parent')
        ? {
            name: '..',
            type: 'directory' as const,
            path: parentPath(path, windows),
          }
        : visibleEntries.find((entry) => entry.path === row?.dataset.filePath);
      const items =
        focused && !selectedPaths.has(focused.path) ? [focused] : selected;
      return fileActions(items, { name: '', type: 'directory', path });
    },
  );
  function listKeydown(event: KeyboardEvent) {
    // Let the browser deliver file handles in its native paste event.
    if (
      keystroke(event) === defaultShortcut('paste_files') &&
      shortcut(browserSettings.shortcuts, 'paste_files') ===
        defaultShortcut('paste_files')
    )
      return;
    if (
      !active ||
      (event.target as Element).closest('.file-sort, .file-status-row') ||
      fileShortcuts(event) ||
      event.defaultPrevented ||
      event.isComposing ||
      event.ctrlKey ||
      event.metaKey ||
      event.altKey
    )
      return;
    const step =
      event.key === 'ArrowDown' ? 1 : event.key === 'ArrowUp' ? -1 : 0;
    if (!step || !visibleEntries.length) return;
    event.preventDefault();
    const previous = visibleEntries.findIndex((entry) => entry.path === anchor);
    const next = Math.max(
      0,
      Math.min(visibleEntries.length - 1, previous + step),
    );
    select(visibleEntries[next], event);
    const header = scroller
      .querySelector('thead')!
      .getBoundingClientRect().height;
    const top = header + statusOffset + (next + 1) * rowHeight;
    if (top < scroller.scrollTop + header) scroller.scrollTop = top - header;
    else if (top + rowHeight > scroller.scrollTop + viewport)
      scroller.scrollTop = top + rowHeight - viewport;
  }
  async function fileOperation(action: (signal: AbortSignal) => Promise<void>) {
    if (operating) return;
    const request = new AbortController();
    operationController = request;
    operating = true;
    try {
      await action(request.signal);
    } catch (failure) {
      if (!request.signal.aborted) onerror((failure as Error).message);
      request.abort();
    } finally {
      operating = false;
      operationController = undefined;
    }
  }
  async function startUpload(
    plan: UploadPlan,
    replace: boolean,
    signal: AbortSignal,
  ) {
    const created = await createUploadDirectories(
      node.id,
      plan,
      windows,
      signal,
    );
    signal.throwIfAborted();
    const failed = created.filter((row) => row.failure);
    if (failed.length)
      notify(
        failed.map((row) => row.path + ': ' + row.failure!.error).join('\n'),
        'warning',
      );
    const failedParents = new Set(failed.map((row) => row.path));
    const files = plan.files.filter((file) => {
      if (!replace && file.overwrite) return false;
      let parent = file.relative;
      while (parent.includes('/')) {
        parent = parent.slice(0, parent.lastIndexOf('/'));
        if (failedParents.has(remoteJoin(plan.target, parent, windows)))
          return false;
      }
      return true;
    });
    if (files.length) await manager.enqueue(node, plan.target, files);
  }
  function prepareUpload(
    selection: () => UploadSelection | Promise<UploadSelection>,
  ) {
    if (uploadPlan) return;
    return fileOperation(async (signal) => {
      const picked = await selection();
      if (!picked.files.length && !picked.directories.length) return;
      if (!picked.target) throw new Error(t('chooseDirectory'));
      const plan = await checkUpload(
        node.id,
        picked,
        windows,
        await workspace.session(),
        signal,
      );
      signal.throwIfAborted();
      const policy = browserSettings.transfers.conflict;
      if (plan.conflicts.length && policy === 'ask') uploadPlan = plan;
      else await startUpload(plan, policy === 'replace', signal);
    });
  }
  function upload(
    items: DataTransferItem[],
    target: FileEntry,
    fileList: File[] = [],
  ) {
    return prepareUpload(async () => {
      const [selected, destination] = await Promise.all([
        droppedFiles(items, fileList),
        resolveDirectory(target),
      ]);
      return { ...selected, target: destination };
    });
  }
  async function reconnect() {
    if (reconnecting || busy) return;
    reconnecting = true;
    try {
      await workspace.connect();
      if (!node.online || loadFailure?.kind === 'offline')
        await onrefreshnode();
      if (node.online) {
        invalid = false;
        await load(path, 'refresh');
      }
    } catch {
      loadFailure = { kind: 'connection' };
    } finally {
      reconnecting = false;
    }
  }
  let subscribed = false;
  $effect(() =>
    workspace.subscribe({ topic: 'files' }, (event) => {
      if (event.type === 'subscribed') {
        if (subscribed) invalid = true;
        subscribed = true;
      } else if (event.node_id === node.id) {
        for (const change of event.changes ?? []) queueChange(change);
      }
    }),
  );
  $effect(() => {
    if (
      !active ||
      !node.online ||
      !workspace.owner ||
      reconnecting ||
      busy ||
      updating
    )
      return;
    if (redirect === undefined && !invalid && !changedRows.size) return;
    if (patchTimer === undefined)
      patchTimer = setTimeout(() => void applyChanges(), 60);
  });
  $effect(() => {
    if (!active) return;
    if (!node.online || !workspace.owner) {
      opened = false;
      return;
    }
    if (!opened) {
      opened = true;
      untrack(() => {
        if (!reconnecting && !invalid) void load(path, 'refresh');
      });
    }
    return () => {
      if (busy) opened = false;
      controller?.abort();
    };
  });
</script>

{#snippet statusContent()}
  {#if status}
    <EditorEmptyState
      icon={status.icon}
      message={status.message}
      role={status.tone === 'error' ? 'alert' : 'status'}
      tone={status.tone}
    >
      {#if status.action}
        <button
          class="quiet-button"
          disabled={busy || reconnecting}
          onclick={status.action === 'retryLoad' ? refresh : reconnect}
        >
          {#if reconnecting}<PendingLabel />{:else}{t(status.action)}{/if}
        </button>
      {/if}
    </EditorEmptyState>
  {/if}
{/snippet}

<div class="file-browser">
  <div class="file-navigation">
    <button
      class="icon-button"
      aria-label={t('backDirectory')}
      title={t('backDirectory')}
      disabled={index <= 0 || !node.online}
      onclick={() => load(history[index - 1], 'history', index - 1)}
    >
      <ChevronLeft size={15} aria-hidden="true" />
    </button><button
      class="icon-button"
      aria-label={t('forwardDirectory')}
      title={t('forwardDirectory')}
      disabled={index >= history.length - 1 || !node.online}
      onclick={() => load(history[index + 1], 'history', index + 1)}
    >
      <ChevronRight size={15} aria-hidden="true" />
    </button><button
      class="icon-button"
      aria-label={t('refresh')}
      title={t('refresh')}
      disabled={busy || !node.online}
      onclick={refresh}
    >
      <RotateCw size={15} />
    </button>
    <form
      onsubmit={(e) => {
        e.preventDefault();
        if (!node.online) return;
        void load(address);
      }}
    >
      <input
        aria-label={t('directoryAddress')}
        bind:value={address}
        placeholder={windows ? t('drives') : '/'}
        disabled={!node.online}
      />
    </form>
    <SearchPopover
      bind:this={fileSearch}
      label={t('searchFiles')}
      bind:value={query}
      onquery={() => {
        selection = [];
        anchor = '';
        contextEntry = null;
      }}
    />
    <DropdownMenu.Root>
      <DropdownMenu.Trigger
        class="icon-button"
        aria-label={t('fileOptions')}
        title={t('fileOptions')}
      >
        <ListChecks size={15} aria-hidden="true" />
      </DropdownMenu.Trigger><DropdownMenu.Portal>
        <DropdownMenu.Content class="menu" align="end" sideOffset={6}>
          <DropdownMenu.CheckboxItem
            class="menu-item"
            checked={hidden}
            onCheckedChange={(value) => changeView({ hidden: value })}
          >
            <span class="check-slot">
              {#if hidden}<Check size={14} />{/if}
            </span>{t('showHidden')}
          </DropdownMenu.CheckboxItem><DropdownMenu.Separator
            class="menu-separator"
          />
          {#each Object.entries(fileColumns) as [key, label]}<DropdownMenu.CheckboxItem
              class="menu-item"
              checked={columns.includes(key)}
              onCheckedChange={(value) =>
                changeView({
                  columns: value
                    ? [...columns, key]
                    : columns.filter((column) => column !== key),
                })}
            >
              <span class="check-slot">
                {#if columns.includes(key)}<Check size={14} />{/if}
              </span>{t(label)}
            </DropdownMenu.CheckboxItem>{/each}
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
  </div>

  <ContextMenu.Root>
    <ContextMenu.Trigger class="files-context" oncontextmenu={context}>
      <div
        class="file-list-scroll"
        bind:this={scroller}
        bind:clientHeight={viewport}
        onpaste={listPaste}
        onscroll={(event) => (scrollTop = event.currentTarget.scrollTop)}
        use:selectRows={{
          entries: visibleEntries,
          rowHeight,
          statusOffset,
          disabled: !node.online || operating,
          selection,
          onchange: (paths) => {
            selection = paths;
            anchor = paths.at(-1) || '';
          },
        }}
      >
        <FileList
          entries={visibleEntries}
          {viewport}
          {scrollTop}
          {rowHeight}
          status={status ? statusContent : undefined}
          bind:statusHeight
          {path}
          {windows}
          nodeID={node.id}
          {columns}
          selection={selectedPaths}
          {sort}
          {order}
          disabled={!node.online || operating}
          onselect={select}
          onkeydown={listKeydown}
          onopen={open}
          onsort={sorting}
          onmove={(items, destination) =>
            void transfer(items, destination, true)}
          onupload={upload}
        />
      </div>
    </ContextMenu.Trigger>
    <FileActions actions={fileActions(contextItems, target)} />
  </ContextMenu.Root>
  <footer class="file-counts">
    {t('totalEntries')}
    {visibleDirectories + visibleFiles} · {t('totalDirectories')}
    {visibleDirectories} · {t('totalFiles')}
    {visibleFiles}
    {#if busy}<span role="status">
        {t('directoryEntriesLoaded')}
        {entries.length}
      </span>{/if}
    {#if operating}<span class="file-operation-status" role="status">
        <PendingLabel />
      </span>{/if}
    {#if selected.length}<span>
        {t('selectedFiles')}
        {selected.length}
      </span>{/if}
  </footer>
</div>
<UploadPicker
  bind:this={uploadPicker}
  onselect={(target, files) =>
    void prepareUpload(() => ({ target, files, directories: [] }))}
/>
{#if uploadPlan}
  <UploadConflictDialog
    plan={uploadPlan}
    onclose={() => (uploadPlan = null)}
    onchoose={(replace) => {
      const plan = uploadPlan!;
      uploadPlan = null;
      void fileOperation((signal) => startUpload(plan, replace, signal));
    }}
  />
{/if}
{#if dialog}<FileNameDialog
    title={dialog.kind}
    initial={dialog.entry?.name || ''}
    target={dialog.target}
    {windows}
    onsave={save}
    onclose={() => (dialog = null)}
  />{/if}
{#if linkDialog}<FileLinkDialog
    source={linkDialog.source}
    directory={linkDialog.directory}
    {windows}
    onload={loadLink}
    onsave={saveLink}
    onclose={() => (linkDialog = null)}
  />{/if}
{#if permissionEntry}
  <FilePermissionsDialog
    {windows}
    entry={permissionEntry}
    node={node.id}
    session={workspace.session}
    onclose={() => (permissionEntry = null)}
  />
{/if}
