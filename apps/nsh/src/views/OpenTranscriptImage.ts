import type { MediaItem } from "agentui/native";
import { context } from "nsh";

export const OpenTranscriptImage = context<((image: MediaItem | undefined) => void) | undefined>(
  undefined,
);
