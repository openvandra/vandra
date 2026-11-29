import { MessageDivider, MessageDividerAction } from "@/components/message-divider";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { useFold } from "@/hooks/use-fold";
import { t } from "../shared/messages.ts";
import { Markdown } from "./Markdown.tsx";
import type { Entry } from "./model.ts";

// Compaction marks where the agent summarized the conversation so far;
// the summary is what it goes on from.
export function Compaction({ entry: e }: { entry: Entry & { kind: "compaction" } }) {
  const [open, setOpen] = useFold(e.id, false);
  const label = t(e.live ? "compaction.running" : "compaction.done");
  if (!e.summary) return <MessageDivider running={e.live}>{label}</MessageDivider>;
  return (
    <Collapsible open={open} onOpenChange={setOpen}>
      <MessageDivider running={e.live}>
        {label}
        <CollapsibleTrigger render={<MessageDividerAction />}>
          {t(open ? "compaction.hide" : "compaction.show")}
        </CollapsibleTrigger>
      </MessageDivider>
      <CollapsibleContent>
        <Markdown text={e.summary} streaming={false} />
      </CollapsibleContent>
    </Collapsible>
  );
}
