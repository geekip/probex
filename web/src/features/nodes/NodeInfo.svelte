<script lang="ts">
  import type { Snippet } from 'svelte';
  import Feedback from '@/shared/components/Feedback.svelte';
  import { rpc } from '@/shared/rpc';
  import { reconcileRows, updateFields } from '@/shared/update-fields';
  import { useWorkspace } from '@/shared/workspace.svelte';
  import { Cpu, Server, History, Trash2 } from '@lucide/svelte';
  import { ApiError, output } from '@/shared/api';
  import type { Node, Command } from '@/features/nodes/types';
  import { t, bytes, date } from '@/shared/settings.svelte';
  import type { Confirmation } from '@/shared/components/ConfirmDialog.svelte';
  let {
    node,
    active,
    paused,
    onerror,
    onrequestconfirm,
    actions,
  }: {
    node: Node;
    active: boolean;
    paused: boolean;
    onerror: (message: string) => void;
    onrequestconfirm: (request: Confirmation) => void;
    actions: Snippet;
  } = $props();
  const workspace = useWorkspace();
  const nodeID = $derived(node.id);
  let records = $state<Command[]>([]);
  let result = $state<Command | null>(null);
  let selected = $state('');
  let hasMore = $state(true);
  let loadingMore = $state(false);
  let moreFailed = $state(false);
  let sentinel = $state<HTMLDivElement>();
  let refreshing = $state(false);
  let refreshQueued = false;
  const changedRecords = new Set<string>();
  let outputTimer: ReturnType<typeof setTimeout> | undefined;
  let resultRequest = 0;
  let controller = new AbortController();
  const pending = () =>
    result?.status === 'queued' || result?.status === 'running';
  function mergeRecord(record: Command) {
    const current = records.find((item) => item.id === record.id);
    if (!current) return record;
    updateFields(current, record);
    return current;
  }
  function removeRecord(id: string) {
    const index = records.findIndex((item) => item.id === id);
    if (index >= 0) records.splice(index, 1);
    if (selected === id) {
      result = null;
      selected = '';
    }
  }
  async function readHistory(signal: AbortSignal) {
    const known = new Set(records.map((record) => record.id));
    const newer: Command[] = [];
    let page: Command[];
    do {
      page = await rpc<Command[]>('commands.history', {
        node: nodeID,
        params: { offset: newer.length },
        signal,
      });
      newer.push(...page);
    } while (
      !signal.aborted &&
      known.size &&
      page.length === 20 &&
      !page.some((record) => known.has(record.id))
    );
    if (signal.aborted) return;
    const fresh = new Map(newer.map((record) => [record.id, record]));
    if (!records.length) hasMore = page.length === 20;
    if (page.length < 20) hasMore = false;
    records = reconcileRows(
      records,
      [
        ...fresh.values(),
        ...(page.length < 20
          ? []
          : records.filter((record) => !fresh.has(record.id))),
      ],
      (record) => record.id,
    );
    if (selected && !records.some((record) => record.id === selected))
      removeRecord(selected);
    if (selected && (!result || pending())) await readResult(selected, signal);
  }
  async function readChanged(id: string, signal: AbortSignal) {
    try {
      if (id === selected) {
        await readResult(id, signal);
      } else {
        const record = await rpc<Command>('commands.summary', {
          node: nodeID,
          target: id,
          signal,
        });
        if (signal.aborted || mergeRecord(record) !== record) return;
        const at = records.findIndex(
          (item) =>
            Date.parse(item.created_at) <= Date.parse(record.created_at),
        );
        records.splice(at < 0 ? records.length : at, 0, record);
      }
    } catch (error) {
      if (signal.aborted) return;
      if (error instanceof ApiError && error.status === 404) removeRecord(id);
      else onerror((error as Error).message);
    }
  }
  async function refresh(id?: string) {
    if (!active) return;
    if (id) changedRecords.add(id);
    else refreshQueued = true;
    await drainChanges();
  }
  async function drainChanges() {
    if (!active || refreshing || loadingMore) return;
    const signal = controller.signal;
    refreshing = true;
    try {
      while (!signal.aborted && (refreshQueued || changedRecords.size)) {
        if (refreshQueued) {
          refreshQueued = false;
          changedRecords.clear();
          await readHistory(signal);
        } else {
          const ids = [...changedRecords];
          changedRecords.clear();
          for (const id of ids) {
            if (signal.aborted) break;
            await readChanged(id, signal);
          }
        }
      }
    } catch (error) {
      if (!signal.aborted) onerror((error as Error).message);
    } finally {
      if (controller.signal === signal) refreshing = false;
    }
  }
  async function loadMore() {
    if (!active || !hasMore || loadingMore || refreshing) return;
    const signal = controller.signal;
    loadingMore = true;
    moreFailed = false;
    try {
      const page = await rpc<Command[]>('commands.history', {
        node: node.id,
        params: { offset: records.length },
        signal,
      });
      if (signal.aborted) return;
      const known = new Set(records.map((record) => record.id));
      records = [...records, ...page.filter((record) => !known.has(record.id))];
      hasMore = page.length === 20;
    } catch (error) {
      if (signal.aborted) return;
      moreFailed = true;
      onerror((error as Error).message);
    } finally {
      if (controller.signal === signal) {
        loadingMore = false;
        if (refreshQueued || changedRecords.size) void drainChanges();
      }
    }
  }
  async function readResult(id: string, signal: AbortSignal) {
    const request = ++resultRequest;
    const record = await rpc<Command>('commands.get', { target: id, signal });
    if (signal.aborted) return;
    const current = records.find((item) => item.id === id);
    if (current) {
      current.status = record.status;
      current.exit_code = record.exit_code;
    }
    if (selected === id && request === resultRequest) {
      if (result?.id === id) updateFields(result, record);
      else result = record;
    }
  }
  async function select(id: string) {
    selected = selected === id ? '' : id;
    result = null;
    if (!selected) return;
    const signal = controller.signal;
    try {
      await readResult(id, signal);
    } catch (error) {
      if (signal.aborted) return;
      if (selected === id) selected = '';
      onerror((error as Error).message);
    }
  }
  function clearHistory() {
    onrequestconfirm({
      title: 'clearHistory',
      description: 'confirmClearHistory',
      confirmLabel: 'clearHistory',
      detail: node.name,
      danger: true,
      action: async () => {
        await rpc('commands.clear', { node: nodeID });
        moreFailed = false;
      },
    });
  }
  $effect(() => {
    if (!active) return;
    const requests = new AbortController();
    controller = requests;
    const unsubscribe = workspace.subscribe(
      { topic: 'commands', node_id: nodeID },
      (event) => {
        if (event.type !== 'output') {
          if (event.id === selected) {
            clearTimeout(outputTimer);
            outputTimer = undefined;
          }
          void refresh(event.id);
        } else if (
          event.id &&
          event.id === selected &&
          outputTimer === undefined
        ) {
          outputTimer = setTimeout(() => {
            outputTimer = undefined;
            if (selected !== event.id) return;
            void readResult(event.id, requests.signal).catch((failure) => {
              if (!requests.signal.aborted) onerror((failure as Error).message);
            });
          }, 250);
        }
      },
    );
    return () => {
      unsubscribe();
      clearTimeout(outputTimer);
      outputTimer = undefined;
      requests.abort();
      refreshing = false;
      refreshQueued = false;
      loadingMore = false;
      changedRecords.clear();
    };
  });
  $effect(() => {
    if (
      !active ||
      paused ||
      !hasMore ||
      loadingMore ||
      refreshing ||
      moreFailed ||
      !sentinel ||
      !records.length
    )
      return;
    // The viewport respects both the desktop panel and mobile workspace clips.
    const observer = new IntersectionObserver((entries) => {
      if (entries[0].isIntersecting) void loadMore();
    });
    observer.observe(sentinel);
    return () => observer.disconnect();
  });
  const info = $derived(node.info);
  const hasDeviceInfo = $derived(
    !!info.collected_at && !info.collected_at.startsWith('0001-'),
  );
