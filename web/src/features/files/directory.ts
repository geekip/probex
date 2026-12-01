import type { FileEntry } from './api';
import { exchangeFile } from './stream';

type FileCall = Parameters<typeof exchangeFile>[1];
type Options = Parameters<typeof exchangeFile>[2];

export async function fileMetadata<T>(
  node: string,
  request: FileCall,
  owner: string,
  signal?: AbortSignal,
): Promise<T> {
  const decoder = new TextDecoder('utf-8', { fatal: true });
  let text = '';
  await exchangeFile(node, request, {
    owner,
    signal,
    onChunk(chunk) {
      text += decoder.decode(chunk, { stream: true });
    },
  });
  return JSON.parse(text + decoder.decode());
}

async function streamRecords<T>(
  node: string,
  request: FileCall,
  options: Options,
  onRecords: (records: T[]) => void,
) {
  const decoder = new TextDecoder('utf-8', { fatal: true });
  let tail = '';
  const reply = await exchangeFile(node, request, {
    ...options,
    onChunk(chunk) {
      const lines = (tail + decoder.decode(chunk, { stream: true })).split(
        '\n',
      );
      tail = lines.pop()!;
      if (lines.length) onRecords(lines.map((line) => JSON.parse(line) as T));
    },
  });
  if (tail + decoder.decode()) throw new Error('Incomplete file record');
  return reply;
}

export function listDirectory(
  node: string,
  path: string,
  initial: boolean,
  resolve: boolean,
  options: Options,
  onEntries: (entries: FileEntry[]) => void,
) {
  return streamRecords(
    node,
    { op: 'list', path, initial, resolve },
    options,
    onEntries,
  );
}

export type BatchItem = {
  path: string;
  destination?: string;
  recursive?: boolean;
};
export type BatchResult = {
  path: string;
  destination?: string;
  type?: FileEntry['type'];
  failure?: { code: string; error: string };
};

export async function fileBatch(
  node: string,
  action: 'remove' | 'rename' | 'copy' | 'mkdir' | 'stat',
  items: BatchItem[],
  owner: string,
  {
    signal,
    keepBoth = false,
  }: { signal?: AbortSignal; keepBoth?: boolean } = {},
) {
  const input = new Blob(items.map((item) => JSON.stringify(item) + '\n'));
  const results: BatchResult[] = [];
  await streamRecords<BatchResult>(
    node,
    {
      op: 'batch',
      action,
      length: input.size,
      keep_both: keepBoth || undefined,
    },
    { owner, signal, input },
    (rows) => results.push(...rows),
  );
  return results;
}
