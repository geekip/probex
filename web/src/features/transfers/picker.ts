import type { PickedFile } from './store.svelte';
import { t } from '@/shared/settings.svelte';

export async function droppedFiles(
  items: DataTransferItem[],
  fileList: File[] = [],
) {
  const files: PickedFile[] = [],
    directories: string[] = [];
  async function visit(entry: FileSystemEntry, path: string): Promise<void> {
    if (entry.isFile) {
      const file = await new Promise<File>((resolve, reject) =>
        (entry as FileSystemFileEntry).file(resolve, reject),
      );
      files.push({ file, relative: path });
      return;
    }
    const reader = (entry as FileSystemDirectoryEntry).createReader();
    let count = 0;
    for (;;) {
      const children = await new Promise<FileSystemEntry[]>((resolve, reject) =>
        reader.readEntries(resolve, reject),
      );
      if (!children.length) break;
      count += children.length;
      for (const child of children) await visit(child, path + '/' + child.name);
    }
    if (!count) directories.push(path);
  }
  // Both drop and paste release their data store when the event returns.
  const entries = items
    .filter((item) => item.kind === 'file')
    .map((item) => ({
      entry: item.webkitGetAsEntry?.(),
      file: item.getAsFile(),
    }));
  if (!entries.length) {
    for (const file of fileList) entries.push({ entry: null, file });
  }
  for (const { entry, file } of entries) {
    if (entry) await visit(entry, entry.name);
    else if (file) {
      // Some browsers expose a directory as an unreadable File.
      try {
        await file.slice(0, 1).arrayBuffer();
      } catch (error) {
        if (error instanceof DOMException && error.name === 'NotReadableError')
          throw new Error(t('localPasteUnavailable'));
        throw error;
      }
      files.push({ file, relative: file.webkitRelativePath || file.name });
    } else throw new Error(t('localPasteUnavailable'));
  }
  return { files, directories };
}
