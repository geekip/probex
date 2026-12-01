import { ApiError } from '@/shared/api';
export type FileEntry = {
  hidden?: boolean;
  name: string;
  path: string;
  type: 'file' | 'directory' | 'symlink' | 'special';
  link_kind?: 'symlink' | 'shortcut' | 'hard';
  link_target_type?: 'file' | 'directory';
  link_error?: string;
  size?: number;
  mtime?: string;
  mode?: string;
  uid?: number;
  gid?: number;
  owner?: string;
  group?: string;
};
export function directoryTarget(entry?: FileEntry | null) {
  return (
    !!entry &&
    (entry.type === 'directory' ||
      entry.link_target_type === 'directory' ||
      !!entry.link_error)
  );
}
export type FileLink = {
  path: string;
  name: string;
  target: string;
  kind: '' | 'symlink' | 'shortcut' | 'hard';
  hard: boolean;
};
export class FileError extends ApiError {
  declare code: string;

  constructor(status: number, message: string, code: string) {
    super(status, message, code);
  }
}
export function validFileName(name: string, windows: boolean) {
  return (
    !!name &&
    name !== '.' &&
    name !== '..' &&
    !name.includes('/') &&
    (!windows || !name.includes('\\'))
  );
}
export function remoteJoin(
  directory: string,
  relative: string,
  windows: boolean,
) {
  return windows
    ? directory.replace(/[\\/]+$/, '') + '\\' + relative.replaceAll('/', '\\')
    : directory.replace(/\/+$/, '') + '/' + relative;
}
export function parentPath(path: string, windows: boolean) {
  const value = path.replace(windows ? /[\\/]+$/ : /\/+$/, '');
  if (windows && /^[A-Za-z]:$/.test(value)) return '';
  const index = windows
    ? Math.max(value.lastIndexOf('\\'), value.lastIndexOf('/'))
    : value.lastIndexOf('/');
  if (index < 0) return '';
  if (windows && index === 2 && value[1] === ':') return value.slice(0, 3);
  return value.slice(0, index) || '/';
}
export function pathWithin(path: string, directory: string, windows: boolean) {
  const normalize = (value: string) =>
    windows ? value.replaceAll('\\', '/').toLowerCase() : value;
  const entry = normalize(path);
  const parent = normalize(directory);
  return (
    entry === parent ||
    entry.startsWith(parent.endsWith('/') ? parent : parent + '/')
  );
}
