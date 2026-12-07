import { rpc } from '@/shared/rpc';
import type { Notify } from '@/shared/notice';
import type { WorkspaceConnection } from '@/shared/workspace.svelte';
import { untrack } from 'svelte';
import { allows, type Node } from '@/features/nodes/types';
import { FileError, parentPath, type FileEntry } from '@/features/files/api';
import { exchangeFile } from '@/features/files/stream';
import { language, t } from '@/shared/settings.svelte';
import { ApiError } from '@/shared/api';

export type Transfer = {
  id: number;
  nodeID: string;
  nodeName: string;
  windows: boolean;
  target: string;
  relative: string;
  size: number;
  offset: number;
  state: 'running' | 'queued' | 'paused' | 'failed' | 'completed' | 'browser';
  error: string;
  file?: File;
  downloadPath?: string;
  copyFrom?: { id: string; name: string; path: string };
  destinationPath?: string;
  serverID?: string;
  owner?: string;
  overwrite: boolean;
  busy: boolean;
  cancelled: boolean;
  operation?: Promise<void>;
  controller?: AbortController;
};
export type PickedFile = { file: File; relative: string; overwrite?: boolean };
export function createTransfers(
  connection: WorkspaceConnection,
  notify: Notify,
) {
  let tasks = $state<Transfer[]>([]),
    visible = $state(false);
  let sequence = 0;
  let connected = false;
  $effect(() => {
    const available = !!connection.owner;
    if (connected && !available)
      untrack(() => {
        for (const task of tasks)
          if (!['completed', 'browser', 'failed'].includes(task.state)) {
            task.state = 'failed';
            task.error = t('fileSessionEnded');
            task.controller?.abort();
          }
      });
    connected = available;
  });
  const { connect, session } = connection;
  function complete(task: Transfer) {
    if (task.state === 'completed') return;
    task.state = 'completed';
    task.error = '';
    task.file = undefined;
  }
  function clear() {
    for (const task of tasks) {
      task.cancelled = true;
      task.controller?.abort();
    }
    tasks = [];
    visible = false;
  }
  function make(
    node: Node,
    target: string,
    relative: string,
    size: number,
  ): Transfer {
    return {
      id: ++sequence,
      nodeID: node.id,
      nodeName: node.name,
      windows: node.info.os === 'windows',
      target,
      relative,
      size,
      offset: 0,
      state: 'queued',
      error: '',
      overwrite: false,
      busy: false,
      cancelled: false,
    };
  }
  async function upload(task: Transfer, signal: AbortSignal) {
    async function call(request: object, input?: Blob) {
      const reply = await exchangeFile(task.nodeID, request, {
        owner: task.owner!,
        signal,
        input,
      });
      if (!reply.upload) throw new Error(t('transferFailed'));
      return reply.upload;
    }
    if (!task.serverID) {
      const created = await call({
        op: 'upload.begin',
        upload: {
          directory: task.target,
          relative: task.relative,
          size: task.size,
          overwrite: task.overwrite,
        },
      });
      task.serverID = created.id;
      task.offset = created.offset;
    } else {
      task.offset = (
        await call({ op: 'upload.status', id: task.serverID })
      ).offset;
    }
    if (task.cancelled || task.state === 'paused' || task.state === 'failed')
      return;
    while (task.offset < task.size) {
      const offset = task.offset,
        end = Math.min(task.size, offset + 8 * 1024 * 1024);
      const result = await call(
        { op: 'upload.write', id: task.serverID, offset, length: end - offset },
        task.file!.slice(offset, end),
      );
      if (result.offset !== end) throw new Error(t('transferFailed'));
      task.offset = result.offset;
    }
    const result = await call({ op: 'upload.commit', id: task.serverID });
    if (result.state !== 'completed') throw new Error(t('transferFailed'));
    task.destinationPath = result.path;
    task.offset = result.offset;
    complete(task);
  }
  function saveLink(href: string, name: string) {
    const link = document.createElement('a');
    link.href = href;
    link.download = name;
    document.body.append(link);
    link.click();
    link.remove();
  }
  async function receive(task: Transfer, signal: AbortSignal) {
    if (task.serverID) await release(task);
    const grant = await rpc<{
      id: string;
      size: number;
      transport: 'http' | 'websocket';
    }>('downloads.create', {
      node: task.nodeID,
      params: { path: task.downloadPath },
    });
    task.serverID = grant.id;
    task.size = grant.size;
    task.offset = 0;
    if (task.cancelled || task.state === 'paused') {
      await release(task);
      return;
    }
    if (grant.transport === 'http') {
      saveLink(
        `/api/downloads/${grant.id}?${new URLSearchParams({ file_session: task.owner!, lang: language() })}`,
        task.relative,
      );
      task.state = 'browser';
      task.serverID = undefined;
      return;
    }
    const parts: ArrayBuffer[] = [];
    let offset = 0;
    let frame = 0;
    try {
      await exchangeFile(
        task.nodeID,
        { op: 'download.read', id: grant.id },
        {
          owner: task.owner!,
          signal,
          onStart(reply) {
            if (reply.length !== grant.size)
              throw new Error(t('transferFailed'));
          },
          onChunk(bytes) {
            offset += bytes.length;
            if (offset > grant.size) throw new Error(t('transferFailed'));
            parts.push(bytes.slice().buffer);
            if (!frame)
              frame = requestAnimationFrame(() => {
                frame = 0;
                task.offset = offset;
              });
          },
        },
      );
    } finally {
      cancelAnimationFrame(frame);
      task.offset = offset;
    }
    if (offset !== grant.size) throw new Error(t('transferFailed'));
    const url = URL.createObjectURL(new Blob(parts));
    try {
      saveLink(url, task.relative);
    } finally {
      setTimeout(() => URL.revokeObjectURL(url), 0);
    }
    task.serverID = undefined;
    complete(task);
  }
  async function run(task: Transfer) {
    const controller = new AbortController();
    task.controller = controller;
    try {
      task.owner = task.file ? await connect() : await session();
      if (task.cancelled || task.state === 'paused') return;
      if (task.copyFrom) {
        const reply = await exchangeFile(
          task.nodeID,
          {
            op: 'node.copy',
            path: task.copyFrom.path,
            source_node: task.copyFrom.id,
            destination: task.target,
          },
          { owner: task.owner, signal: controller.signal },
        );
        if (!reply.path) throw new Error(t('transferFailed'));
        task.destinationPath = reply.path;
        task.size = reply.size ?? task.size;
        task.offset = task.size;
        complete(task);
      } else if (task.downloadPath) await receive(task, controller.signal);
      else await upload(task, controller.signal);
    } catch (error) {
      if (task.cancelled || task.state === 'paused') return;
      task.state = 'failed';
      task.error =
        error instanceof FileError && error.code === 'exists'
          ? t('fileNameExists')
          : (error as Error).message;
    } finally {
      task.busy = false;
      task.controller = undefined;
      task.operation = undefined;
      pump();
    }
  }
  function pump() {
    const occupied = new Set(
      tasks
        .filter((task) => task.busy || task.state === 'running')
        .map((task) => task.nodeID),
    );
    let receiving = tasks.some((task) => task.downloadPath && task.busy);
    for (const task of tasks)
      if (
        !task.cancelled &&
        task.state === 'queued' &&
        !(task.downloadPath && receiving) &&
        !occupied.has(task.nodeID)
      ) {
        task.state = 'running';
        task.busy = true;
        occupied.add(task.nodeID);
        if (task.downloadPath) receiving = true;
        task.operation = run(task);
      }
  }
  function enqueue(node: Node, target: string, files: PickedFile[]) {
    if (!allows(node, 'file_manager')) return;
    if (!target) {
      notify(t('chooseDirectory'), 'warning');
      return;
    }
    queue(
      files.map(({ file, relative, overwrite = false }) => ({
        ...make(node, target, relative, file.size),
        file,
        overwrite,
      })),
    );
  }
  function queue(added: Transfer[]) {
    tasks = [...tasks, ...added];
    visible = true;
    pump();
  }
  function copy(
    source: Pick<Node, 'id' | 'name'>,
    node: Node,
    target: string,
    entries: FileEntry[],
  ) {
    if (!allows(node, 'file_manager')) return;
    queue(
      entries.map((entry) => ({
        ...make(node, target, entry.name, entry.size ?? 0),
        copyFrom: { id: source.id, name: source.name, path: entry.path },
      })),
    );
  }
  async function download(node: Node, entries: FileEntry[]) {
    await session();
    if (!allows(node, 'file_manager')) return;
    queue(
      entries.map((entry) => ({
        ...make(
          node,
          parentPath(entry.path, node.info.os === 'windows'),
          entry.name,
          entry.size ?? 0,
        ),
        downloadPath: entry.path,
      })),
    );
  }
  async function pause(task: Transfer) {
    if (task.state === 'queued') {
      task.state = 'paused';
      return;
    }
    if (task.state !== 'running' || task.copyFrom) return;
    task.state = 'paused';
    if (task.serverID) task.controller?.abort();
    pump();
  }
  async function resume(task: Transfer) {
    if (task.busy) await task.operation;
    task.state = 'queued';
    task.error = '';
    pump();
  }
  async function release(task: Transfer) {
    if (task.serverID && task.owner === connection.owner) {
      try {
        if (task.downloadPath)
          await rpc('downloads.cancel', { target: task.serverID });
        else
          await exchangeFile(
            task.nodeID,
            { op: 'upload.cancel', id: task.serverID },
            { owner: task.owner },
          );
      } catch (error) {
        if (
          !(error instanceof ApiError) ||
          (error.code !== 'not_found' && error.code !== 'cancelled')
        )
          throw error;
      }
    }
    task.serverID = undefined;
    task.offset = 0;
  }
  async function cancel(task: Transfer) {
    task.cancelled = true;
    if (task.copyFrom || task.serverID) task.controller?.abort();
    try {
      if (task.busy) await task.operation;
      await release(task);
      tasks = tasks.filter((t) => t !== task);
      pump();
    } catch (error) {
      task.cancelled = false;
      task.state = 'failed';
      task.error = (error as Error).message;
    }
  }
  async function restart(task: Transfer) {
    task.controller?.abort();
    try {
      await connect();
      await release(task);
      task.error = '';
      task.state = 'queued';
      task.cancelled = false;
      pump();
    } catch (error) {
      task.state = 'failed';
      task.error = (error as Error).message;
    }
  }
  async function removeCompleted() {
    await Promise.all(
      tasks.filter((task) => task.state === 'completed').map(cancel),
    );
  }
  async function removeAll() {
    const removing = [...tasks];
    for (const task of removing) task.cancelled = true;
    await Promise.all(removing.map(cancel));
  }
  function removeNode(id: string) {
    const belongs = (task: Transfer) =>
      task.nodeID === id || task.copyFrom?.id === id;
    for (const task of tasks.filter(belongs)) {
      task.cancelled = true;
      task.controller?.abort();
    }
    tasks = tasks.filter((task) => !belongs(task));
    pump();
  }
  return {
    get tasks() {
      return tasks;
    },
    get visible() {
      return visible;
    },
    set visible(value: boolean) {
      visible = value;
    },
    clear,
    enqueue,
    copy,
    download,
    pause,
    resume,
    cancel,
    removeCompleted,
    removeAll,
    restart,
    removeNode,
  };
}
export type Transfers = ReturnType<typeof createTransfers>;
