<script lang="ts">
  import type { Notify } from '@/shared/notice';
  import { onMount, tick, untrack } from 'svelte';
  import { Popover, ContextMenu, DropdownMenu } from 'bits-ui';
  import copyText from 'clipboard-copy';
  import type { Axis } from '@/features/terminal/layout';
  import {
    ArrowDown,
    ArrowUp,
    RotateCw,
    Search,
    OctagonX,
    BrushCleaning,
    Columns2,
    Rows2,
    SquareTerminal,
    PanelsTopLeft,
    Palette,
    ChevronRight,
    Copy,
    ClipboardPaste,
    Check,
    X,
  } from '@lucide/svelte';
  import { Terminal as XtermTerminal } from '@xterm/xterm';
  import '@xterm/xterm/css/xterm.css';
  import { FitAddon } from '@xterm/addon-fit';
  import { SearchAddon } from '@xterm/addon-search';
  import { WebLinksAddon } from '@xterm/addon-web-links';
  import { dark, language, t } from '@/shared/settings.svelte';
  import { openStream, type BrowserStream } from '@/shared/rpc';
  import type { Confirmation } from '@/shared/components/ConfirmDialog.svelte';
  import { terminalTheme, terminalThemes } from '@/app/settings/palettes';
  import {
    browserSettings,
    saveSettings,
  } from '@/app/settings/preferences.svelte';

  import {
    defaultShortcut,
    keystroke,
    shortcut,
    shortcutsFor,
    type Actions,
  } from '@/app/settings/shortcuts';
  import ShortcutHint from '@/shared/components/ShortcutHint.svelte';

  let {
    nodeID,
    name,
    active,
    online,
    onerror,
    onrequestconfirm,
    focused,
    splitDisabled,
    closeVisible,
    onactivate,
    onsplit,
    onclose,
  }: {
    nodeID: string;
    name: string;
    active: boolean;
    online: boolean;
    onerror: Notify;
    onrequestconfirm: (request: Confirmation) => void;
    focused: boolean;
    splitDisabled: boolean;
    closeVisible: boolean;
    onactivate: () => void;
    onsplit: (axis: Axis) => void;
    onclose: () => void;
  } = $props();
  let container: HTMLDivElement;
  let pane: HTMLElement;
  let searchInput = $state<HTMLInputElement>();
  let terminal: XtermTerminal | undefined;
  let fit: FitAddon;
  let searchAddon: SearchAddon;
  let searchOpen = $state(false);
  let splitMenuOpen = $state(false);
  let connectionMenuOpen = $state(false);
  let contextMenuOpen = $state(false);
  let query = $state('');
  let searchFound = $state<boolean | undefined>();
  let socket: BrowserStream | undefined;
  const inputQueue: Uint8Array[] = [];
  let queuedBytes = 0;
  let inputPending = false;
  const encoder = new TextEncoder();
  const resizeInterval = 100;
  let resizeTimer: ReturnType<typeof setTimeout> | undefined;
  let sentSize: { cols: number; rows: number } | undefined;
  let status = $state<'connecting' | 'connected' | 'disconnected'>(
    'disconnected',
  );
  let reloadPending = false;
  let disconnectPending = false;
  let hasSelection = $state(false);
  async function copySelection() {
    try {
      await copyText(terminal?.getSelection() || '');
    } catch {
      onerror(t('clipboardError'));
    }
  }
  async function paste() {
    if (!window.isSecureContext || !navigator.clipboard?.readText) {
      onerror(t('pasteKeyboardHint'), 'info');
      return;
    }
    try {
      pasteText(await navigator.clipboard.readText());
    } catch {
      onerror(t('pasteDenied'), 'warning');
    }
  }
  function pasteText(text: string) {
    const send = () => {
      terminal?.paste(text);
      terminal?.focus();
    };
    if (browserSettings.terminal.confirm_paste && /[\r\n]/.test(text))
      onrequestconfirm({
        title: 'settingsPasteTitle',
        description: 'settingsPasteDescription',
        confirmLabel: 'paste',
        action: send,
      });
    else send();
  }
  function clear() {
    terminal?.clear();
    terminal?.focus();
  }
  function split(axis: Axis) {
    onactivate();
    onsplit(axis);
  }

  let ended = false;
  function statusLine(message: string, detail?: string) {
    const reason = detail ? message + ': ' + detail : message;
    const line = t('terminalReconnectLine').replace('{reason}', () => reason);
    return `\x1b[0;31m[${line}]\x1b[0m`;
  }
  function appearance() {
    const prefs = browserSettings.terminal;
    const isDark = dark();
    return {
      theme: terminalTheme(prefs.palette, isDark),
      minimumContrastRatio: isDark ? 1 : 4.5,
      fontFamily: prefs.font,
      fontSize: prefs.font_size,
      lineHeight: prefs.line_height,
      cursorStyle: prefs.cursor_style,
      cursorBlink: prefs.cursor_blink,
      scrollback: 3000,
    };
  }
  function send(value: object) {
    socket?.send(value);
  }
  function resize() {
    if (active && container?.clientWidth && container?.clientHeight) fit?.fit();
  }
  function clearResizeTimer() {
    clearTimeout(resizeTimer);
    resizeTimer = undefined;
  }
  function sendSize() {
    clearResizeTimer();
    if (
      !terminal ||
      status !== 'connected' ||
      reloadPending ||
      disconnectPending
    )
      return;
    const { cols, rows } = terminal;
    if (sentSize?.cols === cols && sentSize.rows === rows) return;
    send({ type: 'resize', cols, rows });
    sentSize = { cols, rows };
  }
  async function openSearch() {
    searchOpen = true;
    await tick();
    searchInput?.focus();
    searchInput?.select();
  }
  async function closeSearch() {
    searchOpen = false;
    await tick();
    terminal?.focus();
  }
  function find(previous = false, incremental = false) {
    if (!query) {
      searchAddon.clearDecorations();
      terminal?.clearSelection();
      searchFound = undefined;
      return;
    }
    searchFound = previous
      ? searchAddon.findPrevious(query)
      : searchAddon.findNext(query, { incremental });
  }
  function focusActiveTerminal() {
    if (
      active &&
      focused &&
      !document.activeElement?.matches('.terminal-tab:focus-visible')
    )
      terminal?.focus();
  }
  let disposed = false;
  function connect() {
    if (disposed) return;
    if (!online) {
      status = 'disconnected';
      onerror(t('nodeOffline'), 'warning');
      return;
    }
    status = 'connecting';
    sentSize = undefined;
    disconnectPending = false;
    ended = false;
    try {
      socket = openStream(
        'terminal.open',
        { node: nodeID },
        {
          message(frame) {
            const message = frame as { type: string; error?: string };
            switch (message.type) {
              case 'term_ready':
                status = 'connected';
                if (reloadPending || disconnectPending) {
                  send({ type: 'close' });
                  return;
                }
                resize();
                sendSize();
                focusActiveTerminal();
                break;
              case 'term_exit':
                ended = true;
                terminal?.writeln(
                  '\r\n' + statusLine(t('terminalEnded'), message.error),
                );
                break;
              case 'term_input_ack':
                inputPending = false;
                sendInput();
                break;
            }
          },
          data(bytes) {
            const connection = socket;
            terminal?.write(bytes, () => connection?.send('ack'));
          },
          end(error) {
            socket = undefined;
            inputQueue.length = 0;
            queuedBytes = 0;
            inputPending = false;
            clearResizeTimer();
            status = 'disconnected';
            if (reloadPending && !error) {
              reloadPending = false;
              terminal?.write('\x1bc');
              connect();
            } else {
              reloadPending = false;
              if (!ended)
                terminal?.writeln(
                  '\r\n' +
                    statusLine(t(online ? 'disconnected' : 'nodeOffline')),
                );
            }
          },
        },
      );
    } catch (failure) {
      status = 'disconnected';
      terminal?.writeln(
        '\r\n' + statusLine(t('disconnected'), (failure as Error).message),
      );
    }
  }
  function sendInput() {
    if (inputPending || !inputQueue.length || status !== 'connected') return;
    const bytes = inputQueue.shift()!;
    queuedBytes -= bytes.length;
    inputPending = true;
    socket?.write(bytes);
  }
  export function hasSession() {
    return status === 'connecting' || status === 'connected';
  }
  export function isDisconnected() {
    return status === 'disconnected';
  }
  export function reload() {
    if (hasSession()) {
      onrequestconfirm({
        title: 'reconnect',
        description: 'confirmReloadTerminal',
        confirmLabel: 'reconnect',
        detail: name,
        action: restart,
      });
    } else restart();
  }
  function restart() {
    if (status === 'connected') {
      reloadPending = true;
      send({ type: 'close' });
    } else if (status === 'connecting') {
      reloadPending = true;
    } else {
      terminal?.write('\x1bc');
      connect();
    }
  }
  function stop() {
    onrequestconfirm({
      title: 'disconnectTerminal',
      description: 'confirmStopTerminal',
      confirmLabel: 'disconnectTerminal',
      detail: name,
      action: () => {
        reloadPending = false;
        disconnectPending = true;
        send({ type: 'close' });
      },
    });
  }
  let searchRequested = false;
  function chooseTheme(palette: string) {
    void saveSettings({ browser: { terminal: { palette } } }).catch(
      (failure: Error) => onerror(failure.message),
    );
  }
  const terminalActions = $derived.by(() => {
    const actions: Actions = {
      search_terminal: () => void openSearch(),
      clear_terminal: clear,
    };
    if (hasSelection) actions.copy_terminal = () => void copySelection();
    if (status === 'connected') actions.paste_terminal = () => void paste();
    if (!splitDisabled && online) {
      actions.splitHorizontal = () => split('horizontal');
      actions.splitVertical = () => split('vertical');
    }
    if (online) actions.reconnectTerminal = reload;
    if (hasSession()) actions.exitTerminal = stop;
    return actions;
  });
  const terminalShortcuts = shortcutsFor(
    'terminal',
    () => browserSettings.shortcuts,
    () => terminalActions,
  );
  function nativePasteKey(event: KeyboardEvent) {
    const defaultPaste = defaultShortcut('paste_terminal');
    return (
      keystroke(event) === defaultPaste &&
      shortcut(browserSettings.shortcuts, 'paste_terminal') === defaultPaste
    );
  }
  function handleKeydown(event: KeyboardEvent) {
    if (
      active &&
      isDisconnected() &&
      event.target instanceof Element &&
      container.contains(event.target)
    ) {
      event.preventDefault();
      event.stopPropagation();
      if (!event.repeat) {
        if (online) restart();
        else onerror(t('nodeOffline'), 'warning');
      }
      return;
    }
    if (active && !searchOpen && !contextMenuOpen && !nativePasteKey(event))
      terminalShortcuts(event);
  }
  $effect(() => {
    if (!searchOpen) {
      searchFound = undefined;
      searchAddon?.clearDecorations();
      terminal?.clearSelection();
    }
  });
  $effect(() => {
    const options = appearance();
    if (terminal) {
      terminal.options = options;
      untrack(resize);
    }
  });
  $effect(() => {
    const visible = active,
      focus =
        focused &&
        !searchOpen &&
        !splitMenuOpen &&
        !connectionMenuOpen &&
        !contextMenuOpen;
    if (visible) {
      void tick().then(() => {
        resize();
        if (focus) focusActiveTerminal();
      });
    }
    if (!visible || !focused) searchOpen = false;
  });
  onMount(() => {
    terminal = new XtermTerminal(appearance());
    fit = new FitAddon();
    searchAddon = new SearchAddon();
    terminal.loadAddon(fit);
    terminal.loadAddon(searchAddon);
    terminal.loadAddon(new WebLinksAddon());
    terminal.open(container);
    // Leave browser paste available without sending Ctrl+V to the shell.
    terminal.attachCustomKeyEventHandler((event) => !nativePasteKey(event));
    resize();
    const terminalPane = pane;
    const handlePaste = (event: ClipboardEvent) => {
      const text = event.clipboardData?.getData('text/plain');
      if (
        !browserSettings.terminal.confirm_paste ||
        !text ||
        !/[\r\n]/.test(text)
      )
        return;
      event.preventDefault();
      event.stopPropagation();
      pasteText(text);
    };
    terminalPane.addEventListener('paste', handlePaste, true);
    const data = terminal.onData((text) => {
      if (status !== 'connected') return;
      const bytes = encoder.encode(text);
      if (queuedBytes + bytes.length > 1024 * 1024) {
        onerror(t('terminalInputBusy'), 'warning');
        return;
      }
      queuedBytes += bytes.length;
      for (let i = 0; i < bytes.length; i += 8192)
        inputQueue.push(bytes.subarray(i, i + 8192));
      sendInput();
    });
    const selection = terminal.onSelectionChange(
      () => (hasSelection = !!terminal?.hasSelection()),
    );
    const size = terminal.onResize(() => {
      if (resizeTimer === undefined && status === 'connected')
        resizeTimer = setTimeout(sendSize, resizeInterval);
    });
    const observer = new ResizeObserver(resize);
    observer.observe(container);
    if (online) connect();
    else terminal.writeln(statusLine(t('nodeOffline')));
    return () => {
      disposed = true;
      reloadPending = false;
      clearResizeTimer();
      terminalPane.removeEventListener('paste', handlePaste, true);
      observer.disconnect();
      data.dispose();
      selection.dispose();
      size.dispose();
      socket?.cancel();
      terminal?.dispose();
    };
  });
