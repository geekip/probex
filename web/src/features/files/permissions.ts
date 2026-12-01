export type Principal = { id: string; name?: string };

export type FilePermissions = {
  user: Principal;
  group: Principal;
  users?: Principal[];
  groups?: Principal[];
  mode?: number;
  editable: boolean;
  directory: boolean;
  rules?: {
    principal?: Principal;
    type: number;
    mask: number;
    flags: number;
  }[];
  unrestricted?: boolean;
};

export function principalLabel(account: Principal) {
  return account.name ? `${account.name}[${account.id}]` : account.id || '—';
}

export function formatMode(mode: number) {
  return [0, 1, 2]
    .map((row) => {
      const rights = (mode >> (6 - 3 * row)) & 7;
      const special = mode & (0o4000 >> row);
      const symbol = row === 2 ? 't' : 's';
      return (
        (rights & 4 ? 'r' : '-') +
        (rights & 2 ? 'w' : '-') +
        (special
          ? rights & 1
            ? symbol
            : symbol.toUpperCase()
          : rights & 1
            ? 'x'
            : '-')
      );
    })
    .join('');
}

export function parseMode(value: string) {
  const text = value.trim();
  const mode =
    /^[-dlcbps][r-]/.test(text) && text.length === 10 ? text.slice(1) : text;
  if (!/^[r-][w-][xsS-][r-][w-][xsS-][r-][w-][xtT-]$/.test(mode))
    return undefined;
  let result = 0;
  for (let row = 0; row < 3; row++) {
    const [read, write, execute] = mode.slice(row * 3, row * 3 + 3);
    const rights =
      (read === 'r' ? 4 : 0) +
      (write === 'w' ? 2 : 0) +
      ('xst'.includes(execute) ? 1 : 0);
    result |= rights << (6 - 3 * row);
    if ('sStT'.includes(execute)) result |= 0o4000 >> row;
  }
  return result;
}