</script>

{#snippet field(label: Parameters<typeof t>[0], value: string)}
  <div>
    <dt>{t(label)}</dt>
    <dd>{value || t('unavailable')}</dd>
  </div>
{/snippet}

<div class="node-info-scroll">
  <section class="detail-card node-metadata">
    <header class="node-card-heading">
      <h2><Server size={17} />{t('nodeInfo')}</h2>
      {@render actions()}
    </header>
    <dl class="device-grid">
      <div>
        <dt>{t('status')}</dt>
        <dd>
          <span
            class="node-badge"
            class:online={node.online}
            data-status={node.status}
          >
            <span class="status-dot" class:online={node.online}></span>{t(
              node.status,
            )}
          </span>
        </dd>
      </div>
      <div>
        <dt>{t('reported')}</dt>
        <dd>{date(node.last_seen, true)}</dd>
      </div>
      {@render field('nodeID', node.id)}
      {@render field('name', node.name)}
      {@render field('agentVersion', info.agent_version || '—')}
      {@render field(
        'joinMode',
        t(
          node.join_mode === 'local'
            ? 'localMode'
            : node.join_mode === 'key'
              ? 'keyMode'
              : 'requestMode',
        ),
      )}
      {@render field('createdAt', date(node.created_at))}
      {#if node.status === 'online' || node.status === 'offline'}
        {@render field('joinedAt', date(node.joined_at || ''))}
      {:else if node.status === 'pending' || node.status === 'expired'}
        {@render field('tokenExpires', date(node.key_expires_at || ''))}
      {/if}
    </dl>
  </section>
  {#if hasDeviceInfo}
    <section class="detail-card device-info">
      <h2><Cpu size={17} />{t('device')}</h2>
      <dl class="device-grid">
        {@render field('hostname', info.hostname)}
        {@render field('os', info.platform?.trim() || info.os)}
        {@render field('kernel', info.kernel)}
        {@render field('arch', info.arch)}
        {@render field('cpu', `${info.cpu_model || '—'} · ${info.cpus}`)}
        {@render field(
          'cpuUsage',
          info.cpu_percent == null ? '' : `${info.cpu_percent.toFixed(1)}%`,
        )}
        {@render field(
          'memory',
          `${bytes(info.memory_available)} / ${bytes(info.memory_total)}`,
        )}
        {@render field(
          'disk',
          `${bytes(info.disk_free)} / ${bytes(info.disk_total)}`,
        )}
        {@render field(
          'uptime',
          `${Math.floor(info.uptime_seconds / 86400)}d ${Math.floor((info.uptime_seconds % 86400) / 3600)}h`,
        )}
        {@render field(
          'network',
          `↑ ${bytes(info.bytes_sent)}  ↓ ${bytes(info.bytes_recv)}`,
        )}
      </dl>
      {#if info.errors && Object.keys(info.errors).length}<details
          class="collection-errors"
        >
          <summary>{t('collectionErrors')}</summary>
          <pre>{Object.entries(info.errors)
              .map(([key, value]) => `${key}: ${value}`)
              .join('\n')}</pre>
        </details>{/if}
    </section>
  {/if}
  <section class="detail-card">
    <h2>
      <History size={17} />{t('history')}
      <button
        class="icon-button history-clear"
        aria-label={t('clearHistory')}
        title={t('clearHistory')}
        disabled={!records.length}
        onclick={clearHistory}
      >
        <Trash2 size={15} />
      </button>
    </h2>
    {#if records.length}
      <div class="history-list">
        {#each records as item (item.id)}
          {@const record = selected === item.id && result ? result : item}
          <div class="history-entry">
            <button
              class="history-item"
              id={`history-record-${item.id}`}
              aria-expanded={selected === item.id}
              aria-controls={`history-result-${item.id}`}
              onclick={() => select(item.id)}
            >
              <code>{item.command}</code>
              <div class="history-meta">
                <span
                  class="result-status"
                  class:success={record.status === 'succeeded'}
                >
                  {t(record.status)}
                </span>
                {#if record.exit_code != null}<span
                    class="history-exit-code muted"
                  >
                    {t('exitCode')}
                    {record.exit_code}
                  </span>{/if}
                <time class="muted small" datetime={item.created_at}>
                  {date(item.created_at)}
                </time>
              </div>
            </button>
            {#if selected === item.id}
              <div
                class="history-result"
                id={`history-result-${item.id}`}
                role="region"
                aria-labelledby={`history-record-${item.id}`}
              >
                {#if result}
                  <pre class="command-output" data-testid="stdout">{output(
                      result.stdout,
                    ) || (pending() ? '…' : t('noOutput'))}</pre>
                  {#if result.stderr}<div class="output-label">
                      {t('stderr')}
                    </div>
                    <pre class="command-output error-output">{output(
                        result.stderr,
                      )}</pre>{/if}
                  <Feedback message={result.error} />
                  {#if result.truncated}<p class="muted small">
                      {t('truncated')} · 256 KiB
                    </p>{/if}
                {:else}<p class="muted small" role="status">
                    {t('loading')}
                  </p>{/if}
              </div>
            {/if}
          </div>
        {/each}
      </div>
    {:else}<p class="empty-history">{t('noHistory')}</p>{/if}
    <div class="history-load-more" bind:this={sentinel} aria-busy={loadingMore}>
      {#if loadingMore}<span role="status">{t('loading')}</span>
      {:else if moreFailed}<button
          class="quiet-button"
          onclick={() => {
            moreFailed = false;
            void loadMore();
          }}
        >
          {t('retryLoad')}
        </button>
      {:else if records.length && !hasMore}<span>
          {t('allHistoryLoaded')}
        </span>{/if}
    </div>
  </section>
</div>
