import type { BrowserPage } from "@/components/browser";

// outputPage is a command's output to open beside the conversation.
export function outputPage(id: string, title: string, output: string): BrowserPage {
  return { id: `output:${id}`, title, content: { type: "terminal", output } };
}

// codePage is code to open beside the conversation, by what it says.
export function codePage(code: string, language: string, title = language): BrowserPage {
  return { id: `code:${language}:${hash(code)}`, title, content: { type: "code", code, language } };
}

// hash tells pieces of code apart, to open each in one tab.
function hash(s: string): string {
  let h = 2166136261;
  for (let i = 0; i < s.length; i++) h = Math.imul(h ^ s.charCodeAt(i), 16777619);
  return (h >>> 0).toString(36);
}
