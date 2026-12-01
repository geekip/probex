import { EventEmitter } from 'node:events';
import type WebSocket from 'ws';
import { message as localized } from './language';

export type MockStreamSocket = {
  readonly readyState: number;
  send(data: string | Buffer): void;
  close(code?: number, reason?: string): void;
  on(
    event: 'message' | 'close',
    listener: (data: Buffer, binary: boolean) => void,
  ): void;
};

type StreamFrame = {
  type: 'file.open' | 'terminal.open' | 'stream' | 'stream.cancel';
  stream: number;
  frame?: unknown;
};
type OpenRequest = { node: string; cwd?: string; request?: object };

export function mockStreams(
  ws: WebSocket,
  chinese: () => boolean,
  open: (
    socket: MockStreamSocket,
    type: 'file.open' | 'terminal.open',
    request: OpenRequest,
  ) => void,
) {
  const streams = new Map<
    number,
    {
      route: EventEmitter;
      socket: MockStreamSocket;
      node: string;
      terminal: boolean;
    }
  >();
  const sendFrame = (stream: number, type: string, frame?: unknown) => {
    if (ws.readyState === 1) ws.send(JSON.stringify({ type, stream, frame }));
  };
  ws.on('message', (raw, binary) => {
    if (binary) {
      const packet = Buffer.from(raw as Buffer);
      if (packet.length <= 4) return;
      const id = packet.readUInt32BE(0);
      const stream = streams.get(id);
      stream?.route.emit('message', packet.subarray(4), true);
      if (stream?.terminal && streams.has(id))
        sendFrame(id, 'stream', { type: 'term_input_ack' });
      return;
    }
    let message: StreamFrame;
    try {
      message = JSON.parse(raw.toString());
    } catch {
      ws.close(1008, 'invalid workspace frame');
      return;
    }
    const id = message.stream;
    if (message.type === 'stream.cancel') {
      streams.get(id)?.socket.close();
      return;
    }
    if (message.type === 'stream') {
      if (message.frame === undefined) {
        streams.get(id)?.socket.close();
        return;
      }
      streams
        .get(id)
        ?.route.emit(
          'message',
          Buffer.from(
            typeof message.frame === 'string'
              ? message.frame
              : JSON.stringify(message.frame),
          ),
          false,
        );
      return;
    }
    if (message.type !== 'file.open' && message.type !== 'terminal.open')
      return;
    if (!id || streams.has(id) || streams.size >= 48) {
      sendFrame(id, 'stream.end', localized(chinese(), 'stream unavailable'));
      return;
    }
    const request = message.frame as OpenRequest;
    const route = new EventEmitter();
    const socket: MockStreamSocket = {
      get readyState() {
        return streams.has(id) ? ws.readyState : 3;
      },
      send(data) {
        if (socket.readyState !== 1) return;
        if (typeof data === 'string') {
          sendFrame(id, 'stream', JSON.parse(data));
        } else {
          const prefix = Buffer.alloc(4);
          prefix.writeUInt32BE(id);
          ws.send(Buffer.concat([prefix, data]));
        }
      },
      close() {
        if (!streams.delete(id)) return;
        sendFrame(id, 'stream.end');
        route.emit('close');
      },
      on(event, listener) {
        route.on(event, listener);
      },
    };
    streams.set(id, {
      route,
      socket,
      node: request.node,
      terminal: message.type === 'terminal.open',
    });
    open(socket, message.type, request);
  });
  ws.once('close', () => {
    for (const stream of streams.values()) stream.socket.close();
  });
  return {
    closeNode(node: string) {
      for (const stream of streams.values())
        if (stream.node === node) stream.socket.close();
    },
  };
}
