import type { MockStreamSocket } from './streams';
import { message } from './language';
import { mockError, type workspace } from './workspace';
import type { FileChange } from '@/shared/updates';

type Workspace = ReturnType<typeof workspace>;
type Request = Parameters<Workspace['transferCall']>[1] &
  Parameters<Workspace['metadataCall']>[1] &
  Parameters<Workspace['directoryCall']>[1] &
  Parameters<Workspace['textCall']>[1];

export function fileSocket(
  socket: MockStreamSocket,
  files: Workspace,
  owner: string,
  setup?: { node: string; request: object },
) {
  let request: Request | undefined;
  let node = '';
  const input: Buffer[] = [];
  let received = 0;
  let output: Buffer | undefined;
  let sent = 0;
  let reply: object;

  function mutation(op: string, path: string, destination = ''): FileChange {
    switch (op) {
      case 'rename':
        return { kind: 'rename', path, destination };
      case 'remove':
        return { kind: 'remove', path };
      case 'copy':
        return { kind: 'upsert', path: destination };
      default:
        return { kind: 'upsert', path };
    }
  }

  const send = (frame: object) => socket.send(JSON.stringify(frame));
  function advance() {
    if (!output) throw mockError(400, 'unexpected acknowledgement');
    if (sent < output.length) {
      const end = Math.min(output.length, sent + 32768);
      socket.send(output.subarray(sent, end));
      sent = end;
    } else {
      send({ type: 'done', reply });
      socket.close();
    }
  }
  function run(req: Request) {
    const data = Buffer.concat(input);
    const changes: FileChange[] = [];
    if (req.op === 'list' || req.op === 'batch') {
      const records = data
        .toString('utf8')
        .split('\n')
        .filter(Boolean)
        .map((line) => JSON.parse(line));
      const result = files.directoryCall(node, req, records);
      output = Buffer.from(
        result.records
          .map((item) => {
            const zh = files.chinese(owner);
            if ('failure' in item && item.failure)
              item = {
                ...item,
                failure: {
                  ...item.failure,
                  error: message(zh, item.failure.error, item.failure.code),
                },
              };
            if ('link_error' in item && item.link_error)
              item = {
                ...item,
                link_error: message(zh, item.link_error, 'link_unavailable'),
              };
            return JSON.stringify(item) + '\n';
          })
          .join(''),
      );
      reply = { length: output.length, path: result.path };
      if (req.op === 'batch' && req.action !== 'stat')
        for (const row of result.records)
          if (!('failure' in row && row.failure))
            changes.push(
              mutation(
                req.action!,
                row.path,
                'destination' in row ? row.destination : undefined,
              ),
            );
    } else if (
      req.op === 'text.read' ||
      req.op === 'text.preview' ||
      req.op === 'text.save' ||
      req.op === 'text.create'
    ) {
      const result = files.textCall(node, req, data);
      output = result.data;
      reply = result.reply;
      if (req.op === 'text.save' || req.op === 'text.create')
        changes.push({
          kind: req.op === 'text.create' ? 'upsert' : 'content',
          path: result.reply.text!.path!,
        });
    } else if (
      req.op.startsWith('upload.') ||
      req.op === 'download.read' ||
      req.op === 'node.copy'
    ) {
      const result = files.transferCall(node, req, owner, data);
      output = result.data || Buffer.alloc(0);
      reply = result.reply;
      if (req.op === 'node.copy' && result.reply.path)
        changes.push({ kind: 'upsert', path: result.reply.path });
      const uploaded = (reply as { upload?: { path: string; state: string } })
        .upload;
      if (req.op === 'upload.commit' && uploaded?.state === 'completed')
        changes.push({ kind: 'upsert', path: uploaded.path });
    } else {
      const result = files.metadataCall(node, req);
      output =
        req.op === 'permissions.set'
          ? Buffer.alloc(0)
          : Buffer.from(JSON.stringify(result));
      reply = { length: output.length };
      if (['create', 'mkdir', 'rename', 'copy', 'remove'].includes(req.op))
        changes.push(mutation(req.op, req.path!, req.destination));
      if (req.op === 'permissions.set')
        changes.push({
          kind: 'permissions',
          path: req.path!,
          recursive: req.recursive,
        });
      if (req.op === 'link.create' || req.op === 'link.edit') {
        const moved = req.destination && req.destination !== req.path;
        changes.push(
          mutation(moved ? 'rename' : 'create', req.path!, req.destination),
        );
        if (req.hard && req.target)
          changes.push({ kind: 'upsert', path: req.target });
      }
    }
    files.publishFiles(node, owner, changes);
    send({ type: 'start', reply });
    advance();
  }
  function receive(raw: Buffer, binary: boolean) {
    try {
      if (!request) {
        const setup = JSON.parse(raw.toString());
        request = setup.request as Request;
        node = setup.node;
        const n = request.length || 0;
        if (!Number.isSafeInteger(n) || n < 0 || n > 8 << 20)
          throw mockError(400, 'invalid input length');
        if (!n) run(request);
      } else if (binary) {
        const chunk = Buffer.from(raw as Buffer);
        received += chunk.length;
        if (
          !chunk.length ||
          chunk.length > 32768 ||
          received > (request.length || 0)
        )
          throw mockError(400, 'invalid file chunk');
        input.push(chunk);
        send({ type: 'ack' });
        if (received === request.length) run(request);
      } else if (raw.toString() === 'ack') advance();
      else throw mockError(400, 'invalid file frame');
    } catch (error) {
      const e = error as Error & { status?: number; code?: string };
      send({
        type: 'error',
        status: e.status || 400,
        code: e.code || 'invalid_request',
        error: message(
          files.chinese(owner),
          e.message,
          e.code || 'invalid_request',
        ),
      });
      socket.close();
    }
  }
  socket.on('message', receive);
  if (setup) receive(Buffer.from(JSON.stringify(setup)), false);
}
