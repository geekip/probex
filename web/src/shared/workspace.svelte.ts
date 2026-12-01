import { createContext, untrack } from 'svelte';
import { ApiError, unauthorized } from './api';
import {
  attachManagement,
  detachManagement,
  handleReply,
  handleStreamData,
  handleStreamFrame,
} from './rpc';
import { language, t } from './settings.svelte';
import { updateKey, type UpdateNotice, type UpdateScope } from './updates';

export function createWorkspaceConnection() {
  let owner = $state('');
  let socket: WebSocket | undefined,
    ready: Promise<string> | undefined,
    closed = false;
  let reconnectTimer: ReturnType<typeof setTimeout> | undefined;
  let reconnectDelay = 1000;
  const listeners = new Map<
    string,
    {
      scope: UpdateScope;
      ready: boolean;
      callbacks: Set<(event: UpdateNotice) => void>;
    }
  >();
  function subscribe<T extends UpdateScope['topic']>(
    scope: UpdateScope & { topic: T },
    callback: (event: UpdateNotice<T>) => void,
  ) {
    const key = updateKey(scope);
    const notify = (event: UpdateNotice) => callback(event as UpdateNotice<T>);
    let listener = listeners.get(key);
    if (!listener) {
      listener = { scope, callbacks: new Set(), ready: false };
      listeners.set(key, listener);
      if (untrack(() => owner) && socket?.readyState === WebSocket.OPEN)
        socket.send(JSON.stringify({ type: 'subscribe', ...scope }));
    } else if (listener.ready) {
      const callbacks = listener.callbacks;
      queueMicrotask(() => {
        if (callbacks.has(notify))
          notify({ ...scope, type: 'subscribed' } as UpdateNotice);
      });
    }
    listener.callbacks.add(notify);
    return () => {
      listener.callbacks.delete(notify);
      if (listener.callbacks.size) return;
      listeners.delete(key);
      if (untrack(() => owner) && socket?.readyState === WebSocket.OPEN)
        socket.send(JSON.stringify({ type: 'unsubscribe', ...scope }));
    };
  }
  function reconnect() {
    if (closed || reconnectTimer !== undefined) return;
    reconnectTimer = setTimeout(async () => {
      reconnectTimer = undefined;
      if (closed || socket) return;
      try {
        if (!closed) await connect();
      } catch {
        reconnect();
      }
    }, reconnectDelay);
    reconnectDelay = Math.min(reconnectDelay * 2, 30000);
  }
  function setLanguage(value: ReturnType<typeof language>) {
    if (untrack(() => owner) && socket?.readyState === WebSocket.OPEN)
      socket.send(JSON.stringify({ type: 'language', language: value }));
  }
  function connect(): Promise<string> {
    if (
      socket &&
      (socket.readyState === WebSocket.OPEN ||
        socket.readyState === WebSocket.CONNECTING)
    )
      return ready!;
    closed = false;
    clearTimeout(reconnectTimer);
    reconnectTimer = undefined;
    ready = new Promise<string>((resolve, reject) => {
      const connection = new WebSocket(
        `${location.protocol === 'https:' ? 'wss:' : 'ws:'}//${location.host}/ws/manage`,
      );
      connection.binaryType = 'arraybuffer';
      socket = connection;
      connection.onmessage = (message) => {
        if (socket !== connection) return;
        if (message.data instanceof ArrayBuffer) {
          handleStreamData(message.data);
          return;
        }
        const frame = JSON.parse(message.data);
        if (frame.type === 'stream' || frame.type === 'stream.end') {
          handleStreamFrame(frame);
          return;
        }
        if (frame.type === 'response' || frame.type === 'part') {
          handleReply(frame);
          return;
        }
        if (frame.type === 'unauthenticated') {
          closed = true;
          reject(new ApiError(401, t('sessionExpired')));
          unauthorized();
          connection.close();
          return;
        }
        const event = frame as { type: string; id?: string };
        if (event.type === 'session') {
          owner = event.id!;
          setLanguage(language());
          attachManagement(connection, owner);
          reconnectDelay = 1000;
          for (const listener of listeners.values()) {
            listener.ready = false;
            connection.send(
              JSON.stringify({ type: 'subscribe', ...listener.scope }),
            );
          }
          resolve(owner);
        } else if ('topic' in frame) {
          const notice = frame as UpdateNotice;
          const listener = listeners.get(updateKey(notice));
          if (listener) {
            if (notice.type === 'subscribed') listener.ready = true;
            for (const callback of listener.callbacks) callback(notice);
          }
        }
      };
      connection.onerror = () => reject(new Error(t('fileSessionError')));
      connection.onclose = () => {
        detachManagement(connection);
        reject(new Error(t('fileSessionEnded')));
        if (socket !== connection) return;
        socket = undefined;
        owner = '';
        ready = undefined;
        for (const listener of listeners.values()) listener.ready = false;
        reconnect();
      };
    });
    return ready;
  }
  async function session() {
    if (!ready) throw new Error(t('fileSessionEnded'));
    return ready;
  }
  function close() {
    closed = true;
    clearTimeout(reconnectTimer);
    reconnectTimer = undefined;
    socket?.close();
    socket = undefined;
    ready = undefined;
    owner = '';
    for (const listener of listeners.values()) listener.ready = false;
  }
  return {
    get owner() {
      return owner;
    },
    connect,
    setLanguage,
    close,
    session,
    subscribe,
  };
}
export type WorkspaceConnection = ReturnType<typeof createWorkspaceConnection>;
export const [useWorkspace, provideWorkspace] =
  createContext<WorkspaceConnection>();
