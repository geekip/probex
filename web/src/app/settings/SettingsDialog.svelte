<script lang="ts">
  import { Dialog, Switch } from 'bits-ui';
  import {
    Braces,
    FolderClosed,
    Keyboard,
    PanelTop,
    Radio,
    Server,
    Shield,
    SquareTerminal,
    X,
  } from '@lucide/svelte';
  import { onMount } from 'svelte';
  import PendingLabel from '@/shared/components/PendingLabel.svelte';
  import Feedback from '@/shared/components/Feedback.svelte';
  import { formFields } from '@/shared/form-fields.svelte';
  import { useNotice } from '@/shared/notice';
  import { dark, language, t, type Message } from '@/shared/settings.svelte';
  import {
    editorColors,
    editorPreviewColors,
    editorThemes,
    terminalTheme,
    terminalThemes,
  } from './palettes';
  import {
    fileColumns,
    globalDefaults,
    type BrowserSettings,
    type GlobalSettings,
  } from './model';
  import {
    browserSettings,
    loadSettings,
    resetSettings,
    saveSettings,
  } from './preferences.svelte';
  import SettingsSelect from './SettingsSelect.svelte';
  import ShortcutSettings from './ShortcutSettings.svelte';
  import SecuritySettings from './SecuritySettings.svelte';

  let {
    onclose,
    onfocusreturn,
  }: { onclose: () => void; onfocusreturn: () => void } = $props();
  let open = $state(true);
  const id = $props.id();
  const fields = formFields();
  const notify = useNotice();
  let draft = $state<GlobalSettings>({
    ...structuredClone(globalDefaults),
    browser: $state.snapshot(browserSettings),
  });
  let loading = $state(true),
    pending = $state<'save' | 'reset'>(),
    loadFailed = $state(false);
  const saving = $derived(pending !== undefined);
  let error = $state('');
  let scroll: HTMLDivElement;
  const sections = [
    'page',
    'editor',
    'terminal',
    'files',
    'transfers',
    'shortcuts',
    'agent',
    'server',
    'security',
  ] as const;
  type Section = (typeof sections)[number];
  let active = $state<Section>('page');
  let anchorScroll = -1;
  const editor = $derived(draft.browser.editor);
  const term = $derived(draft.browser.terminal);
  const files = $derived(draft.browser.files);
  const editorPreview = $derived(
    editorPreviewColors(editorColors(draft.browser.editor.palette, dark())),
  );
  const terminalPreview = $derived(
    terminalTheme(draft.browser.terminal.palette, dark()),
  );
  const columns = $derived(
    Object.entries(fileColumns).map(([value, label]) => ({
      value,
      label: t(label),
    })),
  );

  function choices(options: [string, Message][]) {
    return options.map(([value, label]) => ({ value, label: t(label) }));
  }

  onMount(async () => {
    try {
      const current = await loadSettings();
      draft = structuredClone(current);
    } catch (failure) {
      loadFailed = true;
      error = `${t('settingsLoadFailed')} ${(failure as Error).message}`;
    } finally {
      loading = false;
    }
  });

  function sectionFor(section: Section) {
    return scroll.querySelector<HTMLElement>(`#settings-${section}`)!;
  }
  function select(section: Section) {
    scroll.scrollTop = sectionFor(section).offsetTop - 12;
    anchorScroll = scroll.scrollTop;
    active = section;
  }
  function trackSection() {
    if (anchorScroll === scroll.scrollTop) return;
    anchorScroll = -1;
    if (scroll.scrollHeight - scroll.scrollTop - scroll.clientHeight <= 1) {
      active = 'security';
      return;
    }
    const top = scroll.scrollTop + 24;
    for (let i = sections.length - 1; i >= 0; i--)
      if (sectionFor(sections[i]).offsetTop <= top) {
        active = sections[i];
        return;
      }
  }
  async function restoreDefaults() {
    pending = 'reset';
    error = '';
    try {
      draft = structuredClone(await resetSettings());
      fields.clear();
      loadFailed = false;
      notify(t('settingsDefaultsRestored'), 'success');
    } catch (failure) {
      error = `${t('settingsResetFailed')} ${(failure as Error).message}`;
    } finally {
      pending = undefined;
    }
  }
  async function save(event: SubmitEvent) {
    event.preventDefault();
    if (
      loading ||
      saving ||
      loadFailed ||
      !fields.validate(event.currentTarget as HTMLFormElement)
    )
      return;
    pending = 'save';
    error = '';
    try {
      await saveSettings($state.snapshot(draft));
      open = false;
      onclose();
      notify(t('changesSaved'), 'success');
    } catch (failure) {
      error = `${t('settingsSaveFailed')} ${(failure as Error).message}`;
    } finally {
      pending = undefined;
    }
  }
