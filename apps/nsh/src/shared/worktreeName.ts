// worktreeName is the name the Node gives an unnamed worktree's branch
// made at, as this device tells time: vandra/MMdd-HHmm, or with -2, -3, …
// after it where the repository has that branch already.
export function worktreeName(at: Date, taken: ReadonlySet<string>): string {
  const two = (n: number) => String(n).padStart(2, "0");
  const base = `vandra/${two(at.getMonth() + 1)}${two(at.getDate())}-${two(at.getHours())}${two(at.getMinutes())}`;
  let name = base;
  for (let n = 2; taken.has(name); n++) name = `${base}-${n}`;
  return name;
}
