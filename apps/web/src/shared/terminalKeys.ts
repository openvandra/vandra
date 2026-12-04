export const modifiers = { Shift: 1, Alt: 2, Ctrl: 4 };

const cursors: Record<string, string> = {
  "↑": "A",
  "↓": "B",
  "→": "C",
  "←": "D",
  Home: "H",
  End: "F",
};
const editing: Record<string, number> = { Ins: 2, Del: 3, PgUp: 5, PgDn: 6 };
const functionCodes = [11, 12, 13, 14, 15, 17, 18, 19, 20, 21, 23, 24];
export const functionKeys = functionCodes.map((_, i) => `F${i + 1}`);

export function modifiedText(text: string, mods: number): string {
  if (!mods || text.length !== 1) return text;
  let key = text;
  if (mods & modifiers.Shift) {
    const plain = "`1234567890-=[]\\;',./";
    const shifted = '~!@#$%^&*()_+{}|:"<>?';
    const index = plain.indexOf(text);
    key = index < 0 ? text.toUpperCase() : shifted.charAt(index);
  }
  if (mods & modifiers.Ctrl) {
    const code = key.toUpperCase().charCodeAt(0);
    if (code >= 64 && code <= 95) key = String.fromCharCode(code & 31);
    else if (key === "\x7f") key = "\b";
    else if (key === " " || key === "2") key = "\x00";
    else if (key >= "3" && key <= "7") key = String.fromCharCode(Number(key) + 24);
    else if (key === "?" || key === "8") key = "\x7f";
  }
  return mods & modifiers.Alt ? `\x1b${key}` : key;
}

export function terminalKey(key: string, mods: number, applicationCursor: boolean): string {
  const fn = functionKeys.indexOf(key);
  const cursor = cursors[key] ?? (fn >= 0 && fn < 4 ? "PQRS"[fn] : undefined);
  if (cursor) {
    if (mods) return `\x1b[1;${mods + 1}${cursor}`;
    return `\x1b${applicationCursor || fn >= 0 ? "O" : "["}${cursor}`;
  }
  const number = editing[key] ?? functionCodes[fn];
  if (number) return `\x1b[${number}${mods ? `;${mods + 1}` : ""}~`;
  if (key === "Tab" && mods & modifiers.Shift) return "\x1b[Z";
  if (key === "Backspace") return modifiedText(mods & modifiers.Ctrl ? "\b" : "\x7f", mods);
  if (key.startsWith("Ctrl+")) return modifiedText(key.slice(5), mods | modifiers.Ctrl);
  const literal: Record<string, string> = { Esc: "\x1b", Enter: "\r", Tab: "\t", Space: " " };
  return modifiedText(literal[key] ?? key, mods);
}