</script>

{#snippet splitItems(Item: typeof DropdownMenu.Item | typeof ContextMenu.Item)}
  <Item
    class="menu-item"
    disabled={!terminalActions.splitHorizontal}
    onSelect={() => terminalActions.splitHorizontal?.()}
  >
    <Columns2 size={14} />{t('splitHorizontal')}
  </Item>
  <Item
    class="menu-item"
    disabled={!terminalActions.splitVertical}
    onSelect={() => terminalActions.splitVertical?.()}
  >
    <Rows2 size={14} />{t('splitVertical')}
  </Item>
{/snippet}
{#snippet connectionItems(
  Item: typeof DropdownMenu.Item | typeof ContextMenu.Item,
)}
  <Item
    class="menu-item"
    disabled={!terminalActions.reconnectTerminal}
    onSelect={() => terminalActions.reconnectTerminal?.()}
  >
    <RotateCw size={14} />{t('reconnect')}
  </Item>
  <Item
    class="menu-item"
    disabled={!terminalActions.exitTerminal}
    onSelect={() => terminalActions.exitTerminal?.()}
  >
    <OctagonX size={14} />{t('disconnectTerminal')}
  </Item>
{/snippet}

<Popover.Root bind:open={searchOpen}>
  <section
    class="terminal-pane"
    bind:this={pane}
    aria-label={`${name} ${t('terminalHint')}`}
    onpointerdown={() => onactivate()}
    onfocusin={() => onactivate()}
    onkeydowncapture={handleKeydown}
  >
    <div class="terminal-toolbar">
      <span class="connection-state" aria-label={t(status)} title={t(status)}>
        <span class:online={status === 'connected'} class="status-dot"></span>
        <span class="connection-label">{t(status)}</span>
      </span>
      <div class="toolbar-actions">
        <Popover.Trigger
          class="icon-button"
          data-search-active={String(!!query)}
          aria-label={t('terminalSearch')}
          title={t('terminalSearch')}
        >
          <Search size={15} />
        </Popover.Trigger>
        <button
          class="icon-button"
          aria-label={t('clearTerminal')}
          title={t('clearTerminal')}
          onclick={clear}
        >
          <BrushCleaning size={15} />
        </button>
        <DropdownMenu.Root bind:open={splitMenuOpen}>
          <DropdownMenu.Trigger
            class="icon-button"
            aria-label={t('splitTerminal')}
            title={t('splitTerminal')}
            disabled={splitDisabled || !online}
          >
            <PanelsTopLeft size={15} />
          </DropdownMenu.Trigger>
          <DropdownMenu.Portal>
            <DropdownMenu.Content class="menu" align="end" sideOffset={6}>
              {@render splitItems(DropdownMenu.Item)}
            </DropdownMenu.Content>
          </DropdownMenu.Portal>
        </DropdownMenu.Root>
        <DropdownMenu.Root bind:open={connectionMenuOpen}>
          <DropdownMenu.Trigger
            class="icon-button"
            aria-label={t('terminalConnection')}
            title={t('terminalConnection')}
          >
            <SquareTerminal size={15} />
          </DropdownMenu.Trigger>
          <DropdownMenu.Portal>
            <DropdownMenu.Content class="menu" align="end" sideOffset={6}>
              {@render connectionItems(DropdownMenu.Item)}
            </DropdownMenu.Content>
          </DropdownMenu.Portal>
        </DropdownMenu.Root>
        {#if closeVisible}
          <button
            class="icon-button"
            aria-label={t('closePane')}
            title={t('closePane')}
            onclick={() => onclose()}
          >
            <X size={15} />
          </button>{/if}
      </div>
    </div>
    <ContextMenu.Root bind:open={contextMenuOpen}>
      <ContextMenu.Trigger
        class="terminal-body"
        oncontextmenu={() => onactivate()}
      >
        <div class="terminal-container" bind:this={container}></div>
      </ContextMenu.Trigger>
      <ContextMenu.Portal>
        <ContextMenu.Content
          class="menu"
          onCloseAutoFocus={(event) => {
            if (searchRequested) {
              event.preventDefault();
              searchRequested = false;
              terminalActions.search_terminal?.();
            }
          }}
        >
          <ContextMenu.Item
            class="menu-item"
            disabled={!terminalActions.copy_terminal}
            onSelect={() => terminalActions.copy_terminal?.()}
          >
            <Copy size={14} />{t('copySelection')}<ShortcutHint
              command="copy_terminal"
            />
          </ContextMenu.Item>
          <ContextMenu.Item
            class="menu-item"
            disabled={!terminalActions.paste_terminal}
            onSelect={() => terminalActions.paste_terminal?.()}
          >
            <ClipboardPaste size={14} />{t('paste')}<ShortcutHint
              command="paste_terminal"
            />
          </ContextMenu.Item>
          <ContextMenu.Item
            class="menu-item"
            onSelect={() => (searchRequested = true)}
          >
            <Search size={14} />{t('search')}<ShortcutHint
              command="search_terminal"
            />
          </ContextMenu.Item>
          <ContextMenu.Item
            class="menu-item"
            onSelect={() => terminalActions.clear_terminal?.()}
          >
            <BrushCleaning size={14} />{t('clearTerminal')}<ShortcutHint
              command="clear_terminal"
            />
          </ContextMenu.Item>
          <ContextMenu.Sub>
            <ContextMenu.SubTrigger class="menu-item">
              <Palette size={14} aria-hidden="true" />{t('theme')}<ChevronRight
                class="menu-arrow"
                size={14}
              />
            </ContextMenu.SubTrigger>
            <ContextMenu.SubContent class="menu" sideOffset={4}>
              <ContextMenu.RadioGroup
                value={browserSettings.terminal.palette}
                onValueChange={chooseTheme}
              >
                {#each Object.entries(terminalThemes) as [id, theme] (id)}
                  <ContextMenu.RadioItem value={id} class="menu-item">
                    <span class="check-slot">
                      {#if browserSettings.terminal.palette === id}<Check
                          size={13}
                        />{/if}
                    </span>{language() === 'zh'
                      ? (theme.nameZh ?? theme.name)
                      : theme.name}
                  </ContextMenu.RadioItem>
                {/each}
              </ContextMenu.RadioGroup>
            </ContextMenu.SubContent>
          </ContextMenu.Sub>
          <ContextMenu.Separator class="menu-separator" />
          <ContextMenu.Sub>
            <ContextMenu.SubTrigger
              class="menu-item"
              disabled={splitDisabled || !online}
            >
              <PanelsTopLeft size={14} />{t('splitTerminal')}<ChevronRight
                class="menu-arrow"
                size={14}
              />
            </ContextMenu.SubTrigger>
            <ContextMenu.SubContent class="menu" sideOffset={4}>
              {@render splitItems(ContextMenu.Item)}
            </ContextMenu.SubContent>
          </ContextMenu.Sub>
          <ContextMenu.Sub>
            <ContextMenu.SubTrigger class="menu-item">
              <SquareTerminal size={14} />{t('terminalConnection')}<ChevronRight
                class="menu-arrow"
                size={14}
              />
            </ContextMenu.SubTrigger>
            <ContextMenu.SubContent class="menu" sideOffset={4}>
              {@render connectionItems(ContextMenu.Item)}
            </ContextMenu.SubContent>
          </ContextMenu.Sub>
        </ContextMenu.Content>
      </ContextMenu.Portal>
    </ContextMenu.Root>
  </section>
  <Popover.Portal>
    <Popover.Content
      class="terminal-search"
      role="dialog"
      aria-label={t('terminalSearch')}
      side="bottom"
      align="end"
      sideOffset={8}
      strategy="fixed"
      collisionPadding={8}
      trapFocus={false}
      onCloseAutoFocus={(event) => event.preventDefault()}
      onEscapeKeydown={(event) => {
        event.preventDefault();
        void closeSearch();
      }}
    >
      <input
        type="search"
        bind:this={searchInput}
        bind:value={query}
        aria-label={t('findInTerminal')}
        placeholder={t('findInTerminal')}
        oninput={() => find(false, true)}
        onkeydown={(event) => {
          if (event.key === 'Enter') {
            event.preventDefault();
            find(event.shiftKey);
          }
          if (
            (event.ctrlKey || event.metaKey) &&
            event.key.toLowerCase() === 'f'
          ) {
            event.preventDefault();
            searchInput?.select();
          }
        }}
      />
      {#if searchFound === false}<span class="search-empty" role="status">
          {t('searchNoResults')}
        </span>{/if}
      <button
        class="icon-button"
        aria-label={t('searchPrevious')}
        title={t('searchPrevious')}
        disabled={!query}
        onclick={() => find(true)}
      >
        <ArrowUp size={15} />
      </button>
      <button
        class="icon-button"
        aria-label={t('searchNext')}
        title={t('searchNext')}
        disabled={!query}
        onclick={() => find()}
      >
        <ArrowDown size={15} />
      </button>
      <button
        class="icon-button"
        aria-label={t('closeSearch')}
        title={t('closeSearch')}
        onclick={closeSearch}
      >
        <X size={15} />
      </button>
    </Popover.Content>
  </Popover.Portal>
</Popover.Root>
