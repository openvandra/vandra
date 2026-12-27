import { type JSX, View } from "nsh";

// A responsive Field puts agentui's own parts on its columns; a view of ours
// has to name them, or it is given one of the twelve. Where the Field is a
// column of its own, they say nothing.

/** Beside a responsive Field's label: one control, as wide as its columns. A
 * choice is in a wrapper of its own, which a row would fit to its words. */
export function FieldFill(props: { children?: JSX.Element }) {
  return <View class="w-full min-w-0 col-start-5 col-span-8">{props.children}</View>;
}

/** Beside a responsive Field's label: several controls, in a row. */
export function FieldRow(props: { children?: JSX.Element }) {
  return (
    <View class="w-full min-w-0 flex-row items-center gap-2 col-start-5 col-span-8">
      {props.children}
    </View>
  );
}

/** A responsive Field's label with a mark before it. */
export function FieldRowLabel(props: { children?: JSX.Element }) {
  return (
    <View class="min-w-0 flex-row items-center gap-2 col-start-1 col-span-4">{props.children}</View>
  );
}
