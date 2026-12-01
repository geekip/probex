import { getContext, setContext } from 'svelte';

export type Tone = 'success' | 'error' | 'warning' | 'info';
export type Notify = (message: string, tone?: Tone) => void;

const key = Symbol('notice');
export const provideNotice = (notify: Notify) => setContext(key, notify);
export const useNotice = () => getContext<Notify>(key);
