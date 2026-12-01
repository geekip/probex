<script lang="ts">
  import { rpc } from '@/shared/rpc';
  import { reconcileRows, updateFields } from '@/shared/update-fields';
  import {
    createWorkspaceConnection,
    provideWorkspace,
  } from '@/shared/workspace.svelte';
  import { onMount, untrack } from 'svelte';
  import {
    RotateCw,
    Search,
    Server,
    ArrowRight,
    LoaderCircle,
    KeyRound,
    Plus,
    Braces,
    FolderInput,
  } from '@lucide/svelte';
  import { api, ApiError, onUnauthorized } from '@/shared/api';
  import type { Node } from '@/features/nodes/types';
  import {
    preferences,
    dark,
    language,
    t,
    date,
  } from '@/shared/settings.svelte';
  import SettingsMenu from './SettingsMenu.svelte';
  import SecurityDialog from './settings/SecurityDialog.svelte';
  import { loadSettings } from './settings/preferences.svelte';
  import WorkspaceTabs from './WorkspaceTabs.svelte';
  import SearchPopover from '@/shared/components/SearchPopover.svelte';
  import ResizableColumns from './ResizableColumns.svelte';
  import Stats from '@/features/nodes/Stats.svelte';
  import NodePanel from '@/features/nodes/NodePanel.svelte';
  import TransferWindow from '@/features/transfers/TransferWindow.svelte';
  import { clipboard } from '@/features/files/clipboard.svelte';
  import FileWindow, {
    type OpenedFile,
  } from '@/features/files/editor/FileWindow.svelte';
  import { createTransfers } from '@/features/transfers/store.svelte';
  import { pathWithin, type FileEntry } from '@/features/files/api';
  import { fileMetadata } from '@/features/files/directory';
  import { fileKind } from '@/features/files/editor/file-kind';
  import Terminal from '@/features/terminal/TerminalWorkspace.svelte';
  import JoinDialog from '@/features/nodes/JoinDialog.svelte';
  import ConfirmDialog, {
    type Confirmation,
  } from '@/shared/components/ConfirmDialog.svelte';
  import NodeMenu from '@/features/nodes/NodeMenu.svelte';
  import RenameDialog from '@/features/nodes/RenameDialog.svelte';
  import NodeIcon from '@/features/nodes/NodeIcon.svelte';
  import Feedback from '@/shared/components/Feedback.svelte';
  import { formFields } from '@/shared/form-fields.svelte';
  import { provideNotice, type Tone } from '@/shared/notice';

  const workspace = provideWorkspace(createWorkspaceConnection());
  provideNotice(notify);
  const transfers = createTransfers(workspace, notify);
  const loginFields = formFields();
  const uploading = $derived(
    transfers.tasks.filter(
      (task) => task.state === 'running' || task.state === 'queued',
    ).length,
  );
  let openedFiles = $state<OpenedFile[]>([]),
    fileWindowVisible = $state(false),
    fileSequence = 0;
  let frontWindow = $state<'editor' | 'transfers'>('editor');
  let selectedFile = $state(0);
  function showFileWindow() {
    frontWindow = 'editor';
    fileWindowVisible = true;
  }
  function selectFile(id: number) {
    selectedFile = id;
    showFileWindow();
  }
  function toggleTransfers() {
    if (transfers.visible && frontWindow === 'transfers') {
      transfers.visible = false;
    } else {
      frontWindow = 'transfers';
      transfers.visible = true;
    }
  }
  $effect(() => {
    if (transfers.visible) frontWindow = 'transfers';
  });
  function fileWithin(file: OpenedFile, directory: string) {
    return pathWithin(
      file.entry.path,
      directory,
      file.node.info.os === 'windows',
    );
  }
  function openFile(node: Node, entry: FileEntry) {
    const normalize = (path: string) =>
      node.info.os === 'windows' ? path.toLowerCase() : path;
    const existing = openedFiles.find(
      (file) =>
        file.node.id === node.id &&
        (normalize(file.entry.path) === normalize(entry.path) ||
          (file.link && normalize(file.link.path) === normalize(entry.path))),
    );
    if (existing) {
      selectFile(existing.id);
      return;
    }
    const kind = fileKind(entry.name);
    const link = entry.type !== 'file' || entry.link_kind === 'shortcut';
    const file: OpenedFile = {
      id: ++fileSequence,
      node,
      entry: { ...entry },
      kind,
      link: link ? { path: entry.path, pending: true } : undefined,
      loading: link || kind !== 'download',
      dirty: false,
      saving: false,
    };
    openedFiles = [...openedFiles, file];
    selectFile(file.id);
    if (link) void resolveFile(openedFiles.at(-1)!);
  }
  async function resolveFile(file: OpenedFile) {
    const link = file.link!;
    file.loading = true;
    link.error = undefined;
    try {
      const entry = await fileMetadata<FileEntry>(
        file.node.id,
        { op: 'resolve', path: link.path },
        await workspace.session(),
      );
      if (!openedFiles.some((open) => open.id === file.id)) return;
      const existing = openedFiles.find(
        (open) =>
          open.id !== file.id &&
          open.node.id === file.node.id &&
          (file.node.info.os === 'windows'
            ? open.entry.path.toLowerCase() === entry.path.toLowerCase()
            : open.entry.path === entry.path),
      );
      if (existing) {
        if (selectedFile === file.id) selectedFile = existing.id;
        openedFiles = openedFiles.filter((open) => open.id !== file.id);
        return;
      }
      file.entry = entry;
      file.kind = fileKind(entry.name);
      link.pending = false;
      file.loading = file.kind !== 'download';
    } catch (failure) {
      link.error = (failure as Error).message;
      file.loading = false;
    }
  }
  function closeFileTabs(ids: number[]) {
    const index = openedFiles.findIndex((file) => file.id === selectedFile);
    openedFiles = openedFiles.filter((file) => !ids.includes(file.id));
    if (ids.includes(selectedFile))
      selectedFile =
        openedFiles[Math.min(index, openedFiles.length - 1)]?.id || 0;
  }
  function renamedFile(id: string, path: string, destination: string) {
    updateClipboard(id, path, destination);
    for (const file of openedFiles) {
      if (file.node.id !== id) continue;
      const windows = file.node.info.os === 'windows';
      if (fileWithin(file, path)) {
        file.entry.path = destination + file.entry.path.slice(path.length);
        file.entry.name = file.entry.path.split(windows ? '\\' : '/').at(-1)!;
      }
      if (file.link && pathWithin(file.link.path, path, windows))
        file.link.path = destination + file.link.path.slice(path.length);
    }
  }
  function removedFiles(id: string, paths: string[]) {
    for (const path of paths) updateClipboard(id, path);
    openedFiles = openedFiles.filter((file) => {
      if (file.node.id !== id || !paths.some((path) => fileWithin(file, path)))
        return true;
      if (file.dirty) {
        file.missing = true;
        return true;
      }
      return false;
    });
    if (!openedFiles.some((file) => file.id === selectedFile))
      selectedFile = openedFiles.at(-1)?.id ?? 0;
  }
  function updateClipboard(id: string, path: string, destination?: string) {
    if (clipboard.nodeID !== id) return;
    const windows = nodes.find((node) => node.id === id)?.info.os === 'windows';
    clipboard.entries = clipboard.entries.flatMap((entry) => {
      if (!pathWithin(entry.path, path, windows)) return [entry];
      if (!destination || clipboard.cut) return [];
      const moved = destination + entry.path.slice(path.length);
      return [
        {
          ...entry,
          path: moved,
          name: moved.split(windows ? '\\' : '/').at(-1)!,
        },
      ];
    });
  }
  $effect(() => {
    if (loggedIn) {
      const unsubscribe = workspace.subscribe({ topic: 'nodes' }, (event) => {
        void refresh(event.id);
      });
      let subscribed = false;
      const unsubscribeFiles = workspace.subscribe(
        { topic: 'files' },
        (event) => {
          if (event.type === 'subscribed') {
            if (subscribed)
              for (const file of openedFiles) file.externalChanged = true;
            subscribed = true;
            return;
          }
          const id = event.node_id;
          if (!id) return;
          for (const change of event.changes ?? []) {
            if (change.kind === 'permissions') continue;
            if (change.kind === 'rename')
              renamedFile(id, change.path, change.destination);
            else if (change.kind === 'remove') removedFiles(id, [change.path]);
            else if (change.kind !== 'content' || !event.self)
              for (const file of openedFiles)
                if (
                  file.node.id === id &&
                  (change.kind === 'invalidate' ||
                    fileWithin(file, change.path))
                ) {
                  if (change.kind === 'upsert' && file.missing)
                    file.missing = false;
                  file.externalChanged = true;
                }
          }
        },
      );
      const unsubscribeSettings = workspace.subscribe(
        { topic: 'settings' },
        () => {
          void loadSettings().catch((error: Error) => notify(error.message));
        },
      );
      untrack(() => {
        void workspace.connect().catch((error: Error) => notify(error.message));
      });
      return () => {
        unsubscribe();
        unsubscribeFiles();
        unsubscribeSettings();
        transfers.clear();
        workspace.close();
      };
    }
  });
  type Tab = { id: string; name: string };
  let loggedIn = $state(false);
  let checking = $state(true);
  let password = $state('');
  let loginChallenge = $state('');
  let signingIn = $state(false);
  let nodes = $state<Node[]>([]);
  let tabs = $state<Tab[]>([]);
  let active = $state('');
  let joining = $state(false);
  let joinNode = $state<Node | undefined>();
  let renaming = $state<Node | null>(null);
  let notice = $state<{ message: string; tone: Tone }>();
  let confirmation = $state<Confirmation | null>(null);
  let search = $state('');
  let sidebarWidth = $state(
    Number(localStorage.getItem('probex.sidebar-width')) || 260,
  );
  let infoWidth = $state(
    Number(localStorage.getItem('probex.info-width')) || 360,
  );
  let viewportWidth = $state(innerWidth);
  let terminals = new Map<string, Terminal>();
  let refreshing = false;
  let refreshAll = false;
  const pendingNodes = new Set<string>();
  let nodeRequests = new AbortController();
  let dismissTimer: ReturnType<typeof setTimeout>;
  const online = $derived(
    nodes.filter((node) => node.status === 'online').length,
  );
  const offline = $derived(
    nodes.filter((node) => node.status === 'offline').length,
  );
  const visible = $derived(
    nodes.filter((node) =>
      `${node.name} ${node.info.hostname} ${node.info.os} ${node.info.arch}`
        .toLowerCase()
        .includes(search.toLowerCase()),
    ),
  );
  function dismissNotice() {
    notice = undefined;
    clearTimeout(dismissTimer);
  }
  function notify(message: string, tone: Tone = 'error') {
    dismissNotice();
    notice = { message, tone };
    dismissTimer = setTimeout(dismissNotice, 5000);
  }
  function reset(keepEditor = false) {
    nodeRequests.abort();
    nodeRequests = new AbortController();
    pendingNodes.clear();
    refreshAll = false;
    refreshing = false;
    loggedIn = false;
    tabs = [];
    active = '';
    joining = false;
    joinNode = undefined;
    renaming = null;
    nodes = [];
    confirmation = null;
    search = '';
    clipboard.entries = [];
    if (!keepEditor) {
      openedFiles = [];
      selectedFile = 0;
      fileWindowVisible = false;
    }
    dismissNotice();
  }
  function addNode() {
    joinNode = undefined;
    joining = true;
  }
  function renameNode(node: Node) {
    renaming = node;
  }
  function regenerateNode(node: Node) {
    joinNode = node;
    joining = true;
  }
  function reviewNode(node: Node, action: 'approve' | 'reject') {
    requestConfirmation({
      title: action,
      description: action === 'approve' ? 'confirmApprove' : 'confirmReject',
      confirmLabel: action,
      detail: node.name,
      danger: action === 'reject',
      action: async () => {
        await rpc(`nodes.${action}`, { node: node.id });
        await refresh(node.id);
      },
    });
  }
  function removeNode(node: Node) {
    if (node.join_mode === 'local') return;
    requestConfirmation({
      title: 'delete',
      description: openedFiles.some(
        (file) => file.node.id === node.id && file.dirty,
      )
        ? 'confirmDeleteNodeEdits'
        : 'confirmDelete',
      confirmLabel: 'delete',
      detail: [
        node.name,
        ...openedFiles
          .filter((file) => file.node.id === node.id && file.dirty)
          .map((file) => file.entry.path),
      ].join('\n'),
      danger: true,
      action: async () => {
        await rpc('nodes.remove', { node: node.id });
        transfers.removeNode(node.id);
        openedFiles = openedFiles.filter((file) => file.node.id !== node.id);
        closeTab(node.id);
        await refresh(node.id);
      },
    });
  }
  function mergeNode(current: Node, next: Node) {
    const { info } = current;
    const { errors, ...data } = next.info;
    if (errors && info.errors) updateFields(info.errors, errors);
    updateFields(info, {
      ...data,
      errors: errors ? (info.errors ?? errors) : undefined,
    });
    updateFields(current, { ...next, info });
  }
  function sortNodes() {
    nodes.sort((a, b) => {
      if (a.id === '0' || b.id === '0')
        return Number(b.id === '0') - Number(a.id === '0');
      if (a.name !== b.name) return a.name < b.name ? -1 : 1;
      return a.id.length - b.id.length || a.id.localeCompare(b.id);
    });
  }
  function applyNode(next: Node) {
    const current = nodes.find((node) => node.id === next.id);
    if (!current) {
      nodes.push(next);
      return true;
    }
    const renamed = current.name !== next.name;
    mergeNode(current, next);
    return renamed;
  }
  async function refresh(id?: string) {
    if (!loggedIn) return;
    if (id) pendingNodes.add(id);
    else refreshAll = true;
    if (refreshing) return;
    const signal = nodeRequests.signal;
    refreshing = true;
    try {
      while (!signal.aborted && (refreshAll || pendingNodes.size)) {
        if (refreshAll) {
          refreshAll = false;
          pendingNodes.clear();
          const snapshot = await rpc<Node[]>('nodes.list', { signal });
          if (signal.aborted) return;
          nodes = reconcileRows(nodes, snapshot, (node) => node.id, mergeNode);
          syncNodes();
        } else {
          const ids = [...pendingNodes];
          pendingNodes.clear();
          const changed = await Promise.allSettled(
            ids.map((id) => rpc<Node>('nodes.get', { node: id, signal })),
          );
          if (signal.aborted) return;
          let changedOrder = false;
          changed.forEach((result, index) => {
            if (result.status === 'fulfilled') {
              if (applyNode(result.value)) changedOrder = true;
            } else if (
              result.reason instanceof ApiError &&
              result.reason.status === 404
            ) {
              const removed = nodes.findIndex((node) => node.id === ids[index]);
              if (removed >= 0) {
                nodes.splice(removed, 1);
                changedOrder = true;
              }
            } else {
              notify((result.reason as Error).message);
            }
          });
          if (changedOrder) {
            sortNodes();
            syncNodes();
          }
        }
      }
    } catch (error) {
      if (!signal.aborted) notify((error as Error).message);
    } finally {
      if (!signal.aborted) refreshing = false;
    }
  }
  function syncNodes() {
    for (const id of new Set(transfers.tasks.map((task) => task.nodeID)))
      if (!nodes.some((node) => node.id === id)) transfers.removeNode(id);
    for (const task of transfers.tasks) {
      const node = nodes.find((node) => node.id === task.nodeID);
      if (node) task.nodeName = node.name;
    }
    for (const file of openedFiles) {
      const node = nodes.find((node) => node.id === file.node.id);
      if (node) {
        file.node = node;
        file.nodeMissing = false;
      } else {
        file.nodeMissing = true;
        file.node.online = false;
      }
    }
    for (const tab of [...tabs]) {
      const node = nodes.find((node) => node.id === tab.id);
      if (node) tab.name = node.name;
      else {
        transfers.removeNode(tab.id);
        closeTab(tab.id);
      }
    }
  }
  async function finishLogin() {
    await workspace.connect();
    loggedIn = true;
    dismissNotice();
  }
  async function login(event: SubmitEvent) {
    event.preventDefault();
    if (
      signingIn ||
      !loginFields.validate(event.currentTarget as HTMLFormElement)
    )
      return;
    signingIn = true;
    try {
      const result = await api<{ authenticated: true } | { challenge: string }>(
        'login',
        { method: 'POST', body: JSON.stringify({ password }) },
      );
      password = '';
      if ('challenge' in result) loginChallenge = result.challenge;
      else await finishLogin();
    } catch (error) {
      if (error instanceof ApiError && error.status === 401)
        loginFields.set('password', t('loginError'));
      else notify((error as Error).message);
    } finally {
      signingIn = false;
    }
  }
  function requestConfirmation(request: Confirmation) {
    confirmation = request;
  }
  function logout() {
    requestConfirmation({
      title: 'logout',
      description: openedFiles.some((file) => file.dirty)
        ? 'confirmLogoutEdits'
        : 'confirmLogout',
      detail: openedFiles
        .filter((file) => file.dirty)
        .map((file) => file.node.name + ' · ' + file.entry.path)
        .join('\n'),
      confirmLabel: 'logout',
      action: async () => {
        await api('logout', { method: 'POST', body: '{}' });
        reset();
      },
    });
  }
  function openNode(node: Node) {
    if (!tabs.some((tab) => tab.id === node.id))
      tabs = [...tabs, { id: node.id, name: node.name }];
    active = node.id;
  }
  function closeTab(id: string) {
    const index = tabs.findIndex((tab) => tab.id === id);
    tabs = tabs.filter((tab) => tab.id !== id);
    if (active === id)
      active = tabs[Math.min(index, tabs.length - 1)]?.id || '';
    terminals.delete(id);
  }
  function requestCloseTabs(ids: string[]) {
    const close = () => {
      for (const id of ids) closeTab(id);
    };
    if (ids.some((id) => terminals.get(id)?.hasSession())) {
      requestConfirmation({
        title: 'closeTabs',
        description: 'confirmCloseTabs',
        confirmLabel: 'closeTabs',
        detail: tabs
          .filter((tab) => ids.includes(tab.id))
          .map((tab) => tab.name)
          .join(', '),
        action: close,
      });
    } else close();
  }
  $effect(() => {
    document.documentElement.dataset.theme = dark() ? 'dark' : 'light';
    const locale = language();
    document.documentElement.lang = locale === 'zh' ? 'zh-CN' : 'en';
    workspace.setLanguage(locale);
    localStorage.setItem('probex.theme', preferences.theme);
    localStorage.setItem('probex.language', preferences.language);
  });
  onMount(() => {
    onUnauthorized(() => {
      if (loggedIn) {
        reset(true);
        notify(t('sessionExpired'), 'warning');
      }
    });
    void workspace
      .connect()
      .then(() => {
        loggedIn = true;
      })
      .catch((error) => {
        if (!(error instanceof ApiError && error.status === 401))
          notify((error as Error).message);
      })
      .finally(() => (checking = false));
    const media = matchMedia('(prefers-color-scheme: dark)');
    const themeChange = () => (preferences.dark = media.matches);
    const languageChange = () =>
      (preferences.browserLanguage = navigator.language);
    media.addEventListener('change', themeChange);
    window.addEventListener('languagechange', languageChange);
    return () => {
      nodeRequests.abort();
      clearTimeout(dismissTimer);
      media.removeEventListener('change', themeChange);
      window.removeEventListener('languagechange', languageChange);
    };
  });