</script>

{#snippet number(
  label: Message,
  value: number,
  update: (value: number) => void,
  min: number,
  max: number,
  step = 1,
  hint?: Message,
  scope = '',
)}
  {@const field = id + '-' + scope + '-' + label}
  <div class="setting-row">
    <div>
      <label for={field}>{t(label)}</label>
      {#if hint}<Feedback
          id={field + '-hint'}
          message={t(hint)}
          tone="info"
          placement="field"
        />{/if}
    </div>
    <div class="form-field">
      <input
        id={field}
        type="number"
        {min}
        {max}
        {step}
        required
        {value}
        {...fields.attrs(field, hint ? field + '-hint' : undefined)}
        oninput={(event) => update(event.currentTarget.valueAsNumber)}
      />
      <Feedback
        id={field + '-feedback'}
        message={fields.message(field)}
        placement="field"
      />
    </div>
  </div>
{/snippet}

{#snippet toggle(
  label: Message,
  checked: boolean,
  update: (value: boolean) => void,
  hint?: Message,
)}
  <div class="setting-row">
    <div>
      {t(label)}{#if hint}<Feedback
          id={id + '-' + label + '-hint'}
          message={t(hint)}
          tone="info"
          placement="field"
        />{/if}
    </div>
    <Switch.Root
      class="ui-switch"
      aria-label={t(label)}
      aria-describedby={hint ? id + '-' + label + '-hint' : undefined}
      {checked}
      onCheckedChange={update}
    >
      <Switch.Thumb class="ui-switch-thumb" />
    </Switch.Root>
  </div>
{/snippet}

{#snippet appearance(
  config: BrowserSettings['editor'] | BrowserSettings['terminal'],
  group: 'editor' | 'terminal',
)}
  {@const themes = group === 'editor' ? editorThemes : terminalThemes}
  {@const font = id + '-font-' + group}
  {@const label = t(
    group === 'editor' ? 'settingsSyntaxPalette' : 'settingsPalette',
  )}
  <div class="setting-row">
    <div>
      {label}<Feedback
        message={t('settingsPaletteHint')}
        tone="info"
        placement="field"
      />
    </div>
    <SettingsSelect
      {label}
      items={Object.entries(themes).map(([value, theme]) => ({
        value,
        label: language() === 'zh' ? theme.nameZh || theme.name : theme.name,
      }))}
      bind:value={config.palette}
    />
  </div>
  <div class="setting-row font-row">
    <label for={font}>{t('settingsFont')}</label>
    <div class="form-field">
      <input
        id={font}
        type="text"
        required
        bind:value={config.font}
        {...fields.attrs(font)}
        spellcheck="false"
        autocomplete="off"
      />
      <Feedback
        id={font + '-feedback'}
        message={fields.message(font)}
        placement="field"
      />
    </div>
  </div>
  {@render number(
    'settingsFontSize',
    config.font_size,
    (value) => (config.font_size = value),
    8,
    32,
    1,
    undefined,
    group,
  )}
  {@render number(
    'settingsLineHeight',
    config.line_height,
    (value) => (config.line_height = value),
    1,
    2,
    0.1,
    undefined,
    group,
  )}
{/snippet}

