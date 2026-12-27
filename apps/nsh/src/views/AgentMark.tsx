import { Image, View } from "nsh";
import { agentMark } from "../shared/agent-marks.ts";

const escapeAttribute = (value: string) =>
  value.replaceAll("&", "&amp;").replaceAll('"', "&quot;").replaceAll("<", "&lt;");

// Each icon's address is written once: a list of conversations shows the
// same few marks on every row.
const sources = new WeakMap<object, string>();
function markSource(icon: ReturnType<typeof agentMark>) {
  let source = sources.get(icon);
  if (source === undefined) {
    const content = icon
      .map(
        ([tag, attributes]) =>
          `<${tag} ${Object.entries(attributes)
            .filter(([key]) => key !== "key")
            .map(
              ([key, value]) =>
                `${key.replace(/[A-Z]/g, (letter) => `-${letter.toLowerCase()}`)}="${escapeAttribute(String(value))}"`,
            )
            .join(" ")}/>`,
      )
      .join("");
    source = `data:image/svg+xml;utf8,${encodeURIComponent(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">${content}</svg>`)}`;
    sources.set(icon, source);
  }
  return source;
}

export function Mark(props: { icon: ReturnType<typeof agentMark>; class?: string }) {
  const src = () => markSource(props.icon);
  return (
    <Image
      src={src()}
      class={props.class ?? "size-4 tint-foreground shrink-0"}
      accessible={false}
    />
  );
}

export function AgentMark(props: { id: string; class?: string }) {
  return <Mark icon={agentMark(props.id)} class={props.class} />;
}

/**
 * The mark for a model picker's `leadIcon`. The picker draws that slot once and
 * keeps it, so the agent, or that there is none yet, is read in here.
 */
export function LeadMark(props: { id?: string }) {
  return (
    <If when={props.id}>
      <View testID={`lead-mark:${props.id}`}>
        <AgentMark id={props.id ?? ""} />
      </View>
    </If>
  );
}
