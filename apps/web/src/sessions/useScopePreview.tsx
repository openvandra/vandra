import { HugeiconsIcon } from "@hugeicons/react";
import { type ReactNode, useEffect, useRef, useState } from "react";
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

// The place tabs also keep touch choices private until Done. Watch only
// the host tab so its discovery error cannot replace another Node's list.
function TouchHostIcon({
  children,
  onShown,
}: {
  children: ReactNode;
  onShown: (selected: boolean) => void;
}) {
  const icon = useRef<HTMLSpanElement>(null);
  useEffect(() => {
    const tab = icon.current?.closest("button[aria-pressed]");
    if (!tab) return;
    const read = () => onShown(tab.getAttribute("aria-pressed") === "true");
    read();
    const observer = new MutationObserver(read);
    observer.observe(tab, { attributeFilter: ["aria-pressed"] });
    return () => observer.disconnect();
  }, [onShown]);
  return (
    <span className="contents" ref={icon}>
      {children}
    </span>
  );
}

export function useScopePreview(open: boolean) {
  const touch = useTouchFirst() && open;
  const [host, setHost] = useState<boolean>();
  const [agent, setAgent] = useState<string>();
  useEffect(() => {
    if (!open || !touch) {
      setAgent(undefined);
      setHost(undefined);
    }
  }, [open, touch]);
  return {
    agent: touch ? agent : undefined,
    host: touch ? host : undefined,
    hostIcon: (icon: ReactNode) =>
      touch ? <TouchHostIcon onShown={setHost}>{icon}</TouchHostIcon> : icon,
    icon: (id: string) => (touch ? <TouchScopeIcon id={id} onShown={setAgent} /> : agentIcon(id)),
  };
}
