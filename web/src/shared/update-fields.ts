export function updateFields<T extends object>(current: T, next: T) {
  for (const key of Object.keys(current) as (keyof T)[])
    if (!(key in next)) delete current[key];
  for (const key of Object.keys(next) as (keyof T)[])
    if (!Object.is(current[key], next[key])) current[key] = next[key];
}

export function reconcileRows<T extends object>(
  current: T[],
  snapshot: T[],
  key: (row: T) => string,
  patch = updateFields<T>,
) {
  const previous = new Map(current.map((row) => [key(row), row]));
  const rows = snapshot.map((row) => {
    const existing = previous.get(key(row));
    if (!existing) return row;
    if (existing !== row) patch(existing, row);
    return existing;
  });
  return rows.length === current.length &&
    rows.every((row, i) => row === current[i])
    ? current
    : rows;
}
