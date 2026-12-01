import { language } from './settings.svelte';

export class ApiError extends Error {
  constructor(
    public status: number,
    message: string,
    public code?: string,
  ) {
    super(message);
  }
}
export let unauthorized: () => void = () => {};
export function onUnauthorized(handler: () => void) {
  unauthorized = handler;
}
export async function api<T>(
  path: string,
  options: RequestInit = {},
): Promise<T> {
  const headers = new Headers(options.headers);
  headers.set('Content-Type', 'application/json');
  headers.set('Accept-Language', language());
  const response = await fetch(`/api/${path}`, { ...options, headers });
  const value = await response.json();
  if (response.status === 401) unauthorized();
  if (!response.ok) {
    throw new ApiError(
      response.status,
      value.error || `HTTP ${response.status}`,
      value.code,
    );
  }
  return value;
}
export function output(value?: string) {
  return value
    ? new TextDecoder().decode(
        Uint8Array.from(atob(value), (c) => c.charCodeAt(0)),
      )
    : '';
}
