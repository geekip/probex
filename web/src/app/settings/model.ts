import defaults from '../../../assets/settings-defaults.json';

export const fileColumns = {
  mtime: 'modifiedTime',
  type: 'fileType',
  size: 'fileSize',
  mode: 'fileMode',
  owner: 'fileOwner',
} as const;

export type BrowserSettings = {
  title: string;
  editor: {
    palette: string;
    font: string;
    font_size: number;
    line_height: number;
    line_numbers: boolean;
    word_wrap: boolean;
    tab_width: number;
    indentation: 'spaces' | 'tabs';
    auto_save: boolean;
    preview_lines: number;
  };
  terminal: {
    palette: string;
    font: string;
    font_size: number;
    line_height: number;
    cursor_style: 'block' | 'bar' | 'underline';
    cursor_blink: boolean;
    confirm_paste: boolean;
  };
  files: {
    hidden: boolean;
    columns: string[];
    sort: string;
    order: 'asc' | 'desc';
    directories_first: boolean;
    row_height: number;
  };
  transfers: { conflict: 'ask' | 'skip' | 'replace' };
  shortcuts: Record<string, string>;
};

export function browserDefaults(): BrowserSettings {
  return structuredClone(globalDefaults.browser);
}

export type GlobalSettings = {
  browser: BrowserSettings;
  agent: { report_interval: number };
  server: {
    command_timeout: number;
    command_history_days: number;
    session_hours: number;
  };
};

export type SettingsPatch = {
  browser?: {
    [K in keyof BrowserSettings]?: K extends 'title' | 'shortcuts'
      ? BrowserSettings[K]
      : Partial<BrowserSettings[K]>;
  };
  agent?: Partial<GlobalSettings['agent']>;
  server?: Partial<GlobalSettings['server']>;
};

export const globalDefaults = defaults as GlobalSettings;
