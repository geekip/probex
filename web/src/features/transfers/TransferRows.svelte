<script module lang="ts">
  import type { Transfer } from '@/features/transfers/store.svelte';
  import type { Message } from '@/shared/settings.svelte';

  export const transferStatusLabels = {
    running: 'transferring',
    queued: 'transferQueued',
    paused: 'transferPaused',
    failed: 'transferFailed',
    completed: 'transferCompleted',
    browser: 'transferBrowserDownload',
  } as const satisfies Record<Transfer['state'], Message>;

  export const transferTypeLabels = {
    upload: 'upload',
    download: 'download',
  } as const;

  export function transferType(task: Transfer) {
    return task.downloadPath ? 'download' : 'upload';
  }
</script>

<script lang="ts">
  import { SvelteMap } from 'svelte/reactivity';
  import { Tooltip } from 'bits-ui';
  import {
    Pause,
    Play,
    RotateCw,
    X,
    Check,
    LoaderCircle,
  } from '@lucide/svelte';
  import type { Transfers } from '@/features/transfers/store.svelte';
  import { t, bytes } from '@/shared/settings.svelte';
  import { remoteJoin } from '@/features/files/api';
  let {
    items,
    manager,
    disabled,
  }: { items: Transfer[]; manager: Transfers; disabled: boolean } = $props();
  const tooltip = Tooltip.createTether<Transfer>();
  function fileName(task: Transfer) {
    return task.relative.slice(task.relative.lastIndexOf('/') + 1);
  }
  type Action = 'resume' | 'restart' | 'cancel';
  const pending = new SvelteMap<number, Action>();
  async function act(item: Transfer, action: Action) {
    if (disabled || pending.has(item.id)) return;
    pending.set(item.id, action);
    try {
      await manager[action](item);
    } finally {
      pending.delete(item.id);
    }
  }
</script>

<Tooltip.Provider>
  <div class="transfer-table-scroll" hidden={!items.length}>
    <table class="transfer-table">
      <thead>
        <tr>
          <th>{t('fileName')}</th><th>{t('node')}</th><th class="transfer-type">
            {t('fileType')}
          </th><th>
            {t('transferStatus')}
          </th><th>
            {t('fileSize')}
          </th><th>{t('actions')}</th>
        </tr>
      </thead>
      <tbody>
        {#each items as item (item.id)}
          {@const action = pending.get(item.id)}<tr
            data-transfer={item.id}
            data-state={item.state}
            aria-busy={!!action}
          >
            <td>
              <Tooltip.Trigger
                tether={tooltip}
                payload={item}
                class="transfer-name"
              >
                {fileName(item)}
              </Tooltip.Trigger>{#if item.error}<small class="transfer-error">
                  {item.error}
                </small>{/if}
            </td>
            <td class="transfer-node" title={item.nodeName}>{item.nodeName}</td>
            <td>{t(transferTypeLabels[transferType(item)])}</td><td>
              {t(transferStatusLabels[item.state])}
            </td><td class="transfer-size">
              {#if item.state === 'browser'}
                <span>{bytes(item.size)}</span>
              {:else if item.copyFrom && item.state === 'running'}
                <progress aria-label={t('transferring')}></progress>
              {:else}
                <span>
                  {bytes(item.offset)} / {bytes(item.size)}
                </span><progress
                  max={item.size || 1}
                  value={item.size
                    ? item.offset
                    : item.state === 'completed'
                      ? 1
                      : 0}
                ></progress>
              {/if}
            </td>
            <td>
              <div class="transfer-actions">
                {#if item.state === 'paused'}<button
                    class="icon-button"
                    aria-label={t('resumeTransfer')}
                    title={t('resumeTransfer')}
                    disabled={disabled || !!action}
                    onclick={() => act(item, 'resume')}
                  >
                    {#if action === 'resume'}<LoaderCircle
                        class="spin"
                        size={14}
                      />{:else}<Play size={14} />{/if}
                  </button>
                {:else if (item.state === 'running' && !item.copyFrom) || item.state === 'queued'}<button
                    class="icon-button"
                    aria-label={t('pauseTransfer')}
                    title={t('pauseTransfer')}
                    disabled={disabled || !!action}
                    onclick={() => manager.pause(item)}
                  >
                    <Pause size={14} />
                  </button>
                {:else if item.state === 'failed'}<button
                    class="icon-button"
                    aria-label={t('restartTransfer')}
                    title={t('restartTransfer')}
                    disabled={disabled || !!action}
                    onclick={() => act(item, 'restart')}
                  >
                    {#if action === 'restart'}<LoaderCircle
                        class="spin"
                        size={14}
                      />{:else}<RotateCw size={14} />{/if}
                  </button>
                {:else if item.state === 'completed'}<Check size={14} />{/if}
                <button
                  class="icon-button"
                  aria-label={t(
                    item.state === 'completed' || item.state === 'browser'
                      ? 'removeTransfer'
                      : 'cancelTransfer',
                  )}
                  title={t(
                    item.state === 'completed' || item.state === 'browser'
                      ? 'removeTransfer'
                      : 'cancelTransfer',
                  )}
                  disabled={disabled || !!action}
                  onclick={() => act(item, 'cancel')}
                >
                  {#if action === 'cancel'}<LoaderCircle
                      class="spin"
                      size={14}
                    />{:else}<X size={14} />{/if}
                </button>
              </div>
            </td>
          </tr>{/each}
      </tbody>
    </table>
  </div>
  <Tooltip.Root tether={tooltip}>
    {#snippet children({ payload: item })}
      {#if item}
        {@const name = fileName(item)}
        {@const type = t(transferTypeLabels[transferType(item)])}
        {@const source = item.downloadPath
          ? item.nodeName + ':' + item.downloadPath
          : item.copyFrom
            ? item.copyFrom.name + ':' + item.copyFrom.path
            : t('transferLocal') + ': ' + item.relative}
        {@const destination = item.downloadPath
          ? t('transferLocalDownload') + ': ' + name
          : item.nodeName +
            ':' +
            (item.destinationPath ??
              remoteJoin(item.target, item.relative, item.windows))}
        <Tooltip.Portal>
          <Tooltip.Content
            class="transfer-tooltip"
            role="tooltip"
            sideOffset={6}
            collisionPadding={8}
          >
            <dl>
              <dt>{t('fileName')}</dt>
              <dd>{name}</dd>
              <dt>{t('transferType')}</dt>
              <dd>{type}</dd>
              <dt>{t('transferSource')}</dt>
              <dd>{source}</dd>
              <dt>{t('transferDestination')}</dt>
              <dd>{destination}</dd>
            </dl>
          </Tooltip.Content>
        </Tooltip.Portal>
      {/if}
    {/snippet}
  </Tooltip.Root>
</Tooltip.Provider>
