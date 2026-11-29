// browserOS names this browser's operating system as roster records do: from
// the User-Agent Client Hints platform where the browser has one, else from
// the user agent; empty if neither says.
export function browserOS(platform: string | undefined, userAgent: string): string {
  switch (platform) {
    case "macOS":
      return "macos";
    case "iOS":
      return "ios";
    case "Windows":
      return "windows";
    case "Linux":
      return "linux";
    case "Android":
      return "android";
  }
  if (platform) return "";
  if (/iPhone|iPad|iPod/.test(userAgent)) return "ios";
  if (/Android/.test(userAgent)) return "android";
  if (/Windows/.test(userAgent)) return "windows";
  if (/Macintosh|Mac OS X/.test(userAgent)) return "macos";
  if (/CrOS/.test(userAgent)) return "";
  if (/Linux/.test(userAgent)) return "linux";
  return "";
}
