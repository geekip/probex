<script lang="ts">
  import { onMount } from 'svelte';
  import { Checkbox, Dialog } from 'bits-ui';
  import { Check } from '@lucide/svelte';
  import PendingLabel from '@/shared/components/PendingLabel.svelte';
  import Feedback from '@/shared/components/Feedback.svelte';
  import { useNotice } from '@/shared/notice';
  import { t, type Message } from '@/shared/settings.svelte';
  import type { FileEntry } from './api';
  import { fileMetadata } from './directory';
  import PermissionPrincipal from './PermissionPrincipal.svelte';
  import {
    formatMode,
    parseMode,
    principalLabel,
    type FilePermissions,
    type Principal,
  } from './permissions';
  import { exchangeFile } from './stream';

  let {
    entry,
    node,
    windows,
    session,
    onclose,
  }: {
    entry: FileEntry;
    node: string;
    windows: boolean;
    session: () => Promise<string>;
    onclose: () => void;
  } = $props();
  const id = $props.id();
  const notify = useNotice();
  let details = $state.raw<FilePermissions | null>(null);
  let user = $state(''),
    group = $state(''),
    octal = $state(''),
    rwx = $state('');
  let mode = $state(0),
    recurse = $state(false),
    busy = $state(false);
  let open = $state(true),
    error = $state('');
  const disabled = $derived(!details?.editable || busy);
  const directory = $derived(details?.directory ?? entry.type === 'directory');
  const invalidOctal = $derived(!/^[0-7]{1,4}$/.test(octal));
  const invalidRwx = $derived(parseMode(rwx) === undefined);
  const permissions = [
    ['permissionUser', 'permissionSetUID'],
    ['permissionGroup', 'permissionSetGID'],
    ['permissionOther', 'permissionSticky'],
  ] satisfies [Message, Message][];
  const rightLabels = [
    'permissionRead',
    'permissionWrite',
    'permissionExecute',
  ] satisfies Message[];

  function setMode(value: number) {
    mode = value;
    octal = value.toString(8).padStart(4, '0');
    rwx = formatMode(value);
  }

  function editOctal(value: string) {
    octal = value;
    if (!/^[0-7]{1,4}$/.test(value)) return;
    mode = parseInt(value, 8);
    rwx = formatMode(mode);
  }

  function editRwx(value: string) {
    rwx = value;
    const parsed = parseMode(value);
    if (parsed === undefined) return;
    mode = parsed;
    octal = mode.toString(8).padStart(4, '0');
  }

  function changedAccount(
    input: string,
    initial: Principal,
    accounts: Principal[] = [],
  ) {
    const name = input.trim();
    if (name === principalLabel(initial)) return undefined;
    return (
      accounts.find((account) => principalLabel(account) === name)?.id ?? name
    );
  }

  onMount(() => {
    const request = new AbortController();
    void (async () => {
      try {
        const result = await fileMetadata<FilePermissions>(
          node,
          { op: 'permissions.get', path: entry.path },
          await session(),
          request.signal,
        );
        user = principalLabel(result.user);
        group = principalLabel(result.group);
        if (result.mode !== undefined) setMode(result.mode);
        details = result;
      } catch (failure) {
        if (!request.signal.aborted) error = (failure as Error).message;
      }
    })();
    return () => request.abort();
  });

  async function save(event: SubmitEvent) {
    event.preventDefault();
    if (
      !details?.editable ||
      busy ||
      invalidOctal ||
      invalidRwx ||
      !user.trim() ||
      !group.trim()
    )
      return;
    const owner = changedAccount(user, details.user, details.users);
    const fileGroup = changedAccount(group, details.group, details.groups);
    if (!owner && !fileGroup && mode === details.mode && !recurse) {
      onclose();
      return;
    }
    busy = true;
    error = '';
    try {
      await exchangeFile(
        node,
        {
          op: 'permissions.set',
          path: entry.path,
          permissions: {
            user: owner,
            group: fileGroup,
            mode: mode !== details.mode || recurse ? mode : undefined,
          },
          recursive: recurse || undefined,
        },
        { owner: await session() },
      );
      onclose();
      notify(t('changesSaved'), 'success');
    } catch (failure) {
      error = (failure as Error).message;
    } finally {
      busy = false;
    }
  }

  function windowsRights(mask: number) {
    if ((mask & 0x1f01ff) === 0x1f01ff || mask & 0x10000000)
      return t('permissionFullControl');
    const rights = [
      [0x80000001, 'permissionRead'],
      [0x40000006, 'permissionWrite'],
      [0x20000020, 'permissionExecute'],
      [0x00010000, 'permissionDelete'],
      [0x00040000, 'permissionChangeACL'],
      [0x00080000, 'permissionChangeOwner'],
    ] satisfies [number, Message][];
    return (
      rights
        .filter(([flag]) => mask & flag)
        .map(([, label]) => t(label))
        .join(' / ') || t('permissionSpecial')
    );
  }
