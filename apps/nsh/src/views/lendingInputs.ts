export function validLendingOffer(
  label: string,
  selected: readonly string[],
  days: string,
): boolean {
  const duration = Number(days);
  return (
    !!label.trim() &&
    selected.length > 0 &&
    Number.isInteger(duration) &&
    duration >= 1 &&
    duration <= 366
  );
}
