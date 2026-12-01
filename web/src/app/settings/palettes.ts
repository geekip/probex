import { tags, tagHighlighter, type Tag } from '@lezer/highlight';
import type { ITheme } from '@xterm/xterm';

type TextStyle = {
  color?: string;
  fontStyle?: string;
  fontWeight?: string;
  textDecoration?: string;
  textUnderlinePosition?: string;
  borderBottom?: string;
};
type EditorPalette = {
  foreground?: string;
  styles: (TextStyle & { tag: string | string[] })[];
};
type Theme<T> = {
  name: string;
  nameZh?: string;
  palette: { light: T; dark: T };
};
type TerminalPalette = Omit<ITheme, 'background'>;

function byName<T>(files: Record<string, Theme<T>>) {
  return Object.fromEntries(
    Object.entries(files).map(([file, theme]) => [
      file.split('/').at(-1)!.slice(0, -5),
      theme,
    ]),
  );
}

export const editorThemes = byName(
  import.meta.glob<Theme<EditorPalette>>(
    '../../../assets/themes/editor/*.json',
    { eager: true, import: 'default' },
  ),
);
export const terminalThemes = byName(
  import.meta.glob<Theme<TerminalPalette>>(
    '../../../assets/themes/terminal/*.json',
    { eager: true, import: 'default' },
  ),
);

export function editorColors(palette: string, dark: boolean) {
  return (editorThemes[palette] ?? editorThemes.default).palette[
    dark ? 'dark' : 'light'
  ];
}

function syntaxTag(id: string): Tag {
  const [name, ...base] = id.split(':');
  const tag = tags[name as keyof typeof tags];
  return typeof tag === 'function' ? tag(syntaxTag(base.join(':'))) : tag;
}

export function editorSyntaxStyles(palette: EditorPalette) {
  return palette.styles.map(({ tag, ...style }) => ({
    tag: Array.isArray(tag) ? tag.map(syntaxTag) : syntaxTag(tag),
    ...style,
  }));
}

export function editorPreviewColors(palette: EditorPalette) {
  const styles = editorSyntaxStyles(palette);
  const highlight = tagHighlighter(
    styles.map(({ tag }, index) => ({ tag, class: String(index) })),
  );
  function styleFor(tag: Tag): TextStyle {
    const index = highlight.style([tag]);
    return index === null ? {} : styles[Number(index)];
  }
  return {
    foreground: palette.foreground,
    comment: styleFor(tags.lineComment),
    keyword: styleFor(tags.definitionKeyword),
    name: styleFor(tags.definition(tags.variableName)),
    number: styleFor(tags.integer),
    string: styleFor(tags.string),
  };
}

export function terminalTheme(palette: string, dark: boolean): ITheme {
  return {
    selectionBackground: dark ? '#3b3b3b' : '#d4d4d4',
    ...(terminalThemes[palette] ?? terminalThemes.default).palette[
      dark ? 'dark' : 'light'
    ],
    background: dark ? '#181818' : '#ffffff',
  };
}
