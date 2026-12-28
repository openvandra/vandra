// Only the renderer knows which controls and option labels are visible.
// Never include event metadata or hidden context, even with an older Node.
type Action = {
  label: string;
  name: string;
  userMessage?: string;
  displayContext: Record<string, unknown>;
  visibleValues?: string[];
};

export function formatActionReply(action: Action) {
  const label = action.label.trim() || "Action";
  const values = (action.visibleValues ?? []).map((value) => value.trim()).filter(Boolean);
  const summary = values.length ? `${label} (${values.join(", ")})` : label;
  return { summary, replyText: `Selected: ${summary}` };
}