</script>

<svelte:window bind:innerWidth={viewportWidth} />

{#snippet workspaceTools(labeled = false)}
  <div class="workspace-tools" class:tools-labeled={labeled}>
    <button
      class="icon-button workspace-tool editor-trigger"
      aria-label={t('editor')}
      title={t('editor')}
      onclick={showFileWindow}
    >
      <Braces size={16} aria-hidden="true" />{#if labeled}<span>
          {t('editor')}
        </span>{/if}{#if openedFiles.some((file) => file.dirty)}<span
          class="workspace-count"
        >
          {openedFiles.filter((file) => file.dirty).length}
        </span>{/if}
    </button>
    <button
      id="transfer-window-trigger"
      class="icon-button workspace-tool transfer-trigger"
      aria-label={t('fileTransfers')}
      title={t('fileTransfers')}
      aria-haspopup="dialog"
      aria-controls="transfer-window"
      aria-expanded={transfers.visible}
      onclick={toggleTransfers}
    >
      <FolderInput size={16} aria-hidden="true" />{#if labeled}<span>
          {t('fileTransfers')}
        </span>{/if}{#if uploading}<span class="workspace-count">
          {uploading}
        </span>{/if}
    </button>
  </div>
{/snippet}

{#if notice}
  <Feedback {...notice} placement="toast" ondismiss={dismissNotice} />
{/if}

{#if checking}<main class="checking">
    <LoaderCircle class="spin" size={16} aria-hidden="true" />
    <span>Probex</span>
  </main>
{:else if !loggedIn}
  <main class="login-screen">
    <div class="login-card">
      <div class="login-heading">
        <h1>Probex</h1>
        <SettingsMenu {loggedIn} onlogout={logout} />
      </div>
      <form
        novalidate
        onsubmit={login}
        oninput={loginFields.clearInput}
        aria-busy={signingIn}
      >
        <div class="form-field">
          <div class="password-input">
            <KeyRound size={16} /><input
              id="password"
              aria-label={t('password')}
              type="password"
              bind:value={password}
              placeholder="••••••••••••"
              required
              {...loginFields.attrs('password', 'login-help')}
              disabled={signingIn}
              autocomplete="current-password"
            />
          </div>
          <Feedback
            id="password-feedback"
            message={loginFields.message('password')}
            placement="field"
          />
        </div>
        <button class="primary-button" disabled={signingIn}>
          {t(signingIn ? 'loginPending' : 'login')}
          {#if signingIn}
            <LoaderCircle class="spin" size={16} aria-hidden="true" />
          {:else}
            <ArrowRight size={16} aria-hidden="true" />
          {/if}
        </button>
      </form>
      <p id="login-help" class="login-help">{t('loginHelp')}</p>
    </div>
    <span class="login-footer">PROBEX / INFRASTRUCTURE</span>
  </main>
  {#if loginChallenge}
    <SecurityDialog
      action={{ kind: 'login', challenge: loginChallenge }}
      onclose={() => (loginChallenge = '')}
      oncomplete={finishLogin}
    />
  {/if}
{:else if tabs.length === 0}
  <main class="overview">
    <div class="overview-heading">
      <div class="overview-brand">
        <h1 class="wordmark">Probex</h1>
      </div>
      <SettingsMenu {loggedIn} onlogout={logout} />
    </div>
    <Stats total={nodes.length} {online} {offline} />
    <section class="nodes-card">
      <div class="nodes-card-heading">
        <label class="search-input">
          <Search size={15} /><input
            aria-label={t('searchNodes')}
            placeholder={t('searchNodes')}
            bind:value={search}
          />
        </label>
        {@render workspaceTools(true)}
        <div class="nodes-heading-actions">
          <button
            class="quiet-button refresh-button"
            aria-label={t('refresh')}
            title={t('refresh')}
            onclick={() => void refresh()}
          >
            <RotateCw size={15} /><span class="refresh-label">
              {t('refresh')}
            </span>
          </button><button class="primary-button" onclick={addNode}>
            <Plus size={14} />{t('addNode')}
          </button>
        </div>
      </div>
      <div class="table-scroll">
        <table>
          <thead>
            <tr>
              <th>{t('name')}</th><th>{t('status')}</th><th>
                {t('system')}
              </th><th>{t('reported')}</th><th class="node-actions-cell">
                {t('actions')}
              </th>
            </tr>
          </thead><tbody>
            {#each visible as node (node.id)}<tr data-node-id={node.id}>
                <td>
                  <button
                    class="node-link"
                    title={node.name}
                    onclick={() => openNode(node)}
                  >
                    <span class="device-icon">
                      <NodeIcon os={node.info.os} size={17} fallback="server" />
                    </span><span class="node-label">
                      <span
                        class="node-name"
                        class:muted={node.status === 'offline'}
                      >
                        {node.name}
                      </span><small>
                        {node.info.hostname || '—'}
                      </small>
                    </span>
                  </button>
                </td><td>
                  <span
                    class="node-badge"
                    class:online={node.online}
                    data-status={node.status}
                  >
                    <span
                      class="status-dot"
                      class:online={node.online}
                      data-status={node.status}
                    ></span>{t(node.status)}
                  </span>
                </td><td class="system-cell">
                  <div>{node.info.platform?.trim() || node.info.os || '—'}</div>
                  <div>{node.info.arch || '—'}</div>
                </td><td class="report-cell">{date(node.last_seen, true)}</td>
                <td class="node-actions-cell">
                  <NodeMenu
                    {node}
                    onrename={renameNode}
                    onenrollment={regenerateNode}
                    onremove={removeNode}
                    onreview={reviewNode}
                  />
                </td>
              </tr>{/each}
          </tbody>
        </table>
      </div>
      {#if !visible.length}<div class="empty-state">
          <Server size={28} />
          <h3>{t(nodes.length ? 'noMatches' : 'noNodes')}</h3>
          <p>{t('noNodesHint')}</p>
        </div>{/if}
      <div class="table-footer">
        <span class="status-dot online"></span>{t('online')}
        {online} <span>·</span>
        {t('total')}
        {nodes.length}
      </div>
    </section>
  </main>
{:else}
  <main class="terminal-workspace">
    <ResizableColumns
      class="workspace-columns"
      bind:size={sidebarWidth}
      min={150}
      max={Math.min(480, viewportWidth * 0.45)}
      side="start"
      storageKey="probex.sidebar-width"
      label={t('resize')}
      resizerClass="sidebar-resize"
    >
      {#snippet first()}<aside class="sidebar">
          <div class="brand-area">
            <span class="wordmark">Probex</span>
            <SettingsMenu {loggedIn} onlogout={logout} />
          </div>
          <div class="sidebar-heading">
            <SearchPopover
              label={t('searchNodes')}
              bind:value={search}
              align="start"
              closeOnEnter
            />
            {@render workspaceTools()}
            <button
              class="icon-button"
              aria-label={t('refresh')}
              title={t('refresh')}
              onclick={() => void refresh()}
            >
              <RotateCw size={15} />
            </button><button
              class="icon-button"
              aria-label={t('addNode')}
              title={t('addNode')}
              onclick={addNode}
            >
              <Plus size={15} />
            </button>
          </div>
          <Stats total={nodes.length} {online} {offline} compact />
          <div class="sidebar-nodes">
            {#each visible as node (node.id)}<NodeMenu
                {node}
                context
                selected={active === node.id}
                onrename={renameNode}
                onenrollment={regenerateNode}
                onremove={removeNode}
                onreview={reviewNode}
              >
                <button
                  class="sidebar-node-name"
                  onclick={() => openNode(node)}
                >
                  <span
                    class="status-dot"
                    class:online={node.online}
                    data-status={node.status}
                  ></span><span class:muted={node.status === 'offline'}>
                    {node.name}
                  </span><span class="sr-only">
                    {t(node.status)}
                  </span>
                </button>
              </NodeMenu>{/each}
          </div>
        </aside>
      {/snippet}
      {#snippet second()}
        <section class="workspace-content" aria-label={t('workspace')}>
          <header class="workspace-tabs">
            <WorkspaceTabs
              bind:tabs
              {nodes}
              bind:active
              onclose={requestCloseTabs}
              onreload={(id) => terminals.get(id)?.reload()}
            />
          </header>
          <div class="terminal-panels">
            {#each tabs as tab (tab.id)}
              {@const node = nodes.find((node) => node.id === tab.id)!}
              <div
                class="terminal-panel"
                role="tabpanel"
                id={`panel-${tab.id}`}
                aria-labelledby={`tab-${tab.id}`}
                hidden={active !== tab.id}
              >
                <ResizableColumns
                  class="node-workspace"
                  bind:size={infoWidth}
                  min={240}
                  max={720}
                  minRemaining={200}
                  side="end"
                  storageKey="probex.info-width"
                  label={t('resizeInfo')}
                  resizerClass="info-resize"
                  active={active === tab.id}
                  stacked={viewportWidth <= 900}
                >
                  {#snippet first()}<div class="workspace-terminal">
                      <Terminal
                        nodeID={tab.id}
                        name={tab.name}
                        active={active === tab.id}
                        online={node.online}
                        onerror={notify}
                        onrequestconfirm={requestConfirmation}
                        bind:this={
                          () => terminals.get(tab.id),
                          (value) => {
                            if (value) terminals.set(tab.id, value);
                          }
                        }
                      />
                    </div>
                  {/snippet}
                  {#snippet second()}
                    <NodePanel
                      {node}
                      active={active === tab.id}
                      historyPaused={confirmation?.title === 'delete' ||
                        confirmation?.title === 'clearHistory'}
                      manager={transfers}
                      onopen={(entry) => openFile(node, entry)}
                      onerror={notify}
                      onrename={() => renameNode(node)}
                      onreview={reviewNode}
                      onremove={() => removeNode(node)}
                      onenrollment={() => regenerateNode(node)}
                      onrefreshnode={() => refresh(node.id)}
                      onrequestconfirm={requestConfirmation}
                    />
                  {/snippet}
                </ResizableColumns>
              </div>{/each}
          </div>
        </section>
      {/snippet}
    </ResizableColumns>
  </main>
{/if}

{#if joining}<JoinDialog
    node={joinNode}
    onclose={() => {
      joining = false;
      joinNode = undefined;
    }}
  />{/if}

{#if renaming}<RenameDialog
    node={renaming}
    onclose={() => (renaming = null)}
    onrenamed={(updated) => {
      if (applyNode(updated)) {
        sortNodes();
        syncNodes();
      }
    }}
  />{/if}

{#if confirmation}<ConfirmDialog
    request={confirmation}
    onclose={() => (confirmation = null)}
  />{/if}

{#if loggedIn}
  <TransferWindow
    manager={transfers}
    front={frontWindow === 'transfers'}
    onactivate={() => (frontWindow = 'transfers')}
    onrequestconfirm={requestConfirmation}
  />
{/if}
{#if loggedIn || openedFiles.length}<FileWindow
    bind:files={openedFiles}
    visible={loggedIn && fileWindowVisible}
    front={frontWindow === 'editor'}
    manager={transfers}
    onactivate={() => (frontWindow = 'editor')}
    onminimize={() => (fileWindowVisible = false)}
    selected={selectedFile}
    onselect={selectFile}
    onresolve={resolveFile}
    onrequestconfirm={requestConfirmation}
    onerror={notify}
    onremove={closeFileTabs}
    onclose={() => {
      openedFiles = [];
      selectedFile = 0;
      fileWindowVisible = false;
    }}
  />{/if}
