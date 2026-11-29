import { useRef } from "react";

// focusOnOpen tells whether a field takes the focus as its view opens:
// not where the pointer is a finger, whose on-screen keyboard would rise
// at once over what the view shows. There it comes up when the field is
// tapped.
export const focusOnOpen = (): boolean => !matchMedia("(pointer: coarse)").matches;

// useDialogFocus is a dialog's focus as it opens, its props: on a touch
// screen the dialog itself, not its first field. Opened from a menu, a
// dialog is not known to be opened by touch, and would focus the field.
export function useDialogFocus<T extends HTMLElement = HTMLDivElement>() {
  const ref = useRef<T>(null);
  return focusOnOpen() ? { ref } : { ref, initialFocus: ref };
}
