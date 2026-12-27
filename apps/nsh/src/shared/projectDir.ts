export type Placed = { cwd: string; checkout: string };

// projectDir is the project a session, or a past one, belongs to: a git
// worktree's main checkout, so a repository's worktrees share it, or else
// its own directory.
export const projectDir = (x: Placed) => x.checkout || x.cwd;
