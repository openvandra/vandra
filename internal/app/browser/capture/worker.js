// streamOf gives the Node a stream of the tab of a DevTools target, for
// the capture page to take within seconds; it opens that page first.
globalThis.streamOf = async (target) => {
  const tab = (await chrome.debugger.getTargets()).find((t) => t.id === target)?.tabId;
  if (tab === undefined) throw new Error("no such page");
  if (!(await chrome.offscreen.hasDocument())) {
    await chrome.offscreen.createDocument({
      url: "capture.html",
      reasons: ["USER_MEDIA"],
      justification: "Streams pages to the Node.",
    });
  }
  return chrome.tabCapture.getMediaStreamId({ targetTabId: tab });
};
