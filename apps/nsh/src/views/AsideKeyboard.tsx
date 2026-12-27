import { type JSX, Keyboard, keyboardFrame, platform, View } from "nsh";

/**
 * What stands beside a composer and does not scroll: while the software
 * keyboard is up, a tap on it only puts the keyboard away. Scroll views and
 * the bars of agentui see to theirs themselves. Nothing is laid over it, so a
 * screen reader reads it as before.
 */
export function AsideKeyboard(props: { class?: string; children?: JSX.Element }) {
  // Lower than this is a hardware keyboard's bar of shortcuts.
  const up = () => platform.idiom !== "desktop" && keyboardFrame().height > 100;
  return (
    <View
      class={props.class}
      accessible={false}
      focusable={false}
      style={{ pointerEvents: up() ? "box-only" : "auto" }}
      onPress={() => {
        if (up()) Keyboard.dismiss();
      }}
    >
      {props.children}
    </View>
  );
}
