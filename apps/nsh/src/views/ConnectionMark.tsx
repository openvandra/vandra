import { StatusMark } from "agentui/native";
import { t } from "./messages.ts";

export type ConnectionState = "waiting" | "connecting" | "connected" | "disconnected" | "closed";
export function ConnectionMark(props: { state: ConnectionState }) {
  const tone = () =>
    props.state === "connected" ? "success" : props.state === "closed" ? "destructive" : "warning";
  return (
    <StatusMark
      tone={tone()}
      busy={props.state === "waiting" || props.state === "connecting"}
      label={t(props.state === "waiting" ? "connection.connecting" : `connection.${props.state}`)}
    />
  );
}
