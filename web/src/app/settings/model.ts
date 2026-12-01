import defaults from '../../../assets/settings-defaults.json';

export const fileColumns = {
  mtime: 'modifiedTime',
  type: 'fileType',
  size: 'fileSize',
  mode: 'fileMode',
  owner: 'fileOwner',
} as const;

export type BrowserSettings = {
  editor: {
    palette: string;
    font: string;
    fontSize: number;
    lineHeight: number;
    lineNumbers: boolean;
    wordWrap: boolean;
    tabWidth: number;
    indentation: 'spaces' | 'tabs';
    autoSave: boolean;
    previewLines: number;
  };
  terminal: {
    palette: string;
    font: string;
    fontSize: number;
    lineHeight: number;
    cursorStyle: 'block' | 'bar' | 'underline';
    cursorBlink: boolean;
    confirmPaste: boolean;
  };
  files: {
    hidden: boolean;
    columns: string[];
    sort: string;
    order: 'asc' | 'desc';
    directoriesFirst: boolean;
    rowHeight: number;
  };
  transfers: { conflict: 'ask' | 'skip' | 'replace' };
  shortcuts: Record<string, string>;
};

export function browserDefaults(): BrowserSettings {
  return structuredClone(globalDefaults.browser);
}

export type GlobalSettings = {
  browser: BrowserSettings;
  agent: { reportInterval: number };
  server: { commandTimeout: number; historyDays: number; sessionHours: number };
};

export type SettingsPatch = {
  browser?: {
    [K in keyof BrowserSettings]?: K extends 'shortcuts'
      ? BrowserSettings[K]
      : Partial<BrowserSettings[K]>;
  };
  agent?: Partial<GlobalSettings['agent']>;
  server?: Partial<GlobalSettings['server']>;
};

export const globalDefaults = defaults as GlobalSettings;
