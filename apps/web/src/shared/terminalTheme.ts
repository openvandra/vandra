import type { ITheme } from "@xterm/xterm";

// xterm paints its own cells. Give it the resolved page and syntax colors.
export function terminalTheme(host: HTMLElement): ITheme {
  const style = getComputedStyle(host);
  const token = (name: string) => style.getPropertyValue(`--${name}`).trim();
  return {
    background: style.backgroundColor,
    foreground: token("foreground"),
    cursor: token("foreground"),
    cursorAccent: style.backgroundColor,
    selectionBackground: token("border"),
    selectionForeground: token("foreground"),
    red: token("code-tag"),
    green: token("code-string"),
    yellow: token("code-type"),
    blue: token("code-number"),
    magenta: token("code-function"),
    cyan: token("code-property"),
    brightBlack: token("muted-foreground"),
    brightRed: token("destructive"),
    brightGreen: token("success"),
    brightYellow: token("warning"),
    brightBlue: token("info"),
    brightMagenta: token("code-keyword"),
    brightCyan: token("code-property"),
  };
}
