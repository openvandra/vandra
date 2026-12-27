// Keywire 0.6.2 accepts a 3 MiB roster (its TypeScript API does not export
// that limit). This envelope fits its maximum roster after hex expansion,
// JSON delimiters and identity metadata. Roster validity belongs to keywire;
// persistence must not impose separate record-count or per-record policies.
export const IDENTITY_BYTES = 2 * (3 * 1024 * 1024) + 64 * 1024;
