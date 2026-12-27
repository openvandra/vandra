export function exitAddresses(value: string): string[] | undefined {
  if (value.length > 1024) return;
  const entries = value
    .trim()
    .split(/[\s,]+/)
    .filter(Boolean);
  return entries.length <= 16 ? entries : undefined;
}
