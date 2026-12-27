// Keep keywire's bounded catalog and mirror capacities, as the web client does.
// Page subscriptions can overlap a conversation's during native view disposal.
export const nativeStateOptions = {
  collections: [],
  maxLogs: 2,
  maxPendingCommands: 8,
  maxPendingBytes: 256 * 1024,
};
