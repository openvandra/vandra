import { create, fromBinary, toBinary } from "@bufbuild/protobuf";
import { type ShareLink, ShareLinkSchema } from "./gen/vandra/app/v1/app_pb.ts";

const maxLink = 32_768;

export function encodeShareLink(link: ShareLink): string {
  const bytes = toBinary(ShareLinkSchema, link);
  if (bytes.length > maxLink) throw new Error("Invalid share link");
  return btoa(String.fromCharCode(...bytes))
    .replaceAll("+", "-")
    .replaceAll("/", "_")
    .replace(/=+$/, "");
}

export function decodeShareLink(value: string): ShareLink {
  const encoded = value.startsWith("#/share/") ? value.slice(8) : value;
  if (!encoded || encoded.length > Math.ceil((maxLink * 4) / 3) || !/^[\w-]+$/.test(encoded))
    throw new Error("Invalid share link");
  const bytes = Uint8Array.from(atob(encoded.replaceAll("-", "+").replaceAll("_", "/")), (c) =>
    c.charCodeAt(0),
  );
  const link = fromBinary(ShareLinkSchema, bytes);
  if (
    link.inviteSeed.length !== 32 ||
    !link.invite.length ||
    !link.reach ||
    encodeShareLink(create(ShareLinkSchema, link)) !== encoded
  )
    throw new Error("Invalid share link");
  return link;
}
