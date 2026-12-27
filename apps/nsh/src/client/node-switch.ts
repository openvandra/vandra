/**
 * Goes to one Node at a time. A client refuses to be sent elsewhere while it
 * goes to a Node or is coming back, so what is asked for meanwhile waits for
 * that, and is left out if it is no longer wanted by then. comingBack is what to
 * wait for of the latter: once only, for the client to say what is wrong if it
 * still refuses.
 */
export function nodeSwitch(
  select: (node: string) => Promise<void>,
  comingBack: () => Promise<void> | undefined,
) {
  let going: Promise<void> | undefined;
  return async (node: string, wanted: () => boolean): Promise<void> => {
    while (going) await going;
    const back = wanted() ? comingBack() : undefined;
    if (back) await back;
    while (going) await going;
    if (!wanted()) return;
    const selected = select(node);
    const over = () => {
      going = undefined;
    };
    going = selected.then(over, over);
    await selected;
  };
}
