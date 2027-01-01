import { AgentMark } from "./views/AgentMark.tsx";
import { ProviderMark } from "./views/VendorMark.tsx";

export function providerAgentMark(id: string) {
  return <AgentMark id={id} />;
}

export function providerVendorMark(id: string) {
  return <ProviderMark id={id} />;
}