</script>

{#snippet checkbox(label: Message, mask: number)}
  <label class="permission-check">
    <Checkbox.Root
      type="button"
      class="permission-checkbox"
      aria-label={t(label)}
      checked={Boolean(mode & mask)}
      {disabled}
      onCheckedChange={(checked) =>
        setMode(checked ? mode | mask : mode & ~mask)}
    >
      {#if mode & mask}<Check size={12} aria-hidden="true" />{/if}
    </Checkbox.Root>
    {t(label)}
  </label>
{/snippet}

<Dialog.Root
  bind:open
  onOpenChange={(value) => {
    if (!value) onclose();
  }}
>
  <Dialog.Portal>
    <Dialog.Overlay class="dialog-overlay" />
    <Dialog.Content
      class="join-dialog permission-dialog"
      aria-busy={busy || (!details && !error)}
      aria-describedby={windows ? id + '-description' : id + '-path'}
      onInteractOutside={(event) => {
        if (busy) event.preventDefault();
      }}
      onEscapeKeydown={(event) => {
        if (busy) event.preventDefault();
      }}
    >
      <div class="dialog-heading">
        <div>
          <Dialog.Title class="dialog-title">
            {t('managePermissions')}
          </Dialog.Title>
          <p id={id + '-path'} class="dialog-description">{entry.path}</p>
          {#if windows}
            <Dialog.Description
              id={id + '-description'}
              class="dialog-description"
            >
              {t('windowsPermissionsReadOnly')}
            </Dialog.Description>
          {/if}
        </div>
      </div>
      <form class="join-content permission-form" onsubmit={save}>
        {#if details}
          <div class="permission-identities">
            <div>
              <label for={id + '-user'}>{t('permissionUser')}</label>
              {#if windows}
                <input id={id + '-user'} value={user} readonly />
              {:else}
                <PermissionPrincipal
                  id={id + '-user'}
                  label={t('permissionUser')}
                  accounts={details.users ?? []}
                  bind:value={user}
                  {disabled}
                />
              {/if}
            </div>
            <div>
              <label for={id + '-group'}>{t('permissionGroup')}</label>
              {#if windows}
                <input id={id + '-group'} value={group} readonly />
              {:else}
                <PermissionPrincipal
                  id={id + '-group'}
                  label={t('permissionGroup')}
                  accounts={details.groups ?? []}
                  bind:value={group}
                  {disabled}
                />
              {/if}
            </div>
          </div>
          <div class="permission-section">
            {#if windows}
              <strong>{t('permissionACL')}</strong>
              {#if details.rules?.length}
                <ul class="permission-acl">
                  {#each details.rules as rule}
                    <li title={'0x' + rule.mask.toString(16).padStart(8, '0')}>
                      <span>
                        {rule.principal
                          ? principalLabel(rule.principal)
                          : t('permissionSpecial')}
                      </span>
                      <span>
                        {rule.type === 0
                          ? t('permissionAllow')
                          : rule.type === 1
                            ? t('permissionDeny')
                            : `ACE ${rule.type}`}
                        · {windowsRights(rule.mask)}
                        {#if rule.flags & 16}
                          · {t('permissionInherited')}{/if}
                        {#if rule.flags & 8}
                          · {t('permissionChildrenOnly')}{/if}
                      </span>
                    </li>
                  {/each}
                </ul>
              {:else}
                <p>
                  {t(
                    details.unrestricted
                      ? 'permissionUnrestricted'
                      : 'permissionNoEntries',
                  )}
                </p>
              {/if}
            {:else}
              <div class="permission-modes">
                <strong>{t('permissionMode')}</strong>
                <div class="form-field">
                  <label for={id + '-octal'}>{t('permissionOctal')}</label>
                  <input
                    id={id + '-octal'}
                    value={octal}
                    {disabled}
                    inputmode="numeric"
                    autocomplete="off"
                    maxlength={4}
                    aria-invalid={invalidOctal}
                    aria-describedby={invalidOctal
                      ? id + '-octal-feedback'
                      : undefined}
                    oninput={(event) => editOctal(event.currentTarget.value)}
                    onblur={() => {
                      if (!invalidOctal)
                        octal = mode.toString(8).padStart(4, '0');
                    }}
                  />
                  {#if invalidOctal}
                    <Feedback
                      id={id + '-octal-feedback'}
                      message={t('permissionOctalInvalid')}
                      placement="field"
                    />
                  {/if}
                </div>
                <div class="form-field">
                  <label for={id + '-rwx'}>rwx</label>
                  <input
                    id={id + '-rwx'}
                    value={rwx}
                    {disabled}
                    spellcheck={false}
                    autocomplete="off"
                    maxlength={10}
                    aria-invalid={invalidRwx}
                    aria-describedby={invalidRwx
                      ? id + '-rwx-feedback'
                      : undefined}
                    oninput={(event) => editRwx(event.currentTarget.value)}
                    onblur={() => {
                      if (!invalidRwx) rwx = formatMode(mode);
                    }}
                  />
                  {#if invalidRwx}
                    <Feedback
                      id={id + '-rwx-feedback'}
                      message={t('permissionRwxInvalid')}
                      placement="field"
                    />
                  {/if}
                </div>
              </div>
              {#each permissions as [label, special], row (label)}
                <div
                  class="permission-matrix"
                  role="group"
                  aria-label={t(label)}
                >
                  <span>{t(label)}</span>
                  {#each rightLabels as right, index (right)}
                    {@render checkbox(right, 1 << (8 - 3 * row - index))}
                  {/each}
                  {@render checkbox(special, 0o4000 >> row)}
                </div>
              {/each}
            {/if}
          </div>
          {#if directory}
            <div class="permission-section">
              <label class="permission-check">
                <Checkbox.Root
                  type="button"
                  class="permission-checkbox"
                  aria-label={t('permissionRecursive')}
                  bind:checked={recurse}
                  {disabled}
                >
                  {#if recurse}<Check size={12} aria-hidden="true" />{/if}
                </Checkbox.Root>
                {t('permissionRecursive')}
              </label>
            </div>
          {/if}
        {:else if !error}
          <p role="status">{t('loading')}</p>
        {/if}
        <Feedback message={error} />
        <div class="dialog-actions">
          <button
            type="button"
            class="quiet-button"
            disabled={busy}
            onclick={onclose}
          >
            {t(windows || details?.editable === false ? 'close' : 'cancel')}
          </button>
          {#if !windows && details?.editable !== false}
            <button
              class="primary-button"
              disabled={disabled ||
                invalidOctal ||
                invalidRwx ||
                !user.trim() ||
                !group.trim()}
            >
              {#if busy}<PendingLabel />{:else}{t('save')}{/if}
            </button>
          {/if}
        </div>
      </form>
    </Dialog.Content>
  </Dialog.Portal>
</Dialog.Root>

<style>
  .dialog-heading {
    padding: 16px 20px;
  }
  .dialog-heading :global(.dialog-description) {
    margin: 4px 0 0;
  }
  .permission-form {
    padding: 12px 20px 16px;
  }
  .permission-form :global(label) {
    margin: 0 0 4px;
  }
  .permission-form :global(input) {
    padding: 6px 8px;
    min-width: 0;
  }
  .permission-form :global(.dialog-actions) {
    margin-top: 14px;
  }
  .permission-identities,
  .permission-modes {
    display: grid;
    gap: 8px;
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .permission-section {
    padding-top: 12px;
    border-top: 1px solid var(--border);
    margin-top: 12px;
    font-size: 13px;
  }
  .permission-modes {
    grid-template-columns: minmax(0, 1fr) minmax(0, 1fr) minmax(0, 2fr);
    align-items: start;
    margin-bottom: 8px;
  }
  .permission-modes input {
    font-family: monospace;
  }
  .permission-modes > strong {
    margin-top: 20px;
  }
  .permission-matrix {
    display: grid;
    grid-template-columns: minmax(0, 1fr) repeat(3, minmax(0, 0.9fr)) minmax(
        0,
        1.45fr
      );
    align-items: center;
    gap: 4px;
    min-height: 30px;
  }
  .permission-form .permission-check {
    display: flex;
    align-items: center;
    gap: 4px;
    margin: 0;
    color: var(--text);
  }
  .permission-check :global(.permission-checkbox) {
    display: inline-grid;
    place-items: center;
    flex: none;
    width: 16px;
    height: 16px;
    padding: 0;
    border: 1px solid var(--border);
    border-radius: 4px;
    background: var(--surface);
  }
  .permission-check :global(.permission-checkbox[data-state='checked']) {
    background: var(--text);
    color: var(--surface);
  }
  .permission-acl {
    list-style: none;
    padding: 0;
    margin: 4px 0 0;
  }
  .permission-acl li {
    display: grid;
    grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
    gap: 8px;
    padding: 4px 0;
    overflow-wrap: anywhere;
  }
  .permission-acl li + li {
    border-top: 1px solid var(--border);
  }
</style>
