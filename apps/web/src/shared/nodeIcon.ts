import { AndroidIcon, AppleIcon, ComputerIcon, WindowsNewIcon } from "@hugeicons/core-free-icons";

type Icon = typeof ComputerIcon;

// nodeIcon is the icon for a Node's or device's operating system: a
// Hugeicons icon, "tux" for Linux, which Hugeicons lacks, or fallback if the
// system is unknown.
export function nodeIcon(os: string | undefined, fallback: Icon = ComputerIcon): Icon | "tux" {
  switch (os) {
    case "macos":
    case "ios":
      return AppleIcon;
    case "windows":
      return WindowsNewIcon;
    case "linux":
      return "tux";
    case "android":
      return AndroidIcon;
    default:
      return fallback;
  }
}
