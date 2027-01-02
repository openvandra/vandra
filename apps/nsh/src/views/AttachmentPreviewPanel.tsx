import {
  Button,
  CodeViewer,
  Markdown,
  ScrollArea,
  TableViewer,
  Text,
  ViewerError,
  ViewerFrame,
  ViewerLoading,
  ViewerStatusButton,
  ViewerUnsupported,
} from "agentui/native";
import { effect, signal, View } from "nsh";
import type { AttachmentPreviewState } from "../attachment-preview-controller.ts";
import { sharedText, t } from "./messages.ts";
import { formatMediaBytes } from "./transcriptMedia.ts";

function unsupportedMessage(reason: "type" | "too-large" | "binary"): string {
  switch (reason) {
    case "too-large":
      return t("file.previewTooLarge");
    case "binary":
      return t("file.previewBinary");
    default:
      return t("file.previewUnsupported");
  }
}

export function AttachmentPreviewPanel(props: {
  state: () => AttachmentPreviewState;
  onRetry: () => void;
}) {
  const showMarkdownSource = signal(false);
  let lastBlob = "";
  effect(() => {
    const current = props.state();
    const nextBlob = current.status === "closed" ? "" : current.request.file.blob;
    if (nextBlob !== lastBlob) {
      lastBlob = nextBlob;
      showMarkdownSource.set(false);
    }
  });

  const currentRequest = () => {
    const current = props.state();
    return current.status === "closed" ? undefined : current.request;
  };
  const fileName = () => currentRequest()?.file.name ?? "";
  const downloadState = () => currentRequest()?.downloadState?.() ?? { status: "idle" as const };
  const downloadError = () => {
    const state = downloadState();
    return state.status === "error" ? state.message : "";
  };
  const downloadLabel = () => {
    const state = downloadState();
    if (state.status === "downloading") return t("file.downloading");
    if (state.status === "saving") return t("file.saving");
    return "";
  };
  const details = () => {
    const request = currentRequest();
    if (!request) return [];
    const size = formatMediaBytes(request.file.size);
    const active = downloadLabel();
    return active ? [size, active] : [size];
  };
  const hasDownload = () => Boolean(currentRequest()?.onDownload);
  const triggerDownload = () => {
    const request = currentRequest();
    if (!request?.onDownload || request.downloadBusy?.()) return;
    request.onDownload();
  };
  const errorText = () => {
    const current = props.state();
    return current.status === "error" ? current.message : "";
  };
  const unsupportedText = () => {
    const current = props.state();
    return current.status === "unsupported" ? unsupportedMessage(current.reason) : "";
  };
  const tableContent = () => {
    const current = props.state();
    return current.status === "ready" && current.content.kind === "table"
      ? current.content
      : undefined;
  };
  const markdownContent = () => {
    const current = props.state();
    return current.status === "ready" && current.content.kind === "markdown"
      ? current.content
      : undefined;
  };
  const codeContent = () => {
    const current = props.state();
    return current.status === "ready" && current.content.kind === "code"
      ? current.content
      : undefined;
  };
  const textContent = () => {
    const current = props.state();
    return current.status === "ready" && current.content.kind === "text"
      ? current.content
      : undefined;
  };

  return (
    <View testID="attachment-preview-panel" class="flex-1 min-h-0">
      <If when={downloadError()}>
        <View
          testID="attachment-download-error"
          class="flex-row flex-wrap items-center justify-between gap-2 border-b border-border bg-muted px-3 py-2"
        >
          <Text size="xs" tone="destructive" class="min-w-0 flex-1">
            {downloadError()}
          </Text>
          <View class="flex-row items-center gap-2">
            <If when={hasDownload()}>
              <Button
                size="sm"
                variant="outline"
                disabled={Boolean(currentRequest()?.downloadBusy?.())}
                onPress={triggerDownload}
              >
                {t("dialog.retry")}
              </Button>
            </If>
            <Button
              size="sm"
              variant="ghost"
              onPress={() => currentRequest()?.clearDownloadError?.()}
            >
              {sharedText("voice.dismiss")}
            </Button>
          </View>
        </View>
      </If>
      <View class="flex-1 min-h-0">
        <If when={props.state().status === "loading"}>
          <ViewerFrame
            name={fileName()}
            facts={details()}
            hasDownload={hasDownload()}
            onDownload={triggerDownload}
          >
            <ViewerLoading />
          </ViewerFrame>
        </If>
        <If when={props.state().status === "error"}>
          <ViewerFrame
            name={fileName()}
            facts={details()}
            hasDownload={hasDownload()}
            onDownload={triggerDownload}
          >
            <ViewerError error={errorText()} hasRetry onRetry={props.onRetry} />
          </ViewerFrame>
        </If>
        <If when={props.state().status === "unsupported"}>
          <ViewerFrame
            name={fileName()}
            facts={details()}
            hasDownload={hasDownload()}
            onDownload={triggerDownload}
          >
            <ViewerUnsupported
              description={
                <Text size="sm" tone="muted">
                  {unsupportedText()}
                </Text>
              }
            />
          </ViewerFrame>
        </If>
        <If when={tableContent()}>
          <TableViewer
            name={fileName()}
            columns={tableContent()?.columns ?? []}
            rows={tableContent()?.rows ?? []}
            totalRows={tableContent()?.totalRows ?? null}
            details={details()}
            hasDownload={hasDownload()}
            onDownload={triggerDownload}
          />
        </If>
        <If when={markdownContent()}>
          <If
            when={showMarkdownSource()}
            else={
              <ViewerFrame
                name={fileName()}
                facts={["Markdown", ...details()]}
                hasDownload={hasDownload()}
                onDownload={triggerDownload}
                controls={
                  <ViewerStatusButton pressed={false} onPress={() => showMarkdownSource.set(true)}>
                    {t("file.source")}
                  </ViewerStatusButton>
                }
              >
                <ScrollArea class="flex-1 min-h-0">
                  <View class="p-4">
                    <Markdown links="report">{markdownContent()?.text ?? ""}</Markdown>
                  </View>
                </ScrollArea>
              </ViewerFrame>
            }
          >
            <CodeViewer
              variant="embedded"
              code={markdownContent()?.text ?? ""}
              title={fileName()}
              name={fileName()}
              language="markdown"
              defaultWrap
              details={details()}
              hasDownload={hasDownload()}
              onDownload={triggerDownload}
              controls={
                <ViewerStatusButton pressed onPress={() => showMarkdownSource.set(false)}>
                  {t("file.rendered")}
                </ViewerStatusButton>
              }
            />
          </If>
        </If>
        <If when={codeContent()}>
          <CodeViewer
            variant="embedded"
            code={codeContent()?.text ?? ""}
            title={fileName()}
            name={fileName()}
            language={codeContent()?.language ?? null}
            defaultFormatted={codeContent()?.defaultFormatted}
            details={details()}
            hasDownload={hasDownload()}
            onDownload={triggerDownload}
          />
        </If>
        <If when={textContent()}>
          <CodeViewer
            variant="embedded"
            code={textContent()?.text ?? ""}
            title={fileName()}
            name={fileName()}
            language="text"
            defaultWrap
            folding={false}
            details={details()}
            hasDownload={hasDownload()}
            onDownload={triggerDownload}
          />
        </If>
      </View>
    </View>
  );
}
