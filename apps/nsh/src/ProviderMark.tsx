import type { ApiIcon } from "@hugeicons/core-free-icons";
import { Image } from "nsh";

const attributeValue = (value: string) =>
  value.replaceAll("&", "&amp;").replaceAll('"', "&quot;").replaceAll("<", "&lt;");
export function providerMark(icon: typeof ApiIcon) {
  const content = icon
    .map(
      ([tag, attributes]) =>
        `<${tag} ${Object.entries(attributes)
          .filter(([key]) => key !== "key")
          .map(
            ([key, value]) =>
              `${key.replace(/[A-Z]/g, (letter) => `-${letter.toLowerCase()}`)}="${attributeValue(String(value))}"`,
          )
          .join(" ")}/>`,
    )
    .join("");
  const src = `data:image/svg+xml;utf8,${encodeURIComponent(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">${content}</svg>`)}`;
  return <Image src={src} class="size-4 tint-foreground shrink-0" accessible={false} />;
}
