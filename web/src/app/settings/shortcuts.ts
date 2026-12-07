import type { Message } from '@/shared/settings.svelte';
import defaults from '../../../assets/shortcut-defaults.json';

export const shortcutGroups = {
  editor: 'editor',
  terminal: 'terminalConnection',
  files: 'fileManager',
} satisfies Record<string, Message>;

export type Command = keyof typeof defaults;
type Scope = keyof typeof shortcutGroups;
export type Actions = Partial<Record<string, () => void>>;
export const commands = {
  save: ['editor', 'save'],
  save_as: ['editor', 'saveAs'],
  search_editor: ['editor', 'search'],
  copy_terminal: ['terminal', 'copySelection'],
  paste_terminal: ['terminal', 'paste'],
  search_terminal: ['terminal', 'search'],
  clear_terminal: ['terminal', 'clearTerminal'],
  open_file: ['files', 'openFile'],
  cut_files: ['files', 'cutFiles'],
  copy_files: ['files', 'copySelection'],
  paste_files: ['files', 'paste'],
  search_files: ['files', 'searchFiles'],
  copy_path: ['files', 'copyPath'],
  delete_files: ['files', 'deleteFiles'],
  select_files: ['files', 'shortcutSelectAll'],
} satisfies Record<Command, [Scope, Message]>;
const allCommands = Object.keys(commands) as Command[];
export const isMac = () => /Mac|iPhone|iPad/.test(navigator.platform);

export function defaultShortcut(id: Command) {
  return defaults[id];
}

export function shortcut(overrides: Record<string, string>, id: Command) {
  return overrides[id] ?? defaultShortcut(id);
}

export function shortcutLabel(binding: string) {
  const mac = isMac();
  const keys: Record<string, string> = {
    Mod: mac ? '⌘' : 'Ctrl',
    Alt: mac ? '⌥' : 'Alt',
    Shift: mac ? '⇧' : 'Shift',
    ArrowLeft: '←',
    ArrowRight: '→',
    ArrowUp: '↑',
    ArrowDown: '↓',
  };
  return binding
    .split('+')
    .map((key) => keys[key] ?? key)
    .join('+');
}

export function keystroke(event: KeyboardEvent) {
  if (
    event.isComposing ||
    event.getModifierState('AltGraph') ||
    !event.key ||
    [
      'Control',
      'Alt',
      'Meta',
      'Shift',
      'Process',
      'Dead',
      'Unidentified',
    ].includes(event.key)
  )
    return '';
  const mac = isMac();
  const key =
    event.key === ' '
      ? 'Space'
      : event.key.length === 1
        ? event.key.toUpperCase()
        : event.key;
  return [
    mac ? event.metaKey && 'Mod' : event.ctrlKey && 'Mod',
    mac && event.ctrlKey && 'Ctrl',
    !mac && event.metaKey && 'Meta',
    event.altKey && 'Alt',
    event.shiftKey && 'Shift',
    key,
  ]
    .filter(Boolean)
    .join('+');
}

export function browserReserved(binding: string) {
  return [
    'Mod+W',
    'Mod+Shift+W',
    'Mod+R',
    'Mod+Shift+R',
    'Mod+T',
    'Mod+Shift+T',
    'Mod+L',
    'Mod+N',
    'Mod+Shift+N',
    'Mod+K',
    'F5',
    'F11',
    'F12',
  ].includes(binding);
}

export function shortcutConflicts(
  overrides: Record<string, string>,
  id: Command,
  binding: string,
) {
  return binding
    ? allCommands.filter(
        (other) =>
          other !== id &&
          commands[id][0] === commands[other][0] &&
          shortcut(overrides, other) === binding,
      )
    : [];
}

export function shortcutsFor(
  scope: Scope,
  overrides: () => Record<string, string>,
  actions: (event: KeyboardEvent) => Actions,
) {
  const scoped = allCommands.filter((id) => commands[id][0] === scope);
  return (event: KeyboardEvent) => {
    if (
      event.defaultPrevented ||
      event.isComposing ||
      document.querySelector(
        '[data-dialog-content][data-state="open"], [data-alert-dialog-content][data-state="open"], [aria-modal="true"]',
      )
    )
      return false;
    const key = keystroke(event);
    if (!key) return false;
    const bindings = overrides();
    const available = actions(event);
    const command = scoped.find(
      (id) => available[id] && shortcut(bindings, id) === key,
    );
    if (!command) return false;
    event.preventDefault();
    event.stopPropagation();
    if (!event.repeat) available[command]?.();
    return true;
  };
}
