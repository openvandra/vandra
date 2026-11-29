import type { MessageKey } from "../shared/messages.ts";

const minPassword = 8;
const maxPassword = 128;

// passwordProblem is what is wrong with a password for the Node, as a
// message, or undefined: 8 to 128 UTF-8 bytes, as the Node takes.
export function passwordProblem(password: string): MessageKey | undefined {
  const bytes = new TextEncoder().encode(password).length;
  if (bytes < minPassword) return "password.short";
  if (bytes > maxPassword) return "password.long";
  return undefined;
}
