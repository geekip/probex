export type TextMeta = {
  path: string;
  size: number;
  encoding: 'auto' | 'utf-8' | 'gbk';
  bom: boolean;
  version: string;
  readonly: boolean;
  download_only: boolean;
};
