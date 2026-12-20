export function buildVersion(value?: string) {
  return value && /^v?\d{1,4}\.\d{1,4}\.\d{1,6}$/.test(value) ? value : "unknown";
}
