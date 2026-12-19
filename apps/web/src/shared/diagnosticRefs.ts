import { validId } from "@vandra/app";

const publicKey = /^[0-9a-f]{64}$/;

// Keep only protocol identifiers for matching. A request belongs to one
// session, and a session id is local to its Node.
export function diagnosticRefs(
  node: string | undefined,
  id: string,
  request?: string,
  device?: string,
) {
  const session = node && publicKey.test(node) && validId(id) ? node + id : undefined;
  return {
    session,
    request:
      session && request && (validId(request) || /^[0-9a-f]{32}$/.test(request))
        ? session + request
        : undefined,
    device: device && publicKey.test(device) ? device : undefined,
  };
}

export type DiagnosticRefs = ReturnType<typeof diagnosticRefs>;

// Number only the entries in this report. No identifier or mapping is
// copied to the clipboard or shared between reports.
export function diagnosticLabels() {
  function label(name: string) {
    const numbers = new Map<string, number>();
    return (id: string) => {
      if (!numbers.has(id)) numbers.set(id, numbers.size + 1);
      return `<${name}-${numbers.get(id)}>`;
    };
  }
  const session = label("session");
  const request = label("request");
  const device = label("device");
  return (refs?: DiagnosticRefs) =>
    (refs?.session ? ` session=${session(refs.session)}` : "") +
    (refs?.request ? ` request=${request(refs.request)}` : "") +
    (refs?.device ? ` actor=${device(refs.device)}` : "");
}
