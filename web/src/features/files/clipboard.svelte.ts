import type { FileEntry } from './api';

// Clipboard entries belong to one node's filesystem.
export const clipboard = $state({
  nodeID: '',
  nodeName: '',
  marker: '',
  cut: false,
  entries: [] as FileEntry[],
});

// Only references held by this tab can be pasted as node files.
export function copyNodeEntries(
  nodeID: string,
  nodeName: string,
  cut: boolean,
  entries: FileEntry[],
) {
  const marker =
    'probex:clipboard:' + crypto.getRandomValues(new Uint32Array(4)).join('-');
  Object.assign(clipboard, {
    nodeID,
    nodeName,
    marker,
    cut,
    entries: entries.map((entry) => ({ ...entry })),
  });
  const write = (event: ClipboardEvent) => {
    if (!event.clipboardData) return;
    event.preventDefault();
    event.clipboardData.setData('text/plain', marker);
  };
  // A synchronous copy event also works on HTTP, where navigator.clipboard is unavailable.
  document.addEventListener('copy', write);
  try {
    document.execCommand('copy');
  } finally {
    document.removeEventListener('copy', write);
  }
}
