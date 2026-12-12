import { draftOwner, sameDevice } from "./draftStorage.ts";

export const maxSteps = 16;
const key = "vandra.flow";
const utf8 = new TextEncoder();

export function validFlow(prompts: unknown): prompts is string[] {
  if (!Array.isArray(prompts) || prompts.length < 2 || prompts.length > maxSteps) return false;
  let total = 0;
  for (const prompt of prompts) {
    if (typeof prompt !== "string" || !prompt.trim() || prompt.includes("\0")) return false;
    const size = utf8.encode(prompt).length;
    total += size;
    if (size > 65536 || total > 262144) return false;
  }
  return true;
}

export interface FlowTemplate {
  prompts: string[];
  pauseBefore: number[];
}

function validTemplate({ prompts, pauseBefore }: FlowTemplate) {
  return (
    validFlow(prompts) &&
    Array.isArray(pauseBefore) &&
    pauseBefore.length < prompts.length &&
    pauseBefore.every((n) => Number.isInteger(n) && n >= 2 && n <= prompts.length) &&
    new Set(pauseBefore).size === pauseBefore.length
  );
}

// One reusable template per browser device. Never persist agent permissions.
export function loadFlow(): FlowTemplate | null {
  try {
    const saved = JSON.parse(localStorage.getItem(key) ?? "null");
    const owner = draftOwner();
    if (saved?.epoch === owner.epoch && sameDevice(owner) && validTemplate(saved))
      return { prompts: saved.prompts, pauseBefore: saved.pauseBefore };
  } catch {
    // A flow can still run without local storage.
  }
  return null;
}

export function saveFlow(template: FlowTemplate | null): boolean {
  try {
    const owner = draftOwner();
    if (!sameDevice(owner)) return false;
    if (template === null) localStorage.removeItem(key);
    else if (validTemplate(template)) {
      const { prompts, pauseBefore } = template;
      localStorage.setItem(key, JSON.stringify({ epoch: owner.epoch, prompts, pauseBefore }));
    } else return false;
    return true;
  } catch {
    return false;
  }
}
