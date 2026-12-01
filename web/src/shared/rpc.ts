import { ApiError } from '@/shared/api';
import { t } from '@/shared/settings.svelte';

type Reply = {
  id: string;
  type: 'response' | 'part';
  result?: unknown;
  data?: string;
  error?: { status: number; code: string; message: string };
};

type Pending = {
  parts: Uint8Array[];
  finish: (reply?: Reply) => void;
};

let socket: WebSocket | undefined;
let streamOwner = '';
let sequence = 0;
let streamSequence = 0;
const pending = new Map<string, Pending>();

type StreamCallbacks = {
  message: (frame: unknown) => void;
  data: (bytes: Uint8Array) => void;
  end: (error?: Error) => void;
};
const streams = new Map<number, StreamCallbacks>();

export function openStream(
  type: 'file.open' | 'terminal.open',
  frame: object,
  callbacks: StreamCallbacks,
  owner?: string,
) {
  const connection = socket;
  if (
    connection?.readyState !== WebSocket.OPEN ||
    (owner !== undefined && owner !== streamOwner)
  )
    throw new Error(t('fileSessionEnded'));
  const stream = ++streamSequence;
  const send = (type: string, frame?: unknown) =>
    connection.send(JSON.stringify({ type, stream, frame }));
  streams.set(stream, callbacks);
  try {
    send(type, frame);
  } catch (failure) {
    streams.delete(stream);
    throw failure;
  }
  const open = () =>
    streams.has(stream) && connection.readyState === WebSocket.OPEN;
  return {
    open,
    send(frame: unknown) {
      if (open()) send('stream', frame);
    },
    write(bytes: Uint8Array) {
      if (!open()) return;
      const packet = new Uint8Array(4 + bytes.length);
      new DataView(packet.buffer).setUint32(0, stream);
      packet.set(bytes, 4);
      connection.send(packet);
    },
    cancel() {
      if (open()) send('stream.cancel');
      streams.delete(stream);
    },
  };
}

export type BrowserStream = ReturnType<typeof openStream>;

export function handleStreamData(data: ArrayBuffer) {
  if (data.byteLength <= 4) return;
  streams.get(new DataView(data).getUint32(0))?.data(new Uint8Array(data, 4));
}

export function handleStreamFrame(event: {
  type: 'stream' | 'stream.end';
  stream: number;
  frame?: unknown;
}) {
  const callbacks = streams.get(event.stream);
  if (!callbacks) return;
  if (event.type === 'stream') callbacks.message(event.frame);
  else {
    streams.delete(event.stream);
    callbacks.end(
      typeof event.frame === 'string' ? new Error(event.frame) : undefined,
    );
  }
}

export function attachManagement(connection: WebSocket, owner: string) {
  socket = connection;
  streamOwner = owner;
}

export function detachManagement(connection: WebSocket) {
  if (connection !== socket) return;
  socket = undefined;
  streamOwner = '';
  for (const call of pending.values()) call.finish();
  const active = [...streams.values()];
  streams.clear();
  for (const stream of active) stream.end(new Error(t('fileSessionEnded')));
}

export function handleReply(reply: Reply) {
  const call = pending.get(reply.id);
  if (reply.type === 'part' && reply.data) {
    call?.parts.push(Uint8Array.from(atob(reply.data), (c) => c.charCodeAt(0)));
  } else {
    call?.finish(reply);
  }
}

export function rpc<T>(
  method: string,
  options: {
    node?: string;
    target?: string;
    params?: object;
    signal?: AbortSignal;
  } = {},
): Promise<T> {
  const { signal, ...args } = options;
  const connection = socket;
  if (!connection || connection.readyState !== WebSocket.OPEN)
    return Promise.reject(new Error(t('fileSessionEnded')));
  signal?.throwIfAborted();
  const id = String(++sequence);
  return new Promise<T>((resolve, reject) => {
    const parts: Uint8Array[] = [];
    function cleanup() {
      signal?.removeEventListener('abort', abort);
      pending.delete(id);
    }
    function abort() {
      cleanup();
      reject(signal!.reason);
    }
    pending.set(id, {
      parts,
      finish(reply) {
        cleanup();
        if (!reply) return reject(new Error(t('fileSessionEnded')));
        const e = reply.error;
        if (e) return reject(new ApiError(e.status, e.message, e.code));
        try {
          if (!parts.length) return resolve(reply.result as T);
          const decoder = new TextDecoder();
          const json =
            parts.map((p) => decoder.decode(p, { stream: true })).join('') +
            decoder.decode();
          resolve(JSON.parse(json));
        } catch (error) {
          reject(error);
        }
      },
    });
    signal?.addEventListener('abort', abort, { once: true });
    try {
      connection.send(JSON.stringify({ type: 'request', id, method, ...args }));
    } catch (error) {
      cleanup();
      reject(error);
    }
  });
}
