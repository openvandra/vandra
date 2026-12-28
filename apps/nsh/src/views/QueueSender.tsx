import type { QueuedMessage } from "@vandra/app";
import { Text } from "agentui/native";
import { computed, View } from "nsh";
import { receivedEnvelope } from "../queue-message.ts";
import { AgentMark } from "./AgentMark.tsx";

// The native queue uses the full "from" string for filtering and speech.
// Render only local marks and plain text in the width it reserves.
export function queueSender(entries: () => readonly QueuedMessage[]) {
  const agents = computed(() => {
    const result = new Map<string, string>();
    for (const entry of entries()) {
      const envelope = receivedEnvelope(entry);
      if (envelope) result.set(String(entry.id), envelope.from.agent ?? "");
    }
    return result;
  });
  return (item: { id: string; from?: string | null }) => (
    <View class="flex-row min-w-0 max-w-full shrink items-center gap-1">
      <AgentMark id={agents().get(item.id) ?? ""} />
      <Text class="min-w-0 shrink truncate">{item.from}</Text>
    </View>
  );
}
