import { effect, keyboardFrame, Storage } from "nsh";

/** Lets a phone check see the software keyboard: a press proves little without it. */
export function reportKeyboard() {
  effect(() => {
    void Storage.setItem("keyboard", String(Math.round(keyboardFrame().height)));
  });
}
