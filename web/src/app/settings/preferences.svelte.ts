import { rpc } from '@/shared/rpc';
import {
  browserDefaults,
  type BrowserSettings,
  type GlobalSettings,
  type SettingsPatch,
} from './model';
import { editorThemes, terminalThemes } from './palettes';

export const browserSettings = $state<BrowserSettings>({
  ...browserDefaults(),
  title: document.title,
});

function apply(settings: GlobalSettings) {
  const { editor, terminal } = settings.browser;
  settings.browser.shortcuts ??= {};
  if (!Object.hasOwn(editorThemes, editor.palette)) editor.palette = 'default';
  if (!Object.hasOwn(terminalThemes, terminal.palette))
    terminal.palette = 'default';
  const incoming = settings.browser;
  browserSettings.title = incoming.title;
  for (const key of ['editor', 'terminal', 'files', 'transfers'] as const) {
    for (const [field, value] of Object.entries(incoming[key])) {
      const group = browserSettings[key] as Record<string, unknown>;
      const current = group[field];
      if (
        Array.isArray(value) &&
        Array.isArray(current) &&
        value.length === current.length &&
        value.every((item, index) => item === current[index])
      )
        continue;
      if (current !== value) group[field] = value;
    }
  }
  for (const key of Object.keys(browserSettings.shortcuts))
    if (!Object.hasOwn(incoming.shortcuts, key))
      delete browserSettings.shortcuts[key];
  Object.assign(browserSettings.shortcuts, incoming.shortcuts);
  return settings;
}

export async function loadSettings() {
  return apply(await rpc<GlobalSettings>('settings.get'));
}

export async function resetSettings() {
  return apply(await rpc<GlobalSettings>('settings.reset'));
}

export async function saveSettings(patch: SettingsPatch) {
  return apply(await rpc<GlobalSettings>('settings.update', { params: patch }));
}
