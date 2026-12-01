import { remoteJoin } from './api';
import { fileBatch } from './directory';
import type { PickedFile } from '@/features/transfers/store.svelte';
import { t } from '@/shared/settings.svelte';

export type UploadSelection = {
  target: string;
  files: PickedFile[];
  directories: string[];
};
export type UploadConflict = {
  relative: string;
  kind: 'file' | 'directory' | 'blocked';
  error?: string;
};
export type UploadPlan = {
  target: string;
  owner: string;
  files: PickedFile[];
  directories: string[];
  conflicts: UploadConflict[];
};

export async function checkUpload(
  nodeID: string,
  selection: UploadSelection,
  windows: boolean,
  owner: string,
  signal: AbortSignal,
): Promise<UploadPlan> {
  const children = new Map<string, Map<string, PickedFile | null>>();
  function add(relative: string, file: PickedFile | null) {
    if (windows && /[\\:]/.test(relative))
      throw new Error(`${relative}: ${t('invalidFileName')}`);
    const slash = relative.lastIndexOf('/');
    const parent = slash < 0 ? '' : relative.slice(0, slash);
    const siblings =
      children.get(parent) ?? new Map<string, PickedFile | null>();
    if (siblings.has(relative)) {
      if (file || siblings.get(relative))
        throw new Error(`${relative}: ${t('fileNameExists')}`);
      return;
    }
    siblings.set(relative, file);
    children.set(parent, siblings);
    if (parent) add(parent, null);
  }
  for (const file of selection.files) add(file.relative, file);
  for (const directory of selection.directories) add(directory, null);

  const plan: UploadPlan = {
    target: selection.target,
    owner,
    files: [],
    directories: [],
    conflicts: [],
  };
  const paths = [...children.values()].flatMap((siblings) =>
    [...siblings.keys()].map((relative) => ({
      path: remoteJoin(selection.target, relative, windows),
    })),
  );
  const rows = await fileBatch(nodeID, 'stat', paths, owner, { signal });
  const byPath = new Map(rows.map((row) => [row.path, row]));
  let parents = [''];
  while (parents.length) {
    const next: string[] = [];
    for (const parent of parents) {
      for (const [relative, file] of children.get(parent) ?? []) {
        const existing = byPath.get(
          remoteJoin(selection.target, relative, windows),
        )!;
        if (existing.failure) {
          plan.conflicts.push({
            relative,
            kind: 'blocked',
            error: existing.failure.error,
          });
          continue;
        }
        if (existing.type && existing.type !== (file ? 'file' : 'directory')) {
          plan.conflicts.push({ relative, kind: 'blocked' });
        } else if (file) {
          if (existing.type) plan.conflicts.push({ relative, kind: 'file' });
          plan.files.push({ ...file, overwrite: !!existing.type });
        } else {
          if (!existing.type) plan.directories.push(relative);
          else if (!parent || !children.has(relative))
            plan.conflicts.push({ relative, kind: 'directory' });
          next.push(relative);
        }
      }
    }
    parents = next;
  }
  return plan;
}

export async function createUploadDirectories(
  nodeID: string,
  plan: UploadPlan,
  windows: boolean,
  signal: AbortSignal,
) {
  if (!plan.directories.length) return [];
  return fileBatch(
    nodeID,
    'mkdir',
    plan.directories.map((relative) => ({
      path: remoteJoin(plan.target, relative, windows),
    })),
    plan.owner,
    { signal },
  );
}
