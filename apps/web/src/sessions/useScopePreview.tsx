import { HugeiconsIcon } from "@hugeicons/react";
import { useEffect, useRef, useState } from "react";
import { useTouchFirst } from "@/hooks/use-touch-first";
import { agentIcon, agentMark } from "./agentIcon.tsx";

// Touch keeps the draft agent private until Done. Only the icon in the
// current scope row represents that draft. Rendering the list of agents
// must not start model probes for every installed agent.
function TouchScopeIcon({ id, onShown }: { id: string; onShown: (id: string) => void }) {
  const icon = useRef<SVGSVGElement>(null);
  useEffect(() => {
    if (icon.current?.closest("[data-slot=model-picker-scope]")) onShown(id);
  }, [id, onShown]);
  return <HugeiconsIcon ref={icon} icon={agentMark(id)} strokeWidth={2} />;
}

export function useScopePreview(open: boolean) {
  const touch = useTouchFirst();
  const [agent, setAgent] = useState<string>();
  useEffect(() => {
    if (!open || !touch) setAgent(undefined);
  }, [open, touch]);
  return {
    agent: touch ? agent : undefined,
    icon: (id: string) => (touch ? <TouchScopeIcon id={id} onShown={setAgent} /> : agentIcon(id)),
  };
}
