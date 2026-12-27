export type EndpointPolicy = "macos" | "ios" | "android";

export function validateEndpoint(value: string, _policy: EndpointPolicy): string {
  if (value.length > 2048 || /[\s\\]/.test(value)) throw new Error("Invalid Node address.");
  const url = new URL(value);
  if (
    !["ws:", "wss:"].includes(url.protocol) ||
    !url.hostname ||
    url.username ||
    url.password ||
    url.hash ||
    url.search
  )
    throw new Error("Use a WebSocket address without credentials, a query, or a fragment.");
  return value;
}
