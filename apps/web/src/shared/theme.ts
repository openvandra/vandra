import { followColorScheme } from "./colorScheme.ts";

// The theme colour is what runs to the window's top edge, and the macOS app
// colours its title bar with it: the sidebar where one is shown, the page's
// background elsewhere.
const themeColor = document.createElement("meta");
themeColor.name = "theme-color";
document.head.append(themeColor);

let sidebars = 0;
const paint = () => {
  themeColor.content = getComputedStyle(document.documentElement)
    .getPropertyValue(sidebars ? "--sidebar" : "--background")
    .trim();
};

// sidebarAtEdge holds the theme colour at the sidebar's until released.
export function sidebarAtEdge(): () => void {
  sidebars++;
  paint();
  return () => {
    sidebars--;
    paint();
  };
}

export const colorScheme = followColorScheme(
  matchMedia("(prefers-color-scheme: dark)"),
  document.documentElement,
  paint,
  localStorage,
);
