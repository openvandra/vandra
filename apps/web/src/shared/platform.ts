type Navigator = {
  platform?: string;
  maxTouchPoints?: number;
  userAgentData?: { platform?: string };
};

// onMac says whether the page runs on a Mac, in a browser or the app. An
// iPad says "MacIntel" too, but has touch points.
export const onMac = (nav: Navigator = globalThis.navigator as Navigator) =>
  /^mac/i.test(nav.userAgentData?.platform || nav.platform || "") && (nav.maxTouchPoints ?? 0) <= 1;
