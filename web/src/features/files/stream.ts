import { FileError } from './api';
import { t } from '@/shared/settings.svelte';
import { openStream } from '@/shared/rpc';
import type { TextMeta } from './editor/types';

export type FileReply = {
  length: number;
  size?: number;
  path?: string;
  text?: TextMeta;
  upload?: {
    id: string;
    path: string;
    offset: number;
    size: number;
    state: string;
  };
  failure?: { code: string; message: string };
};
type Options = {
  owner: string;
  signal?: AbortSignal;
  input?: Blob | Uint8Array;
  onStart?: (reply: FileReply) => void;
  onChunk?: (bytes: Uint8Array) => void | Promise<void>;
};
type FileFrame =
  | { type: 'ack' }
  | { type: 'start' | 'done'; reply: FileReply }
  | { type: 'error'; status: number; code: string; error: string };

export function exchangeFile(
  node: string,
  request: object,
  { owner, signal, input, onStart, onChunk }: Options,
): Promise<FileReply> {
  signal?.throwIfAborted();
  const size = input instanceof Blob ? input.size : input?.byteLength || 0;
  let sent = 0;
  return new Promise((resolve, reject) => {
    const cleanup = () => signal?.removeEventListener('abort', abort);
    function fail(error: unknown) {
      cleanup();
      stream.cancel();
      reject(error);
    }
    function abort() {
      fail(signal!.reason);
    }
    function sendChunk() {
      if (!input || sent === size) return;
      const end = Math.min(size, sent + 32768);
      if (input instanceof Blob) {
        void input
          .slice(sent, end)
          .arrayBuffer()
          .then((bytes) => stream.write(new Uint8Array(bytes)))
          .catch(fail);
      } else {
        stream.write(input.subarray(sent, end));
      }
      sent = end;
    }
    const stream = openStream(
      'file.open',
      { node, request },
      {
        message(value) {
          const frame = value as FileFrame;
          try {
            switch (frame.type) {
              case 'ack':
                sendChunk();
                break;
              case 'start':
                onStart?.(frame.reply);
                break;
              case 'done':
                cleanup();
                resolve(frame.reply);
                break;
              case 'error':
                fail(new FileError(frame.status, frame.error, frame.code));
                break;
            }
          } catch (error) {
            fail(error);
          }
        },
        data(bytes) {
          void Promise.resolve()
            .then(async () => {
              if (!onChunk) throw new Error('Unexpected file data');
              await onChunk(bytes);
              stream.send('ack');
            })
            .catch(fail);
        },
        end(error) {
          cleanup();
          reject(error ?? new Error(t('fileSessionEnded')));
        },
      },
      owner,
    );
    signal?.addEventListener('abort', abort, { once: true });
    sendChunk();
  });
}