{#snippet nav(
  section: Section,
  label: Message,
  Icon: typeof Braces | null = null,
)}
  <button
    type="button"
    class:current={active === section}
    aria-current={active === section ? 'location' : undefined}
    onclick={() => select(section)}
  >
    {#if Icon}<Icon size={16} aria-hidden="true" />{/if}{t(label)}
  </button>
{/snippet}

<Dialog.Root
  bind:open
  onOpenChange={(value) => {
    if (!value) onclose();
  }}
>
  <Dialog.Portal>
    <Dialog.Overlay class="dialog-overlay settings-overlay" />
    <Dialog.Content
      class="settings-dialog"
      aria-busy={loading || saving}
      onCloseAutoFocus={(event) => {
        event.preventDefault();
        onfocusreturn();
      }}
      onEscapeKeydown={(event) => {
        if (saving) event.preventDefault();
      }}
      onInteractOutside={(event) => {
        if (saving) event.preventDefault();
      }}
    >
      <header class="settings-heading">
        <Dialog.Title class="dialog-title">{t('settings')}</Dialog.Title>
        <Dialog.Description class="sr-only">
          {t('settingsDescription')}
        </Dialog.Description>
        <Dialog.Close
          class="icon-button"
          aria-label={t('close')}
          disabled={saving}
        >
          <X size={18} />
        </Dialog.Close>
      </header>
      <form
        class="settings-form"
        novalidate
        onsubmit={save}
        oninput={fields.clearInput}
      >
        <div class="settings-body" inert={saving || loading}>
          <nav class="settings-nav" aria-label={t('settings')}>
            {@render nav('page', 'settingsPage', PanelTop)}
            {@render nav('editor', 'settingsEditor', Braces)}
            {@render nav('terminal', 'terminalConnection', SquareTerminal)}
            <button
              type="button"
              class:group-current={active === 'files' || active === 'transfers'}
              onclick={() => select('files')}
            >
              <FolderClosed size={16} aria-hidden="true" />{t('settingsFiles')}
            </button>
            <div class="settings-subnav">
              {@render nav('files', 'fileManager')}
              {@render nav('transfers', 'settingsTransfer')}
            </div>
            {@render nav('shortcuts', 'settingsShortcuts', Keyboard)}
            <button
              type="button"
              class:current={active === 'agent'}
              aria-current={active === 'agent' ? 'location' : undefined}
              onclick={() => select('agent')}
            >
              <Radio size={16} aria-hidden="true" />Agent
            </button>
            {@render nav('server', 'settingsServer', Server)}
            {@render nav('security', 'security', Shield)}
          </nav>
          <div
            class="settings-scroll"
            bind:this={scroll}
            onscroll={trackSection}
          >
            <section id="settings-page" aria-labelledby="page-heading">
              <h2 id="page-heading">{t('settingsPage')}</h2>
              <div class="setting-row">
                <label for={id + '-page-title'}>{t('settingsPageTitle')}</label>
                <input
                  id={id + '-page-title'}
                  type="text"
                  placeholder={globalDefaults.browser.title}
                  bind:value={draft.browser.title}
                />
              </div>
            </section>
            <section id="settings-editor" aria-labelledby="editor-heading">
              <h2 id="editor-heading">{t('settingsEditor')}</h2>
              <pre
                class="editor-preview"
                style:font-family={editor.font}
                style:font-size={editor.font_size + 'px'}
                style:line-height={editor.line_height}
                style:color={editorPreview.foreground}
                aria-hidden="true"><span
                  style:color={editorPreview.comment.color}
                  style:font-style={editorPreview.comment.fontStyle}
                  >// config.ts</span
                >{'\n'}<span
                  style:color={editorPreview.keyword.color}
                  style:font-weight={editorPreview.keyword.fontWeight}
                  >const</span
                > <span style:color={editorPreview.name.color}>timeout</span
                > = <span style:color={editorPreview.number.color}>30</span
                >;{'\n'}<span
                  style:color={editorPreview.keyword.color}
                  style:font-weight={editorPreview.keyword.fontWeight}
                  >const</span
                > <span style:color={editorPreview.name.color}>host</span
                > = <span style:color={editorPreview.string.color}
                  >'localhost'</span
                >;</pre>
              {@render appearance(editor, 'editor')}
              {@render toggle(
                'showLineNumbers',
                editor.line_numbers,
                (value) => (editor.line_numbers = value),
              )}
              {@render toggle(
                'wordWrap',
                editor.word_wrap,
                (value) => (editor.word_wrap = value),
              )}
              {@render number(
                'settingsTabWidth',
                editor.tab_width,
                (value) => (editor.tab_width = value),
                1,
                8,
              )}
              <div class="setting-row">
                <span>{t('settingsIndentation')}</span>
                <SettingsSelect
                  label={t('settingsIndentation')}
                  items={choices([
                    ['spaces', 'settingsSpaces'],
                    ['tabs', 'settingsTabs'],
                  ])}
                  bind:value={
                    () => editor.indentation,
                    (value) =>
                      (editor.indentation = value as typeof editor.indentation)
                  }
                />
              </div>
              {@render number(
                'settingsPreviewLines',
                editor.preview_lines,
                (value) => (editor.preview_lines = value),
                1,
                10000,
                1,
                'settingsPreviewLinesHint',
              )}
              {@render toggle(
                'settingsAutoSave',
                editor.auto_save,
                (value) => (editor.auto_save = value),
                'settingsAutoSaveHint',
              )}
            </section>
            <section id="settings-terminal" aria-labelledby="terminal-heading">
              <h2 id="terminal-heading">{t('terminalConnection')}</h2>
              <pre
                class="terminal-preview"
                style:font-family={term.font}
                style:font-size={term.font_size + 'px'}
                style:line-height={term.line_height}
                style:color={terminalPreview.foreground}
                aria-hidden="true"><span style:color={terminalPreview.green}
                  >probex@node</span
                >:~$ ls{'\n'}<span style:color={terminalPreview.blue}
                  >config/</span
                >  <span style:color={terminalPreview.cyan}>current</span
                >  README.md</pre>
              {@render appearance(term, 'terminal')}
              <div class="setting-row">
                <span>{t('settingsCursor')}</span>
                <SettingsSelect
                  label={t('settingsCursor')}
                  items={choices([
                    ['block', 'settingsCursorBlock'],
                    ['bar', 'settingsCursorBar'],
                    ['underline', 'settingsCursorUnderline'],
                  ])}
                  bind:value={
                    () => term.cursor_style,
                    (value) =>
                      (term.cursor_style = value as typeof term.cursor_style)
                  }
                />
              </div>
              {@render toggle(
                'settingsCursorBlink',
                term.cursor_blink,
                (value) => (term.cursor_blink = value),
              )}
              {@render toggle(
                'settingsConfirmPaste',
                term.confirm_paste,
                (value) => (term.confirm_paste = value),
              )}
            </section>
            <section id="settings-files" aria-labelledby="files-heading">
              <h2 id="files-heading">{t('fileManager')}</h2>
              {@render toggle(
                'showHidden',
                files.hidden,
                (value) => (files.hidden = value),
              )}
              {@render toggle(
                'settingsDirectoriesFirst',
                files.directories_first,
                (value) => (files.directories_first = value),
              )}
              <div class="setting-row">
                <span>{t('settingsFileColumns')}</span>
                <SettingsSelect
                  label={t('settingsFileColumns')}
                  items={columns}
                  bind:value={files.columns}
                />
              </div>
              <div class="setting-row">
                <span>{t('settingsSort')}</span>
                <SettingsSelect
                  label={t('settingsSort')}
                  items={[{ value: 'name', label: t('fileName') }, ...columns]}
                  bind:value={files.sort}
                />
              </div>
              <div class="setting-row">
                <span>{t('settingsOrder')}</span>
                <SettingsSelect
                  label={t('settingsOrder')}
                  items={choices([
                    ['asc', 'settingsAscending'],
                    ['desc', 'settingsDescending'],
                  ])}
                  bind:value={
                    () => files.order,
                    (value) => (files.order = value as typeof files.order)
                  }
                />
              </div>
              {@render number(
                'settingsRowHeight',
                files.row_height,
                (value) => (files.row_height = value),
                24,
                44,
              )}
            </section>
            <section
              id="settings-transfers"
              aria-labelledby="transfers-heading"
            >
              <h2 id="transfers-heading">{t('settingsTransfer')}</h2>
              <div class="setting-row">
                <span>{t('settingsConflict')}</span>
                <SettingsSelect
                  label={t('settingsConflict')}
                  items={choices([
                    ['ask', 'settingsAsk'],
                    ['skip', 'settingsSkip'],
                    ['replace', 'settingsReplace'],
                  ])}
                  bind:value={
                    () => draft.browser.transfers.conflict,
                    (value) =>
                      (draft.browser.transfers.conflict =
                        value as BrowserSettings['transfers']['conflict'])
                  }
                />
              </div>
            </section>
            <section
              id="settings-shortcuts"
              aria-labelledby="shortcuts-heading"
            >
              <h2 id="shortcuts-heading">{t('settingsShortcuts')}</h2>
              <ShortcutSettings bind:value={draft.browser.shortcuts} />
            </section>
            <section id="settings-agent" aria-labelledby="agent-heading">
              <h2 id="agent-heading">Agent</h2>
              <p class="settings-note">{t('settingsAllNodes')}</p>
              {@render number(
                'settingsReportInterval',
                draft.agent.report_interval,
                (value) => (draft.agent.report_interval = value),
                5,
                3600,
                1,
                'settingsReportHint',
              )}
            </section>
            <section id="settings-server" aria-labelledby="server-heading">
              <h2 id="server-heading">{t('settingsServer')}</h2>
              <p class="settings-note">{t('settingsMockPolicy')}</p>
              {@render number(
                'settingsCommandTimeout',
                draft.server.command_timeout,
                (value) => (draft.server.command_timeout = value),
                1,
                86400,
              )}
              {@render number(
                'settingsHistoryDays',
                draft.server.command_history_days,
                (value) => (draft.server.command_history_days = value),
                0,
                3650,
                1,
                'settingsHistoryHint',
              )}
              {@render number(
                'settingsSessionHours',
                draft.server.session_hours,
                (value) => (draft.server.session_hours = value),
                1,
                480,
              )}
            </section>
            <section id="settings-security" aria-labelledby="security-heading">
              <h2 id="security-heading">{t('security')}</h2>
              <SecuritySettings />
            </section>
          </div>
        </div>
        <footer class="settings-footer">
          <Feedback message={error} />
          <Dialog.Close class="quiet-button" disabled={saving}>
            {t('cancel')}
          </Dialog.Close>
          <button
            class="quiet-button"
            type="button"
            disabled={loading || saving}
            onclick={restoreDefaults}
          >
            {#if pending === 'reset'}<PendingLabel />{:else}{t(
                'settingsReset',
              )}{/if}
          </button>
          <button
            class="primary-button"
            type="submit"
            disabled={loading || saving || loadFailed}
          >
            {#if pending === 'save'}<PendingLabel />{:else}{t('save')}{/if}
          </button>
        </footer>
      </form>
    </Dialog.Content>
  </Dialog.Portal>
</Dialog.Root>

<style>
  :global(.settings-dialog) {
    --settings-control-height: 24px;
    position: fixed;
    z-index: 110;
    inset: 50% auto auto 50%;
    transform: translate(-50%, -50%);
    display: flex;
    flex-direction: column;
    width: min(860px, calc(100vw - 32px));
    height: min(720px, calc(100dvh - 32px));
    border: 1px solid var(--border);
    border-radius: 12px;
    background: var(--surface);
    color: var(--text);
    box-shadow: 0 20px 80px #0003;
    outline: none;
    overflow: hidden;
  }
  :global(.settings-overlay) {
    z-index: 109;
  }
  .settings-heading,
  .settings-footer {
    flex: none;
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 8px 16px;
  }
  .settings-heading {
    justify-content: space-between;
    border-bottom: 1px solid var(--border);
  }
  .settings-heading :global(.dialog-title) {
    font-size: 16px;
  }
  .settings-footer {
    flex-wrap: wrap;
    justify-content: flex-end;
    border-top: 1px solid var(--border);
  }
  .settings-footer :global(.quiet-button),
  .settings-footer :global(.primary-button) {
    min-height: var(--settings-control-height);
    padding: 3px 10px;
  }
  .settings-footer :global(.feedback) {
    margin-right: auto;
    font-size: 12px;
  }
  .settings-form,
  .settings-body {
    display: flex;
    flex: 1;
    min-height: 0;
  }
  .settings-form {
    flex-direction: column;
  }
  .settings-nav {
    flex: 0 0 160px;
    padding: 8px;
    background: var(--bg);
    border-right: 1px solid var(--border);
    overflow-y: auto;
  }
  .settings-nav button {
    display: flex;
    align-items: center;
    gap: 6px;
    width: 100%;
    text-align: left;
    font-size: 13px;
    padding: 4px 8px;
    min-height: 30px;
    border-radius: 6px;
  }
  .settings-nav button:hover {
    background: var(--surface-hover);
  }
  .settings-nav button.current {
    background: var(--accent-soft);
    font-weight: 600;
  }
  .settings-nav .group-current {
    font-weight: 600;
  }
  .settings-subnav {
    margin: 0 0 4px 18px;
    border-left: 1px solid var(--border);
    padding-left: 5px;
  }
  .settings-subnav button {
    min-height: 26px;
  }
  .settings-scroll {
    flex: 1;
    min-width: 0;
    position: relative;
    overflow-y: auto;
    overscroll-behavior: contain;
    padding: 0 18px;
  }
  section {
    padding: 12px 0 9px;
  }
  section + section {
    border-top: 1px solid var(--border);
  }
  h2 {
    margin: 0 0 7px;
    font-size: 15px;
    font-weight: 650;
  }
  .settings-note {
    color: var(--muted);
    font-size: 12px;
    margin: 0 0 5px;
  }
  .setting-row,
  #settings-security :global(.setting-row) {
    display: grid;
    align-items: center;
    grid-template-columns: minmax(0, 1fr) minmax(92px, 182px);
    gap: 10px;
    font-size: 13px;
    min-height: 34px;
    padding: 3px 0;
    border-bottom: 1px solid var(--border);
  }
  .setting-row:last-child,
  #settings-security :global(.setting-row:last-child) {
    border-bottom: 0;
  }
  #settings-security :global(.setting-row) {
    grid-template-columns: minmax(0, 1fr) auto;
  }
  #settings-security :global(.quiet-button) {
    justify-self: start;
    min-height: var(--settings-control-height);
    padding: 3px 10px;
  }
  .setting-row:has(.form-field > :global(.feedback)) {
    padding-bottom: 8px;
  }
  .setting-row input {
    width: 100%;
    min-width: 0;
    min-height: var(--settings-control-height);
    border: 1px solid var(--border);
    border-radius: 5px;
    padding: 2px 7px;
    font: inherit;
    color: var(--text);
    background: var(--surface);
  }
  .setting-row input[type='number'] {
    appearance: textfield;
  }
  .setting-row input::-webkit-inner-spin-button,
  .setting-row input::-webkit-outer-spin-button {
    appearance: none;
  }
  .setting-row :global(.ui-switch) {
    justify-self: end;
  }
  .font-row {
    grid-template-columns: minmax(0, 1fr) minmax(96px, 65%);
  }
  pre {
    margin: 0 0 7px;
    padding: 6px 8px;
    overflow-x: auto;
    border: 1px solid var(--border);
    border-radius: 6px;
  }
  .editor-preview {
    background: var(--surface);
  }
  .terminal-preview {
    background: var(--terminal);
  }
  @media (max-width: 620px) {
    :global(.settings-dialog) {
      --settings-control-height: 30px;
      width: calc(100vw - 16px);
      height: calc(100dvh - 16px);
    }
    .settings-nav {
      flex-basis: 108px;
      padding-inline: 5px;
    }
    .settings-nav button {
      gap: 4px;
      padding-inline: 5px;
      font-size: 12px;
    }
    .settings-subnav {
      margin-left: 6px;
    }
    .settings-scroll {
      padding-inline: 11px;
    }
    .setting-row {
      grid-template-columns: minmax(0, 1fr) minmax(64px, 40%);
      gap: 6px;
    }
    .settings-heading,
    .settings-footer {
      padding-inline: 11px;
    }
  }
  @media (max-width: 430px) {
    .setting-row {
      grid-template-columns: minmax(0, 1fr) 38px;
    }
    .setting-row:has(input, :global(.settings-select)) {
      grid-template-columns: 1fr;
      gap: 5px;
    }
  }
</style>
