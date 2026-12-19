import { Fragment } from "react";
import { Masked } from "../shared/Masked.tsx";
import type { ViaName } from "./turnVia.ts";

// Revealing the machine must leave a provider's email hidden.
export function TurnRoute({ via }: { via: ViaName }) {
  return via.parts.map((part, index) => (
    <Fragment key={part.kind}>
      {index > 0 && " · "}
      <Masked value={part.value} replacement={part.replacement} />
    </Fragment>
  ));
}
