import type { MediaItem } from "agentui/native";
import type { JSX } from "nsh";
import { type AttachmentPreviewRequest, OpenAttachmentPreview } from "./OpenAttachmentPreview.ts";
import { OpenTranscriptImage, type OpenTranscriptImageOptions } from "./OpenTranscriptImage.ts";

export function TranscriptPreviewProviders(props: {
  onOpenImage: (image: MediaItem | undefined, options?: OpenTranscriptImageOptions) => void;
  onOpenAttachment: (request: AttachmentPreviewRequest | undefined, scope?: string) => void;
  children: JSX.Element;
}) {
  return (
    <OpenTranscriptImage.Provider value={props.onOpenImage}>
      <OpenAttachmentPreview.Provider value={props.onOpenAttachment}>
        {props.children}
      </OpenAttachmentPreview.Provider>
    </OpenTranscriptImage.Provider>
  );
}
