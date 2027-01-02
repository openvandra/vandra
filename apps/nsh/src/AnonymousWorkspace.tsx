import {
  AgentAppPage,
  AlertDialog,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  Button,
  Dialog,
  Field,
  FieldLabel,
  Input,
  type MediaItem,
  MediaViewer,
  MessageError,
  Text,
} from "agentui/native";
import { cleanup, signal, View } from "nsh";
import { AnonymousShares, OpenAnonymousInvite } from "./client/anonymous.ts";
import { NativeGuest } from "./client/guest.ts";
import { Guest } from "./Guest.tsx";
import { shellRecordStore } from "./identity.ts";
import { sharedText, t } from "./views/messages.ts";
import {
  OpenTranscriptImage,
  type OpenTranscriptImageOptions,
  type TranscriptImageDownload,
} from "./views/OpenTranscriptImage.ts";

export function AnonymousWorkspace(props: {
  onBack: () => void;
  store?: Promise<AnonymousShares>;
}) {
  const store =
    props.store ?? shellRecordStore("anonymous").then((record) => new AnonymousShares(record));
  const rows = signal<ReturnType<AnonymousShares["list"]>>([]),
    link = signal(""),
    name = signal(""),
    error = signal(""),
    openingBusy = signal(false),
    showingId = signal<string | undefined>(undefined),
    forgettingId = signal<string | undefined>(undefined),
    forget = signal<string | undefined>(undefined);
  const guest = signal<NativeGuest | undefined>(undefined);
  const openedImage = signal<MediaItem | undefined>(undefined);
  const openedImageScope = signal("");
  const openedImageDownload = signal<TranscriptImageDownload | undefined>(undefined);
  const openedImageDownloadError = () => {
    const dl = openedImageDownload()?.state?.();
    return dl?.status === "error" ? dl.message : "";
  };
  const closePreview = () => {
    openedImage.set(undefined);
    openedImageScope.set("");
    openedImageDownload.set(undefined);
  };
  const openImage = (image: MediaItem | undefined, options?: OpenTranscriptImageOptions) => {
    if (!image) {
      if (options?.scope && openedImageScope() !== options.scope) return;
      closePreview();
      return;
    }
    const active = guest();
    if (disposed || !active || active.connection.snapshot().state === "ended") return;
    const activeScope = `guest:${active.id}`;
    if (options?.scope && options.scope !== activeScope) return;
    openedImageScope.set(activeScope);
    openedImageDownload.set(options?.download);
    openedImage.set(image);
  };
  let disposed = false,
    opening: OpenAnonymousInvite | undefined,
    openingLink = "",
    abort: AbortController | undefined;
  cleanup(() => {
    disposed = true;
    abort?.abort();
    closePreview();
    guest()?.close();
  });
  const refresh = async () => {
    const saved = await store;
    await saved.load();
    if (!disposed) rows.set(saved.list());
  };
  void refresh().catch((cause) => error.set(String(cause)));
  const show = async (id: string) => {
    if (showingId() === id) return;
    showingId.set(id);
    error.set("");
    try {
      const saved = await (await store).get(id);
      if (!saved) throw new Error("This saved share is no longer available.");
      if (disposed) return;
      closePreview();
      guest()?.close();
      guest.set(new NativeGuest(saved.shared, saved.identity));
    } catch (cause) {
      if (!disposed) error.set(String(cause));
    } finally {
      if (!disposed && showingId() === id) showingId.set(undefined);
    }
  };
  const open = async () => {
    if (openingBusy()) return;
    openingBusy.set(true);
    error.set("");
    try {
      if (link() !== openingLink) {
        opening = new OpenAnonymousInvite(link().trim());
        openingLink = link();
      }
      if (!opening) throw new Error("Paste a share link.");
      abort = new AbortController();
      const timer = setTimeout(() => abort?.abort(), 20000);
      try {
        const id = await opening.open(name().trim(), await store, abort.signal);
        await refresh();
        await show(id);
      } finally {
        clearTimeout(timer);
      }
    } catch (cause) {
      if (!disposed) error.set(String(cause));
    } finally {
      if (!disposed) openingBusy.set(false);
    }
  };
  const confirmForget = async (id: string) => {
    if (forgettingId() === id) return;
    forgettingId.set(id);
    error.set("");
    try {
      await (await store).remove(id);
      if (!disposed) {
        if (forget() === id) forget.set(undefined);
        await refresh();
      }
    } catch (cause) {
      if (!disposed) error.set(String(cause));
    } finally {
      if (!disposed && forgettingId() === id) forgettingId.set(undefined);
    }
  };
  return (
    <If
      when={guest()}
      else={
        <AgentAppPage title="Shared conversations">
          <Button
            variant="ghost"
            onPress={() => {
              abort?.abort();
              props.onBack();
            }}
          >
            Back to Networks
          </Button>
          <Text>Open a share without joining a Network. The owner sees the name you enter.</Text>
          <Field>
            <FieldLabel text="Share link" />
            <Input
              testID="anonymous-link"
              value={link()}
              onValueChange={(event) => link.set(event.value)}
            />
          </Field>
          <Field>
            <FieldLabel text="Your name" />
            <Input
              testID="anonymous-name"
              value={name()}
              onValueChange={(event) => name.set(event.value)}
            />
          </Field>
          <Button
            testID="anonymous-open"
            disabled={openingBusy() || !link().trim() || !name().trim()}
            onPress={() => void open()}
          >
            Open anonymously
          </Button>
          <If when={openingBusy()}>
            <Button variant="ghost" onPress={() => abort?.abort()}>
              Cancel
            </Button>
          </If>
          <If when={error()}>
            <MessageError title={error()} />
          </If>
          <Each of={rows()} key={(row) => row.id}>
            {(row) => (
              <View class="flex-row gap-2">
                <Button disabled={showingId() === row().id} onPress={() => void show(row().id)}>
                  {row().title}
                </Button>
                <Button
                  variant="ghost"
                  disabled={forgettingId() === row().id}
                  onPress={() => forget.set(row().id)}
                >
                  Forget
                </Button>
              </View>
            )}
          </Each>
          <AlertDialog
            open={!!forget()}
            onOpenChange={(event) => {
              if (!event.open) forget.set(undefined);
            }}
          >
            <AlertDialogHeader>
              <AlertDialogTitle text="Forget this anonymous share?" />
              <AlertDialogDescription text="This deletes its saved guest identity. The original invite may no longer work." />
            </AlertDialogHeader>
            <AlertDialogFooter>
              <View class="flex-row gap-2">
                <Button variant="outline" onPress={() => forget.set(undefined)}>
                  Keep
                </Button>
                <Button
                  testID="anonymous-confirm-forget"
                  variant="destructive"
                  disabled={!!forget() && forgettingId() === forget()}
                  onPress={() => {
                    const id = forget();
                    if (id) void confirmForget(id);
                  }}
                >
                  Forget saved share
                </Button>
              </View>
            </AlertDialogFooter>
          </AlertDialog>
        </AgentAppPage>
      }
    >
      <OpenTranscriptImage.Provider value={openImage}>
        <View class="flex-1 min-h-0">
          <Guest
            guest={guest()!}
            onBack={() => {
              closePreview();
              guest()?.close();
              guest.set(undefined);
            }}
          />
          <Dialog
            open={Boolean(openedImage())}
            size="full"
            onOpenChange={(event) => {
              if (!event.open) closePreview();
            }}
          >
            <View class="flex-1 min-h-0">
              <If when={openedImageDownloadError()}>
                <View
                  testID="image-download-error"
                  class="flex-row flex-wrap items-center justify-between gap-2 border-b border-border bg-muted px-3 py-2"
                >
                  <Text size="xs" tone="destructive" class="min-w-0 flex-1">
                    {openedImageDownloadError()}
                  </Text>
                  <View class="flex-row items-center gap-2">
                    <Button
                      size="sm"
                      variant="outline"
                      disabled={Boolean(openedImageDownload()?.busy?.())}
                      onPress={() => openedImageDownload()?.run()}
                    >
                      {t("dialog.retry")}
                    </Button>
                    <Button
                      size="sm"
                      variant="ghost"
                      onPress={() => openedImageDownload()?.clearError?.()}
                    >
                      {sharedText("voice.dismiss")}
                    </Button>
                  </View>
                </View>
              </If>
              <View class="flex-1 min-h-0">
                <MediaViewer
                  name={String(openedImage()?.title || openedImage()?.alt || "Image")}
                  alt={String(openedImage()?.alt || openedImage()?.title || "Image")}
                  title={String(openedImage()?.title || openedImage()?.alt || "Image")}
                  src={openedImage()?.src ?? undefined}
                  width={openedImage()?.width}
                  height={openedImage()?.height}
                  hasDownload={Boolean(openedImageDownload())}
                  onDownload={() => {
                    const dl = openedImageDownload();
                    if (dl && !dl.busy?.()) dl.run();
                  }}
                  details={[
                    ...(openedImage()?.width && openedImage()?.height
                      ? [`${openedImage()!.width} × ${openedImage()!.height}`]
                      : []),
                    ...(openedImage()?.description ? [String(openedImage()!.description)] : []),
                  ]}
                />
              </View>
            </View>
          </Dialog>
        </View>
      </OpenTranscriptImage.Provider>
    </If>
  );
}
