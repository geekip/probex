import { randomBytes, createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import { posix, win32 } from 'node:path';
import type { IncomingMessage, ServerResponse } from 'node:http';
import type { WebSocket } from 'ws';
import { chinese, message as localized } from './language';
import { allows, type Node } from '../src/features/nodes/types';
import type { FileEntry } from '@/features/files/api';
import { formatMode, parseMode } from '../src/features/files/permissions';
import {
  updateKey,
  type FileChange,
  type UpdateNotice,
  type UpdateScope,
} from '../src/shared/updates';

type Item = {
  entry: FileEntry;
  bytes: Buffer;
  link?: { target: string; kind: 'symlink' | 'shortcut' };
  hardID?: string;
};
type Transfer = {
  id: string;
  node_id: string;
  owner: string;
  path: string;
  size: number;
  offset: number;
  state: string;
  error?: string;
  bytes: Buffer;
  overwrite?: boolean;
  transport?: 'http' | 'websocket';
  response?: ServerResponse;
  timer?: ReturnType<typeof setTimeout>;
};
export const mockError = (
  status: number,
  message: string,
  code = 'invalid_request',
) => Object.assign(new Error(message), { status, code });
const id = () => randomBytes(12).toString('hex');
const version = (bytes: Buffer) =>
  '"' + createHash('sha256').update(bytes).digest('hex') + '"';
const json = (res: ServerResponse, status: number, value: unknown) => {
  res.writeHead(status, {
    'Content-Type': 'application/json',
    'Cache-Control': 'no-store',
  });
  res.end(JSON.stringify(value));
};
const media: Record<string, { bytes: Buffer; mime: string }> =
  Object.fromEntries(
    [
      ['image.png', 'image/png'],
      ['audio.wav', 'audio/wav'],
      ['video.webm', 'video/webm'],
      ['document.pdf', 'application/pdf'],
    ].map(([name, mime]) => [
      name,
      {
        bytes: readFileSync(new URL('./fixtures/' + name, import.meta.url)),
        mime,
      },
    ]),
  );

// These are in-memory UI fixtures. They never access the host filesystem or network.
export function workspace(nodes: () => Node[]) {
  const trees = new Map<string, Map<string, Item>>();
  const owners = new Map<
    string,
    {
      socket: WebSocket;
      session?: string;
      subscriptions: Set<string>;
      chinese: boolean;
    }
  >();
  const uploads = new Map<string, Transfer>(),
    downloads = new Map<string, Transfer>();
  const forwards = new Map<
    string,
    {
      id: string;
      node_id: string;
      name: string;
      protocol: string;
      listen_addr: string;
      target_host: string;
      target_port: number;
      created_at: string;
    }
  >();
  function paths(node: Node) {
    const path = node.info.os === 'windows' ? win32 : posix;
    const home = path === win32 ? 'C:\\Users\\Administrator' : '/root';
    return {
      path,
      home,
      absolute: (value: string) => path.resolve(home, value || home),
    };
  }
  function tree(node: Node) {
    let result = trees.get(node.id);
    if (result) return result;
    result = new Map();
    trees.set(node.id, result);
    const { path, home } = paths(node);
    const add = (
      name: string,
      bytes: Buffer | string = '',
      directory = false,
      size?: number,
    ) => {
      const full = path.resolve(home, name),
        data = typeof bytes === 'string' ? Buffer.from(bytes) : bytes;
      result!.set(full, {
        entry: {
          name: path.basename(full) || full,
          path: full,
          type: directory ? 'directory' : 'file',
          size: directory ? undefined : (size ?? data.length),
          mtime: '2026-11-20T12:00:00Z',
          mode: directory ? 'drwxr-xr-x' : '-rw-r--r--',
          owner: node.info.os === 'windows' ? undefined : 'root',
          group: node.info.os === 'windows' ? undefined : 'root',
          uid: node.info.os === 'windows' ? undefined : 0,
          gid: node.info.os === 'windows' ? undefined : 0,
        },
        bytes: data,
      });
    };
    for (let parent = home; ; parent = path.dirname(parent)) {
      add(parent, '', true);
      if (path.dirname(parent) === parent) break;
    }
    for (const folder of ['logs', 'config', 'nested', 'nested/deeper', 'many'])
      add(folder, '', true);
    add(
      'README.md',
      '# Mock workspace\r\n\n中文文件编辑\rOriginal newlines stay intact.\r\n',
    );
    add('config/settings.json', '{\n  "mock": true,\n  "enabled": true\n}\n');
    add('nested/deeper/hello.txt', 'Lazy directory fixture\n');
    add(
      '连接示例.txt',
      '连接预览示例\n软连接与硬连接均可打开，硬连接共享编辑内容。\n',
    );
    const addLink = (
      name: string,
      target: string,
      kind: 'symlink' | 'shortcut' = 'symlink',
    ) => {
      const full = path.resolve(home, name);
      result!.set(full, {
        entry: {
          name,
          path: full,
          type: kind === 'shortcut' ? 'file' : 'symlink',
          link_kind: kind,
          mtime: '2026-11-24T12:00:00Z',
        },
        bytes: Buffer.alloc(0),
        link: {
          target: kind === 'shortcut' ? path.resolve(home, target) : target,
          kind,
        },
      });
    };
    addLink('文件软连接.txt', '连接示例.txt');
    addLink('文件夹软连接', 'config');
    addLink('失效连接.txt', '不存在的文件.txt');
    const shared = result.get(path.resolve(home, '连接示例.txt'))!;
    shared.hardID = id();
    const hardPath = path.resolve(home, '文件硬连接.txt');
    result.set(hardPath, {
      entry: { ...shared.entry, name: '文件硬连接.txt', path: hardPath },
      bytes: shared.bytes,
      hardID: shared.hardID,
    });
    if (node.info.os === 'windows') {
      addLink('文件快捷方式.lnk', '连接示例.txt', 'shortcut');
      addLink('文件夹快捷方式.lnk', 'config', 'shortcut');
    }
    add('.hidden', 'hidden fixture\n');
    add('empty.txt');
    for (const size of [(32 << 20) - 1, 32 << 20, (32 << 20) + 1])
      add('boundary-' + size + '.bin', '', false, size);
    add('readonly.txt', 'read only fixture\n', false, (2 << 20) + 1);
    add('oversized.txt', '', false, (10 << 20) + 1);
    add('binary.bin', Buffer.from([0, 255, 1]));
    add('unsafe.html', '<script>window.__PROBEX_FILE_EXECUTED=true</script>');
    add(
      'image.svg',
      '<svg xmlns="http://www.w3.org/2000/svg" width="100" height="80"><rect width="100" height="80" fill="#16845e"/><script>window.__PROBEX_FILE_EXECUTED=true</script></svg>',
    );
    for (const [name, fixture] of Object.entries(media))
      add(name, fixture.bytes);
    for (let i = 0; i < 10000; i++)
      add(
        'many/sample-' + String(i).padStart(5, '0') + '.txt',
        'sample ' + i + '\n',
      );
    return result;
  }
  function bytes(item: Item) {
    if (item.bytes.length === item.entry.size) return item.bytes;
    const content = Buffer.alloc(item.entry.size!, 'x');
    item.bytes.copy(content);
    return content;
  }
  function emit(task: Transfer, upload: boolean) {
    const {
      bytes: _,
      response: __,
      timer: ___,
      owner: ____,
      overwrite: _____,
      ...metadata
    } = task;
    const owner = owners.get(task.owner);
    const socket = owner?.socket;
    if (metadata.error && owner?.chinese)
      metadata.error = localized(
        true,
        metadata.error,
        upload ? 'io_error' : 'download_failed',
      );
    if (socket?.readyState === 1)
      socket.send(
        JSON.stringify({
          type: upload ? 'upload' : 'download',
          [upload ? 'upload' : 'download']: metadata,
        }),
      );
    return metadata;
  }
  function drop(task: Transfer, upload: boolean, reason: string) {
    clearTimeout(task.timer);
    task.state = 'failed';
    task.error = reason;
    task.response?.destroy();
    emit(task, upload);
    if (upload) uploads.delete(task.id);
  }
  function closeOwner(owner: string) {
    for (const task of uploads.values())
      if (task.owner === owner) drop(task, true, 'file session ended');
    for (const task of downloads.values())
      if (task.owner === owner) {
        if (task.state !== 'completed') drop(task, false, 'file session ended');
        downloads.delete(task.id);
      }
    owners.delete(owner);
  }
  function stream(task: Transfer) {
    if (task.state !== 'running') return;
    const response = task.response!;
    if (task.offset === task.size) {
      task.state = 'completed';
      response.end();
      emit(task, false);
      return;
    }
    const end = Math.min(task.offset + 32768, task.size);
    const writable = response.write(task.bytes.subarray(task.offset, end));
    task.offset = end;
    if (writable) task.timer = setTimeout(() => stream(task), 0);
    else response.once('drain', () => stream(task));
  }
  function publish(
    scope: UpdateScope,
    id?: string,
    type: UpdateNotice['type'] = 'change',
  ) {
    const key = updateKey(scope);
    for (const { socket, subscriptions } of owners.values())
      if (socket.readyState === 1 && subscriptions.has(key))
        socket.send(JSON.stringify({ ...scope, type, id }));
  }
  function publishFiles(node: string, source: string, changes: FileChange[]) {
    if (!changes.length) return;
    const key = updateKey({ topic: 'files' });
    for (const [id, { socket, subscriptions }] of owners)
      if (socket.readyState === 1 && subscriptions.has(key))
        socket.send(
          JSON.stringify({
            topic: 'files',
            type: 'change',
            node_id: node,
            changes,
            self: id === source,
          }),
        );
  }
  function transferError(status: number, code: string, message: string): never {
    throw mockError(status, message, code);
  }
  function transferNode(id: string) {
    const node = nodes().find((n) => n.id === id);
    if (!node) return transferError(404, 'not_found', 'node not found');
    if (!allows(node, 'file_manager'))
      return transferError(
        403,
        'permission_denied',
        'file manager disabled by Agent configuration',
      );
    if (!node.online) return transferError(409, 'node_offline', 'node offline');
    return node;
  }
  function downloadItem(task: Transfer) {
    const item = tree(transferNode(task.node_id)).get(task.path);
    if (!item || item.entry.type !== 'file')
      return transferError(404, 'not_found', 'source file not found');
    if (item.entry.size !== task.size)
      return transferError(409, 'file_changed', 'file changed before download');
    return item;
  }
  function downloadCall(
    method: string,
    nodeID: string,
    target: string,
    params: Record<string, unknown>,
    owner: string,
  ) {
    if (!owners.has(owner))
      return transferError(410, 'cancelled', 'file session ended');
    if (method === 'downloads.create') {
      const node = transferNode(nodeID),
        source = paths(node).absolute(String(params.path || '')),
        item = tree(node).get(source);
      if (!item) return transferError(404, 'not_found', 'file not found');
      if (item.entry.type !== 'file')
        return transferError(400, 'invalid_request', 'regular file required');
      const size = item.entry.size!;
      const task: Transfer = {
        id: id(),
        owner,
        node_id: nodeID,
        path: source,
        size,
        offset: 0,
        state: 'queued',
        bytes: Buffer.alloc(0),
        transport: size > 32 << 20 ? 'http' : 'websocket',
      };
      downloads.set(task.id, task);
      return emit(task, false);
    }
    const task = downloads.get(target);
    if (!task || task.owner !== owner)
      return transferError(404, 'not_found', 'download not found');
    if (method === 'downloads.cancel') {
      downloads.delete(task.id);
      clearTimeout(task.timer);
      task.response?.destroy();
    } else if (method === 'downloads.pause' || method === 'downloads.resume') {
      if (['failed', 'completed'].includes(task.state))
        return transferError(409, 'transfer_ended', 'download ended');
      clearTimeout(task.timer);
      task.state =
        method === 'downloads.pause'
          ? 'paused'
          : task.response
            ? 'running'
            : 'queued';
      if (task.state === 'running') stream(task);
    }
    return emit(task, false);
  }
  function transferCall(
    nodeID: string,
    req: {
      op: string;
      id?: string;
      source_node?: string;
      path?: string;
      destination?: string;
      offset?: number;
      length?: number;
      upload?: {
        path?: string;
        directory?: string;
        relative?: string;
        size: number;
        overwrite?: boolean;
      };
    },
    owner: string,
    input: Buffer,
  ) {
    if (!owners.has(owner))
      return transferError(410, 'cancelled', 'file session ended');
    const node = transferNode(nodeID),
      entries = tree(node),
      { path, absolute } = paths(node);
    if (req.op === 'node.copy') {
      const source = transferNode(req.source_node || '');
      const sourceEntries = tree(source);
      const sourcePath = paths(source).path;
      const item = sourceEntries.get(req.path || '');
      if (!item) throw errorOf('not_found', 'source not found');
      const directory = req.destination || '';
      if (entries.get(directory)?.entry.type !== 'directory')
        throw errorOf('not_found', 'destination directory missing');
      const folder = item.entry.type === 'directory';
      const target = availableName(
        entries,
        path,
        path.join(directory, item.entry.name),
        folder,
      );
      const pending = new Map<string, Item>();
      let size = 0;
      for (const [key, child] of sourceEntries) {
        if (
          key !== item.entry.path &&
          (!folder || !key.startsWith(item.entry.path + sourcePath.sep))
        )
          continue;
        if (
          (child.entry.type !== 'file' && child.entry.type !== 'directory') ||
          child.link
        )
          throw errorOf(
            'unsupported',
            'only regular files and folders can be copied between nodes',
          );
        const parts = sourcePath
          .relative(item.entry.path, key)
          .split(sourcePath.sep)
          .filter(Boolean);
        if (
          path === win32 &&
          [item.entry.name, ...parts].some(
            (name) => /[\\:<>|"\?*]/.test(name) || /[. ]$/.test(name),
          )
        )
          throw errorOf('invalid_request', 'invalid destination filename');
        const full = path.join(target, ...parts);
        pending.set(full, {
          entry: {
            ...child.entry,
            path: full,
            name: path.basename(full),
            link_kind: undefined,
          },
          bytes: Buffer.from(child.bytes),
        });
        size += child.entry.size || 0;
      }
      for (const [key, child] of pending) entries.set(key, child);
      return { reply: { length: 0, size, path: target } };
    }
    if (req.op === 'download.read') {
      const task = downloads.get(req.id || '');
      if (
        !task ||
        task.node_id !== nodeID ||
        task.owner !== owner ||
        task.transport !== 'websocket'
      )
        return transferError(404, 'not_found', 'download not found');
      downloads.delete(task.id);
      const data = bytes(downloadItem(task));
      return { reply: { length: data.length, size: data.length }, data };
    }
    let task = uploads.get(req.id || '');
    if (req.op === 'upload.begin') {
      const body = req.upload;
      if (
        !body ||
        body.size < 0 ||
        (!body.path && (!body.directory || !body.relative))
      )
        return transferError(400, 'invalid_request', 'invalid upload');
      if (body.relative === 'mock-no-space.bin')
        return transferError(507, 'no_space', 'Mock: no space left on device');
      if (
        body.relative &&
        (body.path ||
          path.isAbsolute(body.relative) ||
          path.normalize(body.relative).split(path.sep)[0] === '..')
      )
        return transferError(400, 'invalid_request', 'invalid relative path');
      const destination = absolute(
          body.path || path.join(body.directory!, body.relative!),
        ),
        existing = entries.get(destination);
      if (existing?.entry.type && existing.entry.type !== 'file')
        return transferError(415, 'unsupported', 'regular file required');
      if (existing && !body.overwrite)
        return transferError(409, 'exists', 'destination exists');
      if (entries.get(path.dirname(destination))?.entry.type !== 'directory')
        return transferError(404, 'not_found', 'parent not found');
      task = {
        id: id(),
        node_id: nodeID,
        owner,
        path: destination,
        size: body.size,
        offset: 0,
        state: 'uploading',
        bytes: Buffer.alloc(0),
        overwrite: body.overwrite,
      };
      uploads.set(task.id, task);
    } else {
      if (!task || task.node_id !== nodeID || task.owner !== owner)
        return transferError(404, 'not_found', 'upload not found');
      if (req.op === 'upload.write') {
        if ((req.offset ?? 0) !== task.offset)
          return transferError(409, 'offset_mismatch', 'offset mismatch');
        if (
          input.length !== req.length ||
          input.length > 8 << 20 ||
          task.offset + input.length > task.size
        )
          return transferError(400, 'invalid_request', 'invalid upload chunk');
        task.bytes = Buffer.concat([task.bytes, input]);
        task.offset += input.length;
      } else if (req.op === 'upload.commit') {
        if (task.offset !== task.size)
          return transferError(409, 'offset_mismatch', 'upload incomplete');
        const existing = entries.get(task.path);
        if (existing && (!task.overwrite || existing.entry.type !== 'file'))
          return transferError(409, 'exists', 'destination exists');
        entries.set(task.path, {
          entry: {
            name: path.basename(task.path),
            path: task.path,
            type: 'file',
            size: task.size,
            mtime: new Date().toISOString(),
            mode: '-rw-r--r--',
          },
          bytes: task.bytes,
        });
        task.state = 'completed';
      } else if (req.op === 'upload.cancel') {
        uploads.delete(task.id);
        if (task.state !== 'completed') task.state = 'cancelled';
      }
    }
    return { reply: { length: 0, upload: emit(task, true) } };
  }

  function resolvePath(
    entries: Map<string, Item>,
    path: typeof posix,
    source: string,
  ) {
    const seen = new Set<string>();
    let current = source;
    while (entries.get(current)?.link) {
      if (seen.has(current)) return null;
      seen.add(current);
      current = path.resolve(
        path.dirname(current),
        entries.get(current)!.link!.target,
      );
    }
    return entries.has(current) ? current : null;
  }
  function errorOf(code: string, message: string) {
    const status: Record<string, number> = {
      node_offline: 503,
      not_found: 404,
      exists: 409,
      io_error: 500,
    };
    return Object.assign(new Error(message), {
      code,
      status: status[code] || 400,
    });
  }
  function availableName(
    entries: Map<string, Item>,
    path: typeof posix,
    target: string,
    directory = false,
  ) {
    const has = (candidate: string) =>
      path === win32
        ? [...entries.keys()].some(
            (key) => key.toLowerCase() === candidate.toLowerCase(),
          )
        : entries.has(candidate);
    const basename = path.basename(target);
    const ext = directory ? '' : path.extname(basename);
    const stem = ext ? basename.slice(0, -ext.length) : basename;
    let candidate = target;
    for (let index = 1; has(candidate); index++)
      candidate = path.join(path.dirname(target), `${stem}_${index}${ext}`);
    return candidate;
  }
  function directoryCall(
    nodeID: string,
    req: {
      op: string;
      action?: string;
      keep_both?: boolean;
      path?: string;
      initial?: boolean;
      resolve?: boolean;
    },
    manifest: {
      path: string;
      destination?: string;
      recursive?: boolean;
    }[] = [],
  ) {
    const node = nodes().find((n) => n.id === nodeID);
    if (!node?.online) throw errorOf('node_offline', 'node offline');
    if (!allows(node, 'file_manager'))
      throw mockError(403, 'file manager disabled by Agent configuration');
    const entries = tree(node);
    const { path, home, absolute } = paths(node);
    if (req.op === 'list') {
      if (!req.path && !req.initial && node.info.os === 'windows') {
        const root = path.parse(home).root;
        return {
          path: '',
          records: [{ name: root, path: root, type: 'directory' }],
        };
      }
      let full = absolute(
        req.path || (req.initial ? home : path.parse(home).root),
      );
      if (req.resolve) {
        const target = resolvePath(entries, path, full);
        if (!target)
          throw errorOf('not_found', 'link target missing or cyclic');
        full = target;
      }
      const item = entries.get(full);
      if (!item) throw errorOf('not_found', 'path not found');
      if (item.entry.type !== 'directory')
        throw errorOf('invalid_request', 'not a directory');
      const hardCounts = new Map<string, number>();
      for (const v of entries.values())
        if (v.hardID)
          hardCounts.set(v.hardID, 1 + (hardCounts.get(v.hardID) || 0));
      const records: FileEntry[] = [];
      for (const v of entries.values()) {
        if (v.entry.path === full || path.dirname(v.entry.path) !== full)
          continue;
        const resolved = v.link
          ? resolvePath(entries, path, v.entry.path)
          : null;
        const kind = resolved ? entries.get(resolved)!.entry.type : undefined;
        records.push({
          ...v.entry,
          hidden:
            v.entry.hidden ||
            (node.info.os !== 'windows' && v.entry.name.startsWith('.')),
          link_target_type:
            kind === 'file' || kind === 'directory' ? kind : undefined,
          link_error:
            v.link && !resolved ? 'link target missing or cyclic' : undefined,
          link_kind:
            v.hardID && hardCounts.get(v.hardID)! > 1
              ? 'hard'
              : v.entry.link_kind,
        });
      }
      return { path: full, records };
    }
    if (req.op !== 'batch')
      throw errorOf('invalid_request', 'unknown directory request');
    const records = manifest.map((row) => {
      const full = absolute(row.path),
        item = entries.get(full);
      const result = { path: row.path, destination: row.destination };
      try {
        if (!row.path) throw errorOf('invalid_request', 'path is required');
        if (req.action === 'stat') return { ...result, type: item?.entry.type };
        if (req.action === 'mkdir') {
          if (item?.entry.type === 'directory') return result;
          if (item) throw errorOf('exists', 'destination exists');
          if (entries.get(path.dirname(full))?.entry.type !== 'directory')
            throw errorOf('not_found', 'parent directory missing');
          entries.set(full, {
            entry: {
              name: path.basename(full),
              path: full,
              type: 'directory',
              mtime: new Date().toISOString(),
            },
            bytes: Buffer.alloc(0),
          });
          return result;
        }
        if (!item) throw errorOf('not_found', 'path not found');
        const contents = [...entries].filter(
          ([key]) => key === full || key.startsWith(full + path.sep),
        );
        if (req.action === 'remove') {
          if (contents.length > 1 && !row.recursive)
            throw errorOf('io_error', 'directory not empty');
          for (const [key] of contents) entries.delete(key);
          return result;
        }
        if (
          (req.action !== 'copy' && req.action !== 'rename') ||
          !row.destination
        )
          throw errorOf(
            'invalid_request',
            'invalid batch action or destination',
          );
        let destination = absolute(row.destination);
        if (req.action === 'copy' && req.keep_both)
          destination = availableName(
            entries,
            path,
            destination,
            item.entry.type === 'directory',
          );
        if (entries.has(destination))
          throw errorOf('exists', 'destination exists');
        if (destination.startsWith(full + path.sep))
          throw errorOf('invalid_request', 'destination inside source');
        if (entries.get(path.dirname(destination))?.entry.type !== 'directory')
          throw errorOf('not_found', 'parent directory missing');
        for (const [key, value] of contents) {
          const to = destination + key.slice(full.length);
          if (req.action === 'rename') entries.delete(key);
          entries.set(to, {
            ...value,
            entry: { ...value.entry, path: to, name: path.basename(to) },
            bytes: Buffer.from(value.bytes),
            hardID: req.action === 'rename' ? value.hardID : undefined,
          });
        }
        return { ...result, destination };
      } catch (err) {
        return {
          ...result,
          failure: {
            code: (err as { code: string }).code,
            error: (err as Error).message,
          },
        };
      }
    });
    return { records };
  }
  function metadataCall(
    nodeID: string,
    req: {
      op: string;
      path?: string;
      destination?: string;
      target?: string;
      hard?: boolean;
      recursive?: boolean;
      permissions?: { mode?: number; user?: string; group?: string };
    },
  ) {
    const n = nodes().find((n) => n.id === nodeID);
    if (!n?.online) throw errorOf('node_offline', 'node offline');
    if (!allows(n, 'file_manager'))
      throw mockError(403, 'file manager disabled by Agent configuration');
    if (!req.path) throw errorOf('invalid_request', 'path is required');
    const { path, absolute } = paths(n),
      entries = tree(n),
      full = absolute(req.path),
      item = entries.get(full);
    if (req.op === 'permissions.get' || req.op === 'permissions.set') {
      if (!item) throw errorOf('not_found', 'path not found');
      const directory = item.entry.type === 'directory';
      const editable = n.info.os !== 'windows' && item.entry.type !== 'symlink';
      if (n.info.os === 'windows' && req.op === 'permissions.get') {
        const administrator = {
          id: 'S-1-5-32-544',
          name: 'BUILTIN\\Administrators',
        };
        return {
          user: administrator,
          group: administrator,
          rules: [
            { principal: administrator, type: 0, mask: 0x1f01ff, flags: 0x10 },
            {
              principal: { id: 'S-1-5-18', name: 'NT AUTHORITY\\SYSTEM' },
              type: 0,
              mask: 0x1f01ff,
              flags: 0x10,
            },
          ],
          directory,
          editable,
        };
      }
      const user = {
        id: String(item.entry.uid ?? 0),
        name: item.entry.owner ?? 'root',
      };
      const group = {
        id: String(item.entry.gid ?? 0),
        name: item.entry.group ?? 'root',
      };
      const users = [
        { id: '0', name: 'root' },
        { id: '65534', name: 'nobody' },
      ];
      const groups = [
        { id: '0', name: 'root' },
        { id: '65534', name: 'nogroup' },
      ];
      if (req.op === 'permissions.get')
        return {
          user,
          group,
          users,
          groups,
          directory,
          editable,
          mode: parseMode(item.entry.mode ?? '') ?? 0o644,
        };
      if (!editable) throw errorOf('unsupported', 'Permissions are read-only');
      const edit = req.permissions;
      if (
        !edit ||
        (edit.mode !== undefined &&
          (edit.mode < 0 ||
            edit.mode > 0o7777 ||
            !Number.isInteger(edit.mode))) ||
        (req.recursive && (!directory || edit.mode === undefined))
      )
        throw errorOf('invalid_request', 'Invalid permission changes');
      function lookup(value: string | undefined, accounts: typeof users) {
        if (!value) return;
        const account = accounts.find(
          ({ id, name }) => id === value || name === value,
        );
        if (account) return account;
        if (/^\d+$/.test(value) && Number(value) < 0xffffffff)
          return { id: String(Number(value)), name: '' };
        throw errorOf('invalid_request', `Unknown account ${value}`);
      }
      const newUser = lookup(edit.user, users);
      const newGroup = lookup(edit.group, groups);
      if (newUser) {
        item.entry.uid = Number(newUser.id);
        item.entry.owner = newUser.name;
      }
      if (newGroup) {
        item.entry.gid = Number(newGroup.id);
        item.entry.group = newGroup.name;
      }
      const mode = edit.mode;
      if (mode !== undefined) {
        item.entry.mode = (directory ? 'd' : '-') + formatMode(mode);
        if (req.recursive) {
          const prefix = full.endsWith(path.sep) ? full : full + path.sep;
          for (const [key, child] of entries)
            if (
              key !== full &&
              key.startsWith(prefix) &&
              (child.entry.type === 'directory' || child.entry.type === 'file')
            )
              child.entry.mode =
                (child.entry.type === 'directory' ? 'd' : '-') +
                formatMode(mode);
        }
      }
      return { path: full };
    }
    const parentExists = (target: string) =>
      entries.get(path.dirname(target))?.entry.type === 'directory';
    if (req.op === 'name.available')
      return { path: availableName(entries, path, full) };
    if (req.op === 'stat' || req.op === 'resolve') {
      const key =
        req.op === 'resolve' ? resolvePath(entries, path, full) : full;
      const found = key ? entries.get(key) : undefined;
      if (!found) throw errorOf('not_found', 'path not found');
      if (req.op === 'stat')
        return {
          ...found.entry,
          hidden:
            found.entry.hidden ||
            (n.info.os !== 'windows' && found.entry.name.startsWith('.')),
        };
      return found.entry;
    }
    if (req.op === 'create' || req.op === 'mkdir') {
      if (item) throw errorOf('exists', 'destination exists');
      if (!parentExists(full))
        throw errorOf('not_found', 'parent directory missing');
      const directory = req.op === 'mkdir';
      entries.set(full, {
        entry: {
          name: path.basename(full),
          path: full,
          type: directory ? 'directory' : 'file',
          size: directory ? undefined : 0,
          mode: directory ? 'drwxr-xr-x' : '-rw-r--r--',
          mtime: new Date().toISOString(),
        },
        bytes: Buffer.alloc(0),
      });
      return { path: full };
    }
    if (['rename', 'copy', 'remove'].includes(req.op)) {
      const outcome = directoryCall(nodeID, { op: 'batch', action: req.op }, [
        { path: full, destination: req.destination, recursive: req.recursive },
      ]).records[0];
      if ('failure' in outcome && outcome.failure)
        throw errorOf(outcome.failure.code, outcome.failure.error);
      return req.op === 'remove' ? { ok: true } : { path: req.destination };
    }
    const hard =
      !!item?.hardID &&
      [...entries.values()].filter((v) => v.hardID === item.hardID).length > 1;
    if (req.op === 'link.get') {
      if (!item) throw errorOf('not_found', 'path not found');
      return {
        path: full,
        name: path.basename(full),
        target: item.link?.target || '',
        kind: item.link?.kind || (hard ? 'hard' : ''),
        hard,
      };
    }
    if (req.op !== 'link.edit' && req.op !== 'link.create')
      throw errorOf('invalid_request', 'unknown file operation');
    const editing = req.op === 'link.edit',
      destination = absolute(req.destination || full);
    if (editing && !item?.link && !hard)
      throw errorOf('invalid_request', 'path is not a link');
    if ((!editing || destination !== full) && entries.has(destination))
      throw errorOf('exists', 'destination exists');
    if (!parentExists(destination))
      throw errorOf('not_found', 'parent not found');
    const target = req.target || (req.hard && hard ? full : '');
    if (!target) throw errorOf('invalid_request', 'target path is required');
    const kind =
      n.info.os === 'windows' && destination.toLowerCase().endsWith('.lnk')
        ? 'shortcut'
        : 'symlink';
    let created: Item;
    if (req.hard) {
      const key = resolvePath(
        entries,
        path,
        path.resolve(path.dirname(destination), target),
      );
      const source = key ? entries.get(key) : undefined;
      if (!source || source.entry.type !== 'file')
        throw errorOf('invalid_request', 'hard links require a regular file');
      source.hardID ||= id();
      created = {
        entry: {
          ...source.entry,
          name: path.basename(destination),
          path: destination,
        },
        bytes: source.bytes,
        hardID: source.hardID,
      };
    } else {
      created = {
        entry: {
          name: path.basename(destination),
          path: destination,
          type: kind === 'shortcut' ? 'file' : 'symlink',
          link_kind: kind,
          mtime: new Date().toISOString(),
        },
        bytes: Buffer.alloc(0),
        link: { target, kind },
      };
    }
    if (editing) entries.delete(full);
    entries.set(destination, created);
    return { path: destination };
  }
  function forwardCall(
    method: string,
    nodeID: string,
    target: string,
    body: Record<string, unknown>,
  ) {
    const withStatus = (
      mapping: typeof forwards extends Map<string, infer T> ? T : never,
    ) => {
      const node = nodes().find((n) => n.id === mapping.node_id);
      const status =
        node && !allows(node, 'forward')
          ? 'disabled'
          : !node?.online
            ? 'node_offline'
            : mapping.target_port === 6661
              ? 'target_error'
              : 'ready';
      return {
        ...mapping,
        node_name: node?.name,
        status,
        error:
          status === 'target_error' ? 'Mock: target connection refused' : '',
      };
    };
    if (method === 'forwards.list') {
      return [...forwards.values()]
        .filter((f) => !nodeID || f.node_id === nodeID)
        .map(withStatus);
    }
    if (method === 'forwards.get') {
      const mapping = forwards.get(target);
      if (!mapping || mapping.node_id !== nodeID)
        throw mockError(404, 'mapping not found', 'not_found');
      return withStatus(mapping);
    }
    if (method === 'forwards.remove') {
      const mapping = forwards.get(target);
      if (!mapping) throw mockError(404, 'mapping not found', 'not_found');
      else {
        forwards.delete(mapping.id);
        publish({ topic: 'forwards', node_id: mapping.node_id }, mapping.id);
        return { ok: true };
      }
    }
    if (method === 'forwards.create' || method === 'forwards.update') {
      const existing =
        method === 'forwards.update' ? forwards.get(target) : undefined;
      if (method === 'forwards.update' && !existing) {
        throw mockError(404, 'mapping not found', 'not_found');
      }
      if (existing && body.node_id && body.node_id !== existing.node_id) {
        throw mockError(400, 'cannot change forward node');
      }
      const node = nodes().find(
        (n) => n.id === (existing ? existing.node_id : body.node_id),
      );
      if (!node || node.admission !== 'approved') {
        throw mockError(409, 'node not approved');
      }
      if (!allows(node, 'forward'))
        throw mockError(403, 'port forwarding disabled by Agent configuration');
      if (
        !['tcp', 'udp', 'tcp+udp'].includes(String(body.protocol)) ||
        !/^.+:\d+$/.test(String(body.listen_addr)) ||
        !body.target_host ||
        !Number.isInteger(body.target_port) ||
        Number(body.target_port) < 1 ||
        Number(body.target_port) > 65535
      ) {
        throw mockError(400, 'invalid mapping');
      }
      if (
        [...forwards.values()].some(
          (f) =>
            f.id !== existing?.id &&
            f.protocol
              .split('+')
              .some((p) => String(body.protocol).split('+').includes(p)) &&
            f.listen_addr === body.listen_addr,
        )
      ) {
        throw mockError(
          409,
          'forward listen address already configured',
          'forward_port_unavailable',
        );
      }
      if (String(body.listen_addr).endsWith(':6660')) {
        throw mockError(
          409,
          'Mock: address already in use',
          'forward_port_unavailable',
        );
      }
      const mapping = {
        id: existing ? existing.id : id(),
        node_id: node.id,
        name: String(body.name || body.listen_addr).trim(),
        protocol: String(body.protocol),
        listen_addr: String(body.listen_addr),
        target_host: String(body.target_host),
        target_port: Number(body.target_port),
        created_at: existing ? existing.created_at : new Date().toISOString(),
      };
      forwards.set(mapping.id, mapping);
      publish({ topic: 'forwards', node_id: mapping.node_id }, mapping.id);
      return withStatus(mapping);
    }
    throw mockError(405, 'method not allowed');
  }

  function textCall(
    nodeID: string,
    req: {
      op: string;
      path?: string;
      text?: {
        encoding?: string;
        bom?: boolean;
        version?: string;
        overwrite?: boolean;
      };
    },
    input: Buffer,
  ) {
    const node = transferNode(nodeID),
      { absolute, path } = paths(node),
      entries = tree(node);
    if (req.op === 'text.create') {
      const full = absolute(req.path || '');
      if (req.text?.encoding !== 'utf-8')
        throw mockError(422, 'Mock text saves support UTF-8', 'invalid_text');
      const content = req.text.bom
        ? Buffer.concat([Buffer.from([239, 187, 191]), input])
        : input;
      if (content.length > 2 << 20)
        throw mockError(413, 'encoded text exceeds 2 MiB', 'too_large');
      if (availableName(entries, path, full) !== full)
        throw mockError(409, 'destination exists', 'exists');
      metadataCall(nodeID, { op: 'create', path: full });
      const file = entries.get(full)!;
      file.bytes = content;
      file.entry.size = content.length;
      const text = {
        path: full,
        size: content.length,
        encoding: 'utf-8',
        bom: !!req.text.bom,
        version: version(content),
        readonly: false,
        download_only: false,
      };
      return { reply: { length: 0, text }, data: Buffer.alloc(0) };
    }
    const resolved = resolvePath(entries, path, absolute(req.path || ''));
    const item = resolved ? entries.get(resolved) : undefined;
    if (!item) throw mockError(404, 'path not found', 'not_found');
    if (item.entry.type !== 'file') throw mockError(400, 'not a regular file');
    if (req.op === 'text.save') {
      if ((item.entry.size || 0) > 2 << 20)
        throw mockError(413, 'file is read only', 'too_large');
      if (req.text?.encoding !== 'utf-8')
        throw mockError(422, 'Mock text saves support UTF-8', 'invalid_text');
      if (!req.text.overwrite && req.text.version !== version(bytes(item)))
        throw mockError(409, 'file changed', 'version_conflict');
      const content = req.text.bom
        ? Buffer.concat([Buffer.from([239, 187, 191]), input])
        : input;
      if (content.length > 2 << 20)
        throw mockError(413, 'encoded text exceeds 2 MiB', 'too_large');
      for (const linked of entries.values())
        if (linked === item || (item.hardID && linked.hardID === item.hardID)) {
          linked.bytes = content;
          linked.entry.size = content.length;
          linked.entry.mtime = new Date().toISOString();
        }
    }
    const size = item.entry.size || 0;
    if (req.op === 'text.preview') {
      const data = bytes(item).subarray(0, 10 << 20);
      return { reply: { length: data.length, size }, data };
    }
    const download_only = size > 10 << 20;
    const content = download_only ? Buffer.alloc(0) : bytes(item);
    if (content.includes(0) || content.includes(255))
      throw mockError(422, 'not valid text', 'invalid_text');
    const bom = content.subarray(0, 3).equals(Buffer.from([239, 187, 191]));
    const meta = {
      path: resolved,
      size,
      encoding: 'utf-8',
      bom,
      version: download_only ? '' : version(content),
      readonly: size > 2 << 20,
      download_only,
    };
    const data =
      req.op === 'text.read' ? content.subarray(bom ? 3 : 0) : Buffer.alloc(0);
    return { reply: { length: data.length, text: meta }, data };
  }
  return {
    transferCall,
    forwardCall,
    textCall,
    owns: (owner: string, session: string) =>
      owners.get(owner)?.session === session,
    downloadCall,
    metadataCall,
    directoryCall,
    publish,
    publishFiles,
    chinese: (owner: string) => owners.get(owner)?.chinese === true,
    open(socket: WebSocket, session: string, chinese: boolean) {
      const owner = id();
      const subscriptions = new Set<string>();
      const page = { socket, session, subscriptions, chinese };
      owners.set(owner, page);
      socket.on('message', (message, binary) => {
        if (binary) return;
        let request: UpdateScope & { type: string; language?: string };
        try {
          request = JSON.parse(message.toString());
        } catch {
          socket.close(1008, 'invalid request');
          return;
        }
        if (request.type === 'language') {
          page.chinese = request.language === 'zh';
        } else if (request.type === 'subscribe') {
          subscriptions.add(updateKey(request));
          socket.send(JSON.stringify({ ...request, type: 'subscribed' }));
        } else if (request.type === 'unsubscribe') {
          subscriptions.delete(updateKey(request));
        }
      });
      socket.send(JSON.stringify({ type: 'session', id: owner }));
      socket.once('close', () => closeOwner(owner));
      return owner;
    },
    removeNode(nodeID: string) {
      trees.delete(nodeID);
      for (const [key, mapping] of forwards)
        if (mapping.node_id === nodeID) forwards.delete(key);
      for (const task of uploads.values())
        if (task.node_id === nodeID) drop(task, true, 'node removed');
      for (const task of downloads.values())
        if (task.node_id === nodeID && task.state !== 'completed')
          drop(task, false, 'node removed');
    },
    offline() {
      for (const task of uploads.values()) drop(task, true, 'node offline');
      for (const task of downloads.values())
        if (task.state !== 'completed') drop(task, false, 'node offline');
    },
    reset() {
      for (const owner of owners.values())
        owner.socket.close(1000, 'mock reset');
      for (const owner of [...owners.keys()]) closeOwner(owner);
      trees.clear();
      forwards.clear();
      uploads.clear();
      downloads.clear();
    },
    handle(
      req: IncomingMessage,
      res: ServerResponse,
      url: URL,
      session?: string,
    ): boolean {
      const zh = chinese(req, url);
      const problem = (
        status: number,
        error: string,
        code = 'invalid_request',
      ) => json(res, status, { error: localized(zh, error, code), code });
      const parts = url.pathname.slice(5).split('/'),
        method = req.method;
      const nodeRoute = parts[0] === 'nodes' && parts[2] === 'preview';
      const owner = String(
          req.headers['x-probex-file-session'] ||
            url.searchParams.get('file_session') ||
            '',
        ),
        identity = owners.get(owner);
      if (!identity || identity.session !== session) {
        problem(403, 'file session required', 'owner_required');
        return true;
      }
      const node = nodeRoute
        ? nodes().find((n) => n.id === parts[1])
        : undefined;
      if (nodeRoute && (!node || !node.online)) {
        problem(409, 'node offline', 'node_unavailable');
        return true;
      }
      if (node && !allows(node, 'file_manager')) {
        problem(
          403,
          'file manager disabled by Agent configuration',
          'permission_denied',
        );
        return true;
      }
      if (!nodeRoute) {
        const task = downloads.get(parts[1]);
        if (
          parts[0] !== 'downloads' ||
          !task ||
          task.owner !== owner ||
          task.transport !== 'http'
        ) {
          problem(404, 'attachment not found', 'not_found');
          return true;
        }
        let item: Item;
        try {
          item = downloadItem(task);
        } catch (error) {
          const e = error as Error & { status: number; code: string };
          problem(e.status, e.message, e.code);
          return true;
        }
        const headers: Record<string, string | number> = {
          'Content-Type': 'application/octet-stream',
          'Content-Length': task.size,
          'Accept-Ranges': 'bytes',
          'X-Content-Type-Options': 'nosniff',
          'Content-Security-Policy': "sandbox; default-src 'none'",
          'Content-Disposition': `attachment; filename*=UTF-8''${encodeURIComponent(item.entry.name)}`,
        };
        if (method === 'HEAD') {
          res.writeHead(200, headers);
          res.end();
          return true;
        }
        if (method !== 'GET') {
          problem(405, 'method not allowed');
          return true;
        }
        if (req.headers.range) {
          const match = /^bytes=(\d+)-(\d*)$/.exec(req.headers.range);
          const start = Number(match?.[1]),
            end = match?.[2]
              ? Math.min(Number(match[2]), task.size - 1)
              : task.size - 1;
          if (!match || start > end) {
            res.writeHead(416, { 'Content-Range': `bytes */${task.size}` });
            res.end();
            return true;
          }
          headers['Content-Range'] = `bytes ${start}-${end}/${task.size}`;
          headers['Content-Length'] = end - start + 1;
          res.writeHead(206, headers);
          res.end(bytes(item).subarray(start, end + 1));
          return true;
        }
        if (task.response || !['queued', 'paused'].includes(task.state)) {
          problem(409, 'download already claimed', 'transfer_ended');
          return true;
        }
        task.response = res;
        task.bytes = bytes(item);
        if (task.state !== 'paused') task.state = 'running';
        res.writeHead(200, headers);
        res.flushHeaders();
        res.once('close', () => {
          if (task.state !== 'completed')
            drop(task, false, 'download connection lost');
        });
        stream(task);
        return true;
      }
      const { path, absolute } = paths(node!),
        full = absolute(url.searchParams.get('path') || ''),
        item = tree(node!).get(full);
      if (!item) {
        problem(404, 'path not found', 'not_found');
        return true;
      }
      if (item.entry.type !== 'file') {
        problem(400, 'not a regular file');
        return true;
      }
      {
        const mime =
          (
            {
              '.png': 'image/png',
              '.jpg': 'image/jpeg',
              '.jpeg': 'image/jpeg',
              '.gif': 'image/gif',
              '.webp': 'image/webp',
              '.svg': 'image/svg+xml',
              '.wav': 'audio/wav',
              '.mp3': 'audio/mpeg',
              '.webm': 'video/webm',
              '.mp4': 'video/mp4',
              '.pdf': 'application/pdf',
            } as Record<string, string>
          )[path.extname(full).toLowerCase()] || '';
        if (!mime) {
          problem(415, 'unsupported preview type');
          return true;
        }
        const content = bytes(item),
          range = req.headers.range?.match(/^bytes=(\d+)-(\d*)$/),
          start = range ? Number(range[1]) : 0,
          end = range?.[2]
            ? Math.min(Number(range[2]), content.length - 1)
            : content.length - 1;
        if (start >= content.length && range) {
          res.writeHead(416, { 'Content-Range': 'bytes */' + content.length });
          res.end();
          return true;
        }
        const headers: Record<string, string | number> = {
          'Content-Type': mime,
          'Content-Disposition': 'inline',
          'Content-Length': Math.max(0, end - start + 1),
          'Accept-Ranges': 'bytes',
          'X-Content-Type-Options': 'nosniff',
          'Content-Security-Policy':
            "sandbox; default-src 'none'; img-src data:; style-src 'unsafe-inline'; font-src data:",
        };
        if (range)
          headers['Content-Range'] = `bytes ${start}-${end}/${content.length}`;
        res.writeHead(range ? 206 : 200, headers);
        res.end(
          method === 'HEAD' ? undefined : content.subarray(start, end + 1),
        );
        return true;
      }
      problem(405, 'method not allowed');
      return true;
    },
  };
}
