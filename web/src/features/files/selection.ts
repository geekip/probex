import Selecto from 'selecto';

import type { FileEntry } from './api';

type SelectionOptions = {
  entries: FileEntry[];
  rowHeight: number;
  statusOffset: number;
  disabled: boolean;
  selection: string[];
  onchange: (paths: string[]) => void;
};

export function selectRows(element: HTMLElement, options: SelectionOptions) {
  const rows = () => [
    ...element.querySelectorAll<HTMLElement>(
      'tbody tr[data-file-path]:not([data-parent])',
    ),
  ];
  let origin = 0;
  let retained: string[] = [];
  const rowAt = (clientY: number) => {
    const table = element.querySelector('table')!;
    const top = element.getBoundingClientRect().top + element.clientTop;
    const header = table.tHead!.getBoundingClientRect().height;
    // The parent directory and status precede the selectable rows.
    return (
      Math.floor(
        (clientY - top + element.scrollTop - header - options.statusOffset) /
          options.rowHeight,
      ) - 1
    );
  };
  function publish(clientY: number) {
    if (options.disabled) return;
    const current = rowAt(clientY);
    const start = Math.max(0, Math.min(origin, current));
    const end = Math.max(0, Math.max(origin, current) + 1);
    const paths = new Set(retained);
    for (const entry of options.entries.slice(start, end))
      paths.add(entry.path);
    options.onchange([...paths]);
  }
  const selecto = new Selecto({
    dragContainer: element,
    className: 'file-selection-box',
    selectableTargets: [rows],
    selectByClick: false,
    hitRate: 0,
    boundContainer: element,
    checkOverflow: true,
    preventDefault: true,
    preventClickEventOnDrag: true,
    continueSelectWithoutDeselect: true,
    scrollOptions: { container: element, threshold: 24, throttleTime: 16 },
    dragCondition: ({ inputEvent }) => {
      const event = inputEvent as MouseEvent;
      if (
        options.disabled ||
        event.type !== 'mousedown' ||
        event.button !== 0 ||
        (event.target as Element).closest('button, thead, .file-status-row')
      )
        return false;
      element.querySelector('table')?.focus({ preventScroll: true });
      origin = rowAt(event.clientY);
      retained =
        event.ctrlKey || event.metaKey || event.shiftKey
          ? options.selection
          : [];
      selecto.setSelectedTargets(
        rows().filter((row) =>
          options.selection.includes(row.dataset.filePath!),
        ),
      );
      selecto.continueSelect = event.ctrlKey || event.metaKey || event.shiftKey;
      return true;
    },
  });
  selecto
    .on('select', ({ inputEvent, rect }) => {
      if (rect.width && rect.height) publish(inputEvent.clientY);
    })
    .on('selectEnd', ({ isClick, inputEvent }) => {
      if (!isClick) publish(inputEvent.clientY);
      else if (!(inputEvent.target as Element).closest('[data-file-path]'))
        options.onchange([]);
    })
    .on('scroll', ({ direction }) => {
      element.scrollBy(direction[0] * 16, direction[1] * 16);
    });
  return {
    update(value: SelectionOptions) {
      options = value;
    },
    destroy() {
      selecto.destroy();
    },
  };
}
