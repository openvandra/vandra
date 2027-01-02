import { Uncertain } from "@openvandra/keywire/state";
import { newId, type PastSession, ProviderKind, type Session, SessionState } from "@vandra/app";
import {
  AgentApp,
  AgentAppAreaSidebar,
  AgentAppHeader,
  AgentAppPanels,
  AgentAppPanelTrigger,
  AgentAppRail,
  AgentAppRailBrand,
  AgentAppRailFooter,
  AgentAppRailItem,
  AgentAppSidebar,
  AlertDialog,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  type AppSidebarProject,
  Button,
  DropdownMenu,
  DropdownMenuItem,
  DropdownMenuSeparator,
  Field,
  FieldDialog,
  FieldLabel,
  FoldProvider,
  type FoldProviderRef,
  Icon,
  IconButton,
  Input,
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
  type MediaItem,
  MediaViewer,
  MessageError,
  ScrollArea,
  Text,
} from "agentui/native";
import {
  Clipboard,
  cleanup,
  computed,
  effect,
  Keyboard,
  keyboardFrame,
  keymap,
  lifecycle,
  platform,
  Storage,
  safeArea,
  signal,
  UrlScheme,
  View,
} from "nsh";
import { Button as BaseButton } from "nsh/base";
import { currentWindow } from "nsh/desktop";
import { BackHandler } from "nsh/mobile";
import { LanDiscovery, QrScanner } from "vandra-mobile";
import { AddProject } from "./AddProject.tsx";
import {
  ArchiveView,
  ProjectRestoreError,
  removeRestoreFailure,
  unarchivePastEntry,
  upsertRestoreFailure,
} from "./ArchiveView.tsx";
import { type AreaSection, areaNavigation, areaRows } from "./area-navigation.ts";
import { createAttachmentPreviewController } from "./attachment-preview-controller.ts";
import { BridgeAccounts } from "./BridgeAccounts.tsx";
import { BrowserPage } from "./BrowserPage.tsx";
import { DoodleBox } from "./brand/Doodle.tsx";
import { FirstLaunchBrand } from "./brand/FirstLaunchBrand.tsx";
import { BrandMark } from "./brand/index.ts";
import { Conversation } from "./Conversation.tsx";
import { withArchived } from "./client/archived-sessions.ts";
import type { NativeClient, Snapshot } from "./client/client.ts";
import { isPhone } from "./client/device-os.ts";
import type { PcmCapture } from "./client/dictation.ts";
import { hasDownloadableBlob, ownerSessionAttachments } from "./client/files.ts";
import { frameSnapshot } from "./client/frame-snapshot.ts";
import {
  dedupeNearbyWithLocal,
  type LocalNode,
  localNeedsPassword,
  onboardingMode,
  shouldConfirmNewNetwork,
} from "./client/local-node.ts";
import {
  linkedSession,
  pendingInvite,
  readNativeLink,
  replyNode,
  replyNodeKey,
  type SessionDestination,
} from "./client/native-links.ts";
import { navigation } from "./client/navigation.ts";
import { type NearbyNode, parseNearby } from "./client/nearby.ts";
import type { NetworkPage as NetworkSettingsPage } from "./client/network-settings.ts";
import { NEW_DRAFT } from "./client/new-start.ts";
import { nodeConnection } from "./client/node-connection.ts";
import { nodeSwitch } from "./client/node-switch.ts";
import { type Page, PageHistory } from "./client/page-history.ts";
import { PasswordRequired } from "./client/pair-address.ts";
import { measured, profileFrame } from "./client/profile.ts";
import { projectNames } from "./client/project-names.ts";
import { reuse } from "./client/reuse.ts";
import { scanPairing } from "./client/scan-pairing.ts";
import { archivable, fitsTitle, resumeCommand } from "./client/session-actions.ts";
import type { SidebarNode } from "./client/sidebar-catalog.ts";
import {
  connectedSidebarNodes,
  sidebarNavigation,
  startSidebarDraft,
  syncSidebarSeen,
  watchSidebarNodes,
} from "./client/sidebar-navigation.ts";
import { MISMATCH } from "./client/write-guard.ts";
import { rememberDraftProject } from "./DraftProjects.tsx";
import { ExitManagement } from "./ExitManagement.tsx";
import { ForgetPairing } from "./ForgetPairing.tsx";
import { JoiningManagement } from "./JoiningManagement.tsx";
import { languageOptions, languagePreference } from "./language.ts";
import { MessageSearch } from "./MessageSearch.tsx";
import type { ManagedNetwork } from "./managed-node.ts";
import { NetworkSettings } from "./NetworkSettings.tsx";
import { NetworkTitle } from "./NetworkTitle.tsx";
import { NewDraft } from "./NewDraft.tsx";
import { noticesTrouble, openMade, readerMoved, useNotifications } from "./notifications.ts";
import { Plugins } from "./Plugins.tsx";
import { ProjectComposer } from "./ProjectComposer.tsx";
import { ProjectDetails } from "./ProjectDetails.tsx";
import { pageMentions } from "./pageMentions.ts";
import {
  defaultPermissionPreference,
  enterSends,
  followUpBehavior,
  pictureQuality,
  preferencesError,
  preferencesStatus,
  reloadPreferences,
  savePreferences,
  themePreference,
  updatePreferences,
} from "./preferences.ts";
import { type ProviderAdminUIState, providerNavigation } from "./provider-navigation.ts";
import { RelayPairing } from "./RelayPairing.tsx";
import { ShareConversation, Sharing } from "./Sharing.tsx";
import { barMenu } from "./shared/barMessage.ts";
import { compactAction } from "./shared/compact.ts";
import { relative } from "./shared/relativeTime.ts";
import { snapshotView } from "./snapshot-view.ts";
import { VoiceSettings } from "./VoiceSettings.tsx";
import {
  barArea,
  barButtonNames,
  barLabels,
  projectsShown,
  projectsTap,
  verticalBar,
} from "./vertical-bar.ts";
import { AgentMark } from "./views/AgentMark.tsx";
import { ReplyLinks } from "./views/AnswerMarkdown.tsx";
import { AsideKeyboard } from "./views/AsideKeyboard.tsx";
import { AttachmentPreviewPanel } from "./views/AttachmentPreviewPanel.tsx";
import { BackgroundWorkButton } from "./views/BackgroundWorkButton.tsx";
import { ChildDefaultsPage } from "./views/ChildDefaultsPage.tsx";
import { DevicesPage } from "./views/DevicesPage.tsx";
import { HomePage } from "./views/HomePage.tsx";
import { MachinePage } from "./views/MachinePage.tsx";
import { MachinesPage } from "./views/MachinesPage.tsx";
import { sharedText, t } from "./views/messages.ts";
import { type NetworkMachine, NetworkPage } from "./views/NetworkPage.tsx";
import type { AttachmentPreviewRequest } from "./views/OpenAttachmentPreview.ts";
import type {
  OpenTranscriptImageOptions,
  TranscriptImageDownload,
} from "./views/OpenTranscriptImage.ts";
import { OwnConfigurations } from "./views/OwnConfigurations.tsx";
import { PairingApproval } from "./views/PairingApproval.tsx";
import type { ProjectRestoreFailure } from "./views/PastList.tsx";
import { projectDetail } from "./views/ProjectDetail.tsx";
import { ProviderConsolePage } from "./views/ProviderConsolePage.tsx";
import { ProviderEditor } from "./views/ProviderEditor.tsx";
import { pt } from "./views/pluginMessages.ts";
import { SettingsPage } from "./views/SettingsPage.tsx";
import type { SharingView } from "./views/SharingPage.tsx";
import { TranscriptPreviewProviders } from "./views/TranscriptPreviewProviders.tsx";
import { UsagePage } from "./views/UsagePage.tsx";
import { WorkspaceChoice } from "./views/WorkspaceChoice.tsx";
import { WorkspaceSearch } from "./WorkspaceSearch.tsx";
import { WorkspaceTerminal } from "./WorkspaceTerminal.tsx";

// The pages that change a Node's settings, and the write operations each
// page submits. A page shows the read-only notice only when one of its own
// write operations is refused by the connected Node.
const networkSectionOps: Record<NetworkSettingsPage, readonly string[]> = {
  joining: ["admission.configure", "admission.setPassword"],
  name: ["network.rename"],
  lan: ["node.setLan"],
  https: ["node.setHttps"],
  password: ["admission.setPassword"],
  relays: ["relay.set"],
  pair: ["device.invite", "pairing.answer"],
  updates: ["node.checkUpdate", "node.setUpdate", "node.installUpdate"],
  add: ["device.invite", "pairing.answer"],
};

function pageWriteOps(page: Page, section: NetworkSettingsPage): readonly string[] {
  switch (page) {
    case "machine":
      return [
        "exit.offer",
        "exit.revoke",
        "exit.setParticipation",
        "admission.configure",
        "admission.setPassword",
      ];
    case "network":
      return ["network.rename"];
    case "network-settings":
      return networkSectionOps[section];
    case "pair-device":
      return ["device.invite", "pairing.answer"];
    case "exits":
      return ["exit.add", "exit.remove"];
    case "voice":
      return ["voice.save", "voice.remove"];
    case "project":
      return ["node.setScratch", "project.remove"];
    case "usage":
      return ["node.setPriceSource"];
    case "sharing":
      return ["share.invite", "share.revoke", "share.join", "share.leave"];
    case "providers":
      return ["provider.save", "provider.delete"];
    case "own-configuration":
      return ["agent.setOwn", "bridge.open"];
    case "devices":
      return ["device.rename", "device.keep", "device.revoke"];
    case "defaults":
      return ["childDefaults.save", "project.setChildDefaults"];
    case "archive":
      return ["session.unarchive"];
    default:
      return [];
  }
}

const settingPages = new Set<Page>([
  "machine",
  "network",
  "network-settings",
  "pair-device",
  "archive",
  "exits",
  "voice",
  "project",
  "usage",
  "sharing",
  "providers",
  "provider-console",
  "plugins",
  "own-configuration",
  "devices",
  "defaults",
]);

export function NativeApp(props: {
  client: NativeClient;
  capture?: PcmCapture;
  /** The on-screen keyboard's height, 0 when it is down. */
  keyboard?: () => number;
  scanNearby?: () => Promise<string>;
  initialInvite?: string;
  invitation?: ReturnType<typeof pendingInvite>;
  persistent?: boolean;
  onAnonymous?: () => void;
  network?: Pick<
    ManagedNetwork,
    "attach" | "reconnect" | "busy" | "owned" | "exists" | "error" | "start"
  > &
    Partial<
      Pick<
        ManagedNetwork,
        "localNode" | "probingLocal" | "refreshLocal" | "waitForLocalProbe" | "recovering"
      >
    >;
  networkPicker?: (paired: boolean) => import("nsh").JSX.Element;
}) {
  const latest = signal(props.client.snapshot);
  const view = snapshotView(latest);
  const state = () => view;
  const creation = signal(props.client.creation.snapshot);
  cleanup(props.client.creation.watch(creation.set));
  const destination = signal<SessionDestination | undefined>(undefined);
  const networkName = signal("");
  // The first page shows one way in at a time: pairing, or a new Network.
  const creating = signal(false);
  const relaying = signal(false);
  const firstWidth = signal(0);
  const wide = () => firstWidth() >= 768;
  const local = () => props.network?.localNode?.();
  const mode = () =>
    onboardingMode({
      hasHelper: !!props.network,
      hasOwnNetwork: !!props.network?.exists(),
      localNode: local(),
    });
  const showLocal = () =>
    mode().kind === "local-node" || (props.network?.recovering?.() && !!local());
  const shownNearby = () => dedupeNearbyWithLocal(nearby(), local());
  // Starting a Network has its own column on a wide page while no local or
  // nearby Network is found, and always for a saved one; otherwise it waits
  // behind a secondary link.
  const creatingShown = () => {
    const current = mode();
    if (current.kind === "pair-only") return false;
    if (checkingLocalBeforeStart() || current.kind === "saved-network") return true;
    if (current.kind === "local-node") return creating();
    return creating() || (wide() && !shownNearby().length);
  };
  const confirmingNewNetwork = signal(false);
  const checkIssue = signal<"timeout" | "incomplete" | undefined>(undefined);
  const checkingLocalBeforeStart = signal(false);
  let startCheck = 0;
  const cancelStartCheck = () => {
    // Leave the shared discovery request running for the local Node card.
    startCheck++;
    checkingLocalBeforeStart.set(false);
  };
  const sawLocalForCreate = signal(false);
  const localPasswordRequired = signal(false);
  const localPassword = signal("");
  const localRequiresPassword = () => localNeedsPassword(local(), localPasswordRequired());
  let lastLocalKey = "";
  effect(() => {
    const current = local();
    if (current && !props.network?.exists()) sawLocalForCreate.set(true);
    const key = current ? `${current.network}/${current.key}` : "";
    if (key !== lastLocalKey || !current?.password) {
      lastLocalKey = key;
      localPasswordRequired.set(false);
      localPassword.set("");
    }
  });
  effect(() => {
    if (state().phase !== "unpaired") {
      cancelStartCheck();
      confirmingNewNetwork.set(false);
    }
    if (state().phase === "paired") sawLocalForCreate.set(false);
  });
  const invite = signal(props.initialInvite ?? "");
  type Notice = string | { title: string; message: string; unknown?: boolean };
  const error = signal<Notice>("");
  // A dialog that closed before its command settled can report success as well.
  const onNotice = (message: string) => error.set({ title: "Node request", message });
  const commandMessage = (cause: unknown): Notice =>
    cause instanceof Uncertain
      ? { title: t("devices.uncertain"), message: cause.message, unknown: true }
      : cause instanceof Error
        ? cause.message
        : String(cause);
  const errorText = () => {
    const value = error();
    return typeof value === "string" ? value : value.message;
  };
  const addingProject = signal(false);
  const addingProjectNode = signal("");
  const scanning = signal(false);
  const probing = signal(false);
  const pairingBusy = () => probing() || props.network?.busy() || state().phase !== "unpaired";
  const passwordRequired = signal(false);
  const password = signal("");
  const discovering = signal(false);
  const discoveryStatus = signal("");
  const nearby = signal<NearbyNode[]>([]);
  // The cards are above the fields, and the page scrolls a field clear of the
  // on-screen keyboard only as that rises: a card that comes, goes or grows
  // later would move the field behind it. So they wait until it is gone, and
  // for the page to have scrolled back: one that grows in the meantime is left
  // too low, with its end off the screen.
  const keyboard = props.keyboard ?? (() => keyboardFrame().height);
  const leaving = () => keyboardFrame().duration + 100;
  let raised = false;
  let lowering: ReturnType<typeof setTimeout> | undefined;
  let found: NearbyNode[] = [];
  const showNearby = () => {
    if (keyboard() > 0 || raised || disposed || state().phase !== "unpaired") return;
    nearby.set(found);
  };
  const discover = async () => {
    if (discovering()) return;
    discovering.set(true);
    try {
      const nodes = parseNearby(await (props.scanNearby?.() ?? LanDiscovery.scan()));
      if (!disposed && state().phase === "unpaired") {
        found = nodes;
        showNearby();
        discoveryStatus.set("");
      }
    } catch (cause) {
      if (!disposed && state().phase === "unpaired")
        discoveryStatus.set(cause instanceof Error ? cause.message : String(cause));
    } finally {
      if (!disposed) discovering.set(false);
    }
  };
  // While unpaired it looks for nearby Nodes at once and again every five
  // seconds, so a Node that comes online appears without a button.
  let looking: ReturnType<typeof setInterval> | undefined;
  effect(() => {
    if (
      state().phase !== "unpaired" ||
      (!props.scanNearby && platform.os !== "ios" && platform.os !== "macos")
    ) {
      if (looking) clearInterval(looking);
      looking = undefined;
      return;
    }
    if (looking) return;
    looking = setInterval(() => {
      if (!disposed) void discover();
    }, 5000);
    void Promise.resolve().then(() => {
      if (!disposed) void discover();
    });
  });
  let disposed = false;
  effect(showNearby);
  effect(() => props.client.showSettings(settingPages.has(page())));
  effect(() => {
    clearTimeout(lowering);
    if (keyboard() > 0) raised = true;
    else if (raised)
      lowering = setTimeout(() => {
        raised = false;
        showNearby();
      }, leaving());
  });
  cleanup(() => {
    disposed = true;
    props.client.showSettings(false);
    clearTimeout(lowering);
    if (looking) clearInterval(looking);
    if (scanning()) void QrScanner.cancel();
    if (discovering() && !props.scanNearby) void LanDiscovery.cancel();
  });
  const scan = async () => {
    if (scanning()) return;
    const client = props.client;
    const finish = client.pauseRestore();
    const current = () => !disposed && props.client === client;
    scanning.set(true);
    error.set("");
    try {
      const link = await scanPairing(QrScanner);
      if (current() && finish(link === null) && link !== null) invite.set(link);
    } catch (cause) {
      if (current() && finish(true)) error.set(String(cause));
    } finally {
      if (!disposed) scanning.set(false);
    }
  };
  const history = new PageHistory();
  const historyState = signal({ back: false, forward: false });
  const search = signal<string | undefined>(undefined);
  // searchText is what the search of every message looks for.
  const searchText = signal("");
  const pluginPage = signal<
    { networkId: string; nodeId: string; plugin?: string; session?: string } | undefined
  >(undefined);
  const pluginSelection = () =>
    pluginPage()?.networkId === state().networkId ? pluginPage() : undefined;
  const remember = () => {
    history.push({
      page: page(),
      networkId: props.client.snapshot.networkId,
      nodeId:
        page() === "plugins"
          ? (pluginSelection()?.nodeId ?? state().nodeId)
          : props.client.snapshot.nodeId,
      session:
        page() === "plugins"
          ? pluginSelection()?.session
          : props.client.snapshot.selected || undefined,
      project: projectOn(props.client.snapshot),
      plugin: page() === "plugins" ? pluginSelection()?.plugin : undefined,
      networkPage: page() === "network-settings" ? networkSection() : undefined,
      search: page() === "search" ? searchText() : undefined,
    });
    historyState.set({ back: history.back, forward: history.forward });
  };
  const move = async (delta: -1 | 1) => {
    const next = history.move(delta);
    if (!next) return;
    const wanted = readerMoved();
    destination.set(undefined);
    historyState.set({ back: history.back, forward: history.forward });
    error.set("");
    const current = () =>
      !disposed &&
      wanted() &&
      (!next.networkId || next.networkId === props.client.snapshot.networkId);
    if (!current()) return;
    if (next.page !== "plugins" && next.nodeId && next.nodeId !== props.client.snapshot.nodeId) {
      if (
        !(await toNode(next.nodeId, current)) ||
        !current() ||
        props.client.snapshot.nodeId !== next.nodeId
      )
        return;
    }
    try {
      if (next.page === "plugins") {
        pluginPage.set({
          networkId: state().networkId,
          nodeId: next.nodeId ?? state().nodeId,
          plugin: next.plugin,
          session: next.session,
        });
      } else props.client.open(next.session ?? "");
      setProject(next.project);
      networkSection.set(next.networkPage ?? "name");
      searchText.set(next.search ?? "");
      navigatePage(next.page);
    } catch (cause) {
      if (current()) error.set(String(cause));
    }
  };
  const browserOpen = signal(false);
  const terminalOpen = signal(false);
  const openedImage = signal<MediaItem | undefined>(undefined);
  const openedImageScope = signal("");
  const openedImageDownload = signal<TranscriptImageDownload | undefined>(undefined);
  const openedImageDownloadError = () => {
    const dl = openedImageDownload()?.state?.();
    return dl?.status === "error" ? dl.message : "";
  };
  const openedImageGuest = signal(false);
  const sharpImageStatus = signal<"idle" | "loading" | "loaded" | "failed">("idle");
  const attachmentPreview = createAttachmentPreviewController();
  let sharpImageAbort: AbortController | undefined;
  const closeOpenedImage = () => {
    sharpImageAbort?.abort();
    sharpImageAbort = undefined;
    openedImageGuest.set(false);
    openedImageScope.set("");
    sharpImageStatus.set("idle");
    openedImageDownload.set(undefined);
    openedImage.set(undefined);
  };
  cleanup(() => {
    closeOpenedImage();
    attachmentPreview.close();
  });
  const linkError = signal("");
  let imageSession = "";
  effect(() => {
    const key = `${state().networkId}:${state().nodeId}:${state().selected}`;
    if (key !== imageSession) {
      imageSession = key;
      linkError.set("");
      if (!openedImageGuest()) closeOpenedImage();
      attachmentPreview.close();
      terminalOpen.set(false);
    }
  });
  const imageAvailable = (image: MediaItem, snapshot: Snapshot, guest: boolean) =>
    guest ||
    !snapshot.selected ||
    (!snapshot.sessionInvalidated &&
      (!image.id || image.id.startsWith("local:") || Object.hasOwn(snapshot.media, image.id)));
  const attachmentAvailable = (blob: string, snapshot: Snapshot) =>
    Boolean(snapshot.selected) &&
    !snapshot.sessionInvalidated &&
    hasDownloadableBlob(snapshot.items, ownerSessionAttachments(snapshot), blob);
  const loadSharpImage = (image: MediaItem) => {
    if (
      openedImageGuest() ||
      !image.id ||
      image.id.startsWith("local:") ||
      typeof props.client.readSharpImage !== "function"
    )
      return;
    sharpImageAbort?.abort();
    const originNode = props.client.snapshot.nodeId;
    const ac = new AbortController();
    sharpImageAbort = ac;
    sharpImageStatus.set("loading");
    void props.client
      .readSharpImage(image.id, originNode, ac.signal)
      .then((sharpSrc) => {
        if (ac.signal.aborted) return;
        const current = openedImage();
        if (!current || current.id !== image.id || openedImageGuest()) return;
        if (!imageAvailable(current, props.client.snapshot, false)) return;
        if (!sharpSrc) {
          sharpImageStatus.set("idle");
          return;
        }
        openedImage.set({ ...current, src: sharpSrc });
        sharpImageStatus.set("loaded");
      })
      .catch(() => {
        if (ac.signal.aborted) return;
        const current = openedImage();
        if (current?.id !== image.id || openedImageGuest()) return;
        sharpImageStatus.set("failed");
      });
  };
  const openImage = (image: MediaItem | undefined, options?: OpenTranscriptImageOptions) => {
    if (!image) {
      if (options?.scope && openedImageScope() !== options.scope) return;
      closeOpenedImage();
      return;
    }
    const guest = options?.scope?.startsWith("guest:") ?? page() === "sharing";
    if (guest && page() !== "sharing") return;
    // A tile can still be mounted until the next frame after access was lost.
    if (!imageAvailable(image, props.client.snapshot, guest)) return;
    const ownerScope = `${props.client.snapshot.networkId}/${props.client.snapshot.nodeId}/${props.client.snapshot.selected}`;
    if (!guest && options?.scope && options.scope !== ownerScope) return;
    sharpImageAbort?.abort();
    sharpImageAbort = undefined;
    sharpImageStatus.set("idle");
    attachmentPreview.close();
    terminalOpen.set(false);
    browserOpen.set(false);
    openedImageGuest.set(guest);
    openedImageScope.set(options?.scope ?? (guest ? "guest" : ownerScope));
    openedImageDownload.set(options?.download);
    openedImage.set(image);
    if (!guest) loadSharpImage(image);
  };
  const openAttachment = (request: AttachmentPreviewRequest | undefined, scope?: string) => {
    if (!request) {
      if (scope && attachmentPreview.currentRequest()?.scope !== scope) return;
      attachmentPreview.close();
      return;
    }
    const live = props.client.snapshot;
    const liveScope = `${live.networkId}/${live.nodeId}/${live.selected}`;
    if (request.scope !== liveScope || !attachmentAvailable(request.file.blob, live)) return;
    closeOpenedImage();
    terminalOpen.set(false);
    browserOpen.set(false);
    attachmentPreview.open(request);
  };
  const page = signal<Page>("conversations");
  const usageNow = signal(Date.now());
  const looseCwds = computed<Set<string>>((previous) => {
    const next = new Set<string>();
    for (const session of view.sessions) if (session.scratch || session.home) next.add(session.cwd);
    if (previous && previous.size === next.size) {
      let same = true;
      for (const cwd of next) {
        if (!previous.has(cwd)) {
          same = false;
          break;
        }
      }
      if (same) return previous;
    }
    return next;
  });
  const usageSources = computed(() => [
    {
      key: view.nodeId,
      name: view.nodeName,
      hours: view.hours,
      loose: looseCwds(),
    },
  ]);
  const networkSection = signal<NetworkSettingsPage>("name");
  const showNetwork = (section: NetworkSettingsPage) => {
    networkSection.set(section);
    showPage("network-settings");
  };
  const navigatePage = (next: Page) => {
    if (next !== page()) {
      // Release the old page's mirrors before the next component subscribes.
      // Reactive sibling disposal may otherwise run after its construction.
      if (page() === "sharing") {
        if (openedImageGuest()) closeOpenedImage();
        props.client.sharing.select(false);
      }
      if (page() === "project") props.client.projectSettings.select(false);
      if (page() === "network-settings" || page() === "pair-device" || page() === "plugins")
        props.client.networkSettings.select(undefined);
      props.client.watchUsage(false);
      if (next === "usage") usageNow.set(Date.now());
    }
    page.set(next);
  };
  effect(() => {
    state().connected;
    props.client.watchUsage(page() === "usage" || page() === "project");
  });
  const providerId = signal<string | undefined>(undefined);
  const sharingView = signal<SharingView>("overview");
  const sharing = signal(props.client.sharing.snapshot);
  cleanup(props.client.sharing.watch(sharing.set));
  const providerPreset = signal<string | undefined>(undefined);
  const providerAgent = signal<string | undefined>(undefined);
  let providerScope = "";
  effect(() => {
    const scope = JSON.stringify([state().networkId, state().nodeId]);
    if (scope === providerScope) return;
    providerScope = scope;
    providerId.set(undefined);
    providerPreset.set(undefined);
    providerAgent.set(undefined);
  });
  const providerAdminUI = signal<ProviderAdminUIState | undefined>(undefined);
  const providerPlaces = providerNavigation({
    client: props.client,
    snapshot: state,
    active: () =>
      page() === "providers" || page() === "own-configuration" || page() === "provider-console",
    own: () => page() === "own-configuration",
    console: () => page() === "provider-console",
    selected: providerId,
    onConsole: () => {
      providerId.set(undefined);
      providerPreset.set(undefined);
      providerAgent.set(undefined);
      showPage("provider-console");
    },
    onOwn: () => showPage("own-configuration"),
    onProvider: (id) => {
      providerPreset.set(undefined);
      providerAgent.set(undefined);
      providerId.set(id);
      showPage("providers");
    },
    onPreset: (id, agent) => {
      providerAgent.set(agent);
      providerPreset.set(id);
      providerId.set(newId());
      showPage("providers");
    },
    onAdminUI: (info) => providerAdminUI.set(info),
    onError: (cause) => error.set(cause),
  });
  const areaSidebar = ():
    | {
        title: string;
        sections: AreaSection[];
      }
    | undefined => {
    if (page() === "providers" || page() === "own-configuration" || page() === "provider-console")
      return {
        title: "Providers",
        sections: providerPlaces(),
      };
    if (page() === "sharing")
      return {
        title: "Sharing",
        sections: [
          {
            items: (
              [
                ["overview", "Overview"],
                ["with-me", "With me"],
                ["by-me", "By me"],
                ["reviews", "Reviews"],
                ["activity", "Activity"],
              ] as const
            ).map(([id, label]) => ({
              id,
              label,
              current: sharingView() === id,
              count: id === "reviews" ? sharing().reviews.length || undefined : undefined,
              onSelect: () => sharingView.set(id),
            })),
          },
        ],
      };
    return areaNavigation({
      page: page(),
      networkPage: networkSection(),
      nodeId: state().nodeId,
      nodeName: state().nodeName,
      nodeOS: state().nodeOS,
      machines: networkMachines(),
      archivedCount: state().sessions.filter((s) => s.unlisted && !s.nativeTerminal).length,
      onPage: showPage,
      onMachine: openMachine,
      onNetwork: showNetwork,
    });
  };

  // An iPhone Duo has the workspace's buttons in its own bar, as the web app's
  // shell there. The list of projects (or an area's) is a sheet on the outer
  // screen and docked on the inner one where that is wide enough: each stands
  // as it was left.
  const listOver = signal(platform.idiom === "phone");
  const listSheet = signal(false);
  const listDocked = signal(true);
  const attachmentOpen = () => attachmentPreview.state().status !== "closed";
  const panelOpen = () => browserOpen() || !!openedImage() || attachmentOpen() || terminalOpen();
  const closePanel = () => {
    closeOpenedImage();
    attachmentPreview.close();
    browserOpen.set(false);
    terminalOpen.set(false);
  };
  const projectsList = () => ({
    over: listOver(),
    here: ["conversations", "project"].includes(page()) || (page() === "new" && !project()),
    sheet: listSheet(),
    docked: listDocked(),
  });
  const showList = (open: boolean) => (listOver() ? listSheet : listDocked).set(open);
  const bar = verticalBar(
    () =>
      state().phase !== "paired"
        ? undefined
        : {
            area: barArea(page(), areaSidebar()?.title),
            projects: projectsShown(projectsList()),
            panel: panelOpen() ? "open" : state().selected ? "closed" : "none",
            ...historyState(),
            scheme: themePreference(),
            names: barButtonNames(sharedText),
            menu: barMenu({
              scheme: themePreference(),
              sends: enterSends(),
              update: false,
            }).flatMap((line) => {
              const entry = { ...line, label: sharedText(barLabels[line.id]) };
              return line.id === "providers"
                ? [entry, { id: "plugins", label: pt("plugins.title") }]
                : [entry];
            }),
          },
    {
      onTap: (button) => {
        // The list's sheet would cover the page gone to, or the panel.
        if (button !== "projects") listSheet.set(false);
        if (button === "settings" || button === "usage" || button === "network") showPage(button);
        else if (button === "back") void move(-1);
        else if (button === "forward") void move(1);
        else if (button === "panel") {
          if (panelOpen()) closePanel();
          else if (state().selected) browserOpen.set(true);
        } else {
          const tap = projectsTap(projectsList());
          if (tap !== "go") showList(tap === "show");
          else if (page() === "new") showPage("project", project());
          else showPage("conversations");
        }
      },
      onMenu: (id) => {
        listSheet.set(false);
        if (id === "plugins") {
          pluginPage.set(undefined);
          return showPage("plugins");
        }
        if (id === "providers" || id === "sharing") return showPage(id);
        const scheme = (["system", "light", "dark"] as const).find((s) => id === `scheme.${s}`);
        if (!scheme && id !== "enterSends") return;
        void savePreferences(
          scheme ?? themePreference(),
          id === "enterSends" ? !enterSends() : enterSends(),
        ).catch((cause) => error.set(String(cause)));
      },
    },
  );

  const areaItem = (id: string) =>
    areaSidebar()
      ?.sections.flatMap((section) => section.items)
      .find((item) => item.id === id);
  const forkScope = ({ networkId, nodeId, selected }: Snapshot) =>
    JSON.stringify([networkId, nodeId, selected]);
  const forkPending = signal<ReadonlySet<string>>(new Set());
  const forking = () => forkPending().has(forkScope(state()));
  const compactPending = signal<ReadonlySet<string>>(new Set());
  const compactError = signal<{ node: string; session: string; message: Notice } | undefined>(
    undefined,
  );
  const shownCompactError = () => {
    const err = compactError();
    return err && err.node === state().nodeId && err.session === state().selected
      ? err.message
      : "";
  };
  const requestNotice = computed((): Exclude<Notice, string> => {
    const issue = error() || shownCompactError() || props.network?.error() || state().error;
    return typeof issue === "string" ? { title: "Node request failed", message: issue } : issue;
  });
  effect(() => {
    const err = compactError();
    if (err && (err.node !== state().nodeId || err.session !== state().selected))
      compactError.set(undefined);
  });
  const compacting = (id: string) => compactPending().has(`${state().nodeId}/${id}`);
  const compactSession = async (id: string) => {
    const originNode = state().nodeId;
    const selectedWhenStarted = state().selected;
    const key = `${originNode}/${id}`;
    if (!state().connected || sessionBusy(id, "compact") || compactPending().has(key)) return;
    const next = new Set(compactPending());
    next.add(key);
    compactPending.set(next);
    compactError.set(undefined);
    try {
      await props.client.compact(id, originNode);
    } catch (cause) {
      const currentNode = props.client.snapshot.nodeId;
      const currentSession = props.client.snapshot.selected;
      const stillHere =
        !disposed &&
        currentNode === originNode &&
        state().nodeId === originNode &&
        (currentSession === id ||
          (selectedWhenStarted !== id && currentSession === selectedWhenStarted)) &&
        state().selected === currentSession;
      if (stillHere) {
        const message = commandMessage(cause);
        compactError.set({
          node: originNode,
          session: currentSession,
          message:
            typeof message === "string"
              ? sharedText("command.rejected").replace("{message}", message)
              : message,
        });
      }
    } finally {
      if (!disposed) {
        const after = new Set(compactPending());
        after.delete(key);
        compactPending.set(after);
      }
    }
  };
  const sharingConversation = signal(false);
  const renaming = signal<string | undefined>(undefined);
  const renamingNode = signal("");
  const renameTitle = signal("");
  const renameError = signal("");
  const sessionCommand = (id = state().selected) => state().sessionCommands.get(id);
  const sessionAction = (id: string | undefined, op: "rename" | "archive" | "compact") => {
    if (!id) return undefined;
    const byOp = state().sessionCommandActions?.get(id)?.get(op);
    if (byOp) return byOp;
    const collapsed = state().sessionCommands.get(id);
    return collapsed?.operation === op ? collapsed : undefined;
  };
  const sessionBusy = (id = state().selected, op?: "rename" | "archive" | "compact") => {
    const phase = op ? sessionAction(id, op)?.phase : sessionCommand(id)?.phase;
    return ["pending", "uncertain"].includes(phase ?? "");
  };
  const SessionActions = (target: { id: string }) => {
    const session = () => sessionById(target.id);
    const agent = () => state().agents.find((agent) => agent.id === session()?.agent);
    const compact = () =>
      session() ? compactAction(session()!, agent()) : { visible: false, enabled: false };
    const resume = () => (session() ? resumeCommand(session()!, agent()?.resume) : "");
    const copy = (text: string) => {
      void Clipboard.writeText(text)
        .then((result) => {
          if (result === "failed") error.set("Could not copy to the clipboard.");
        })
        .catch((cause) => error.set(String(cause)));
    };
    return (
      <>
        <If when={compact().visible}>
          <DropdownMenuItem
            disabled={
              !compact().enabled ||
              !state().connected ||
              sessionBusy(target.id, "compact") ||
              compacting(target.id)
            }
            onPress={() => void compactSession(target.id)}
          >
            <Icon name="ArrowShrink02" />
            {sharedText("usage.compact")}
          </DropdownMenuItem>
          <DropdownMenuSeparator />
        </If>
        <If when={resume()}>
          <DropdownMenuItem onPress={() => copy(resume())}>
            <Icon name="CommandLine" />
            {`Copy the command to go on in ${agent()?.name || session()?.agent || "the agent"} in a terminal`}
          </DropdownMenuItem>
        </If>
        <If when={session()?.cwd}>
          <DropdownMenuItem onPress={() => copy(session()!.cwd)}>
            <Icon name="Folder01" />
            Copy path
          </DropdownMenuItem>
        </If>
        <If when={session()?.native}>
          <DropdownMenuItem onPress={() => copy(session()!.native!)}>
            <Icon name="Copy01" />
            Copy session ID
          </DropdownMenuItem>
        </If>
        <DropdownMenuSeparator />
        <DropdownMenuItem
          disabled={!state().connected || sessionBusy(target.id, "rename")}
          onPress={() => {
            renamingNode.set(state().nodeId);
            renameTitle.set(session()?.title ?? "");
            renameError.set("");
            renaming.set(target.id);
          }}
        >
          Rename
        </DropdownMenuItem>
        <DropdownMenuItem
          disabled={
            !state().connected ||
            !state().sessionsReady ||
            sessionBusy(target.id, "archive") ||
            !archivable(session())
          }
          onPress={() => {
            const id = target.id;
            const { networkId, nodeId } = state();
            const current = () =>
              !disposed &&
              props.client.snapshot.networkId === networkId &&
              props.client.snapshot.nodeId === nodeId;
            if (!current()) return;
            void props.client
              .archiveSession(id)
              .then(() => {
                if (current() && props.client.snapshot.selected === id) openSession("");
              })
              .catch((cause) => {
                if (current()) error.set(commandMessage(cause));
              });
          }}
        >
          Archive
        </DropdownMenuItem>
        <If when={sessionCommand(target.id)?.phase === "uncertain"}>
          <DropdownMenuItem
            disabled={!state().connected}
            onPress={() => {
              void props.client
                .checkSessionCommand(target.id)
                .catch((cause) => error.set(String(cause)));
            }}
          >
            Check outcome
          </DropdownMenuItem>
        </If>
      </>
    );
  };
  const startDraft = (path?: string) => {
    readerMoved();
    destination.set(undefined);
    props.client.open("");
    // A phone comes back to the project its unsent message was to start in.
    const { networkId, nodeId } = props.client.snapshot;
    const projects = isPhone() ? props.client.starts.of(networkId, NEW_DRAFT).projects : undefined;
    // The mounted phone draft restores this Node's choice on the next frame.
    if (path !== undefined) projects?.set(nodeId, path);
    if (path && !isPhone()) rememberDraftProject(props.client.snapshot, path);
    setProject(path ?? projects?.get(nodeId));
    navigatePage("new");
    error.set("");
    remember();
  };
  // Behind a dialog it does nothing, and a draft being written stays.
  keymap.bind("mod+n", () => {
    const covered =
      search() !== undefined || addingProject() || !!renaming() || sharingConversation();
    if (state().phase !== "paired" || covered) return;
    if (page() !== "new" || state().selected) startDraft();
  });
  const openSession = (id: string) => {
    readerMoved();
    showSession(id);
  };
  const showSession = (id: string) => {
    destination.set(undefined);
    error.set("");
    navigatePage("conversations");
    props.client.open(id);
    search.set(undefined);
    remember();
  };
  const showPage = (next: Exclude<Page, "new">, path?: string) => {
    readerMoved();
    destination.set(undefined);
    error.set("");
    props.client.open("");
    setProject(path);
    navigatePage(next);
    remember();
  };
  if (platform.os === "android") {
    // The system handles the IME and native sheets before this listener.
    cleanup(
      BackHandler.on("press", () => {
        if (state().phase !== "paired") {
          if (!relaying()) return false;
          relaying.set(false);
        } else if (listSheet()) listSheet.set(false);
        else if (panelOpen()) closePanel();
        else if (history.back) void move(-1);
        else if (state().selected || page() !== "conversations") {
          showPage("conversations");
          history.clear();
          historyState.set({ back: false, forward: false });
        } else return false;
        return true;
      }),
    );
    effect(() => {
      if (lifecycle() === "background" && state().phase === "unpaired") Keyboard.dismiss();
    });
  }
  const invitation = props.invitation ?? pendingInvite();
  const offeredRelay = signal<string | undefined>(undefined);
  effect(() => {
    const link = invitation();
    if (!link || props.network?.busy()) return;
    if (link.kind === "relay") {
      if (state().phase !== "paired") return;
      invitation.set(undefined);
      offeredRelay.set(link.relay);
      showNetwork("relays");
      return;
    }
    if (state().phase === "paired") {
      error.set("Add a Network to use the pairing link.");
    } else if (state().phase === "unpaired") {
      invitation.set(undefined);
      password.set("");
      passwordRequired.set(false);
      invite.set(link.text);
      destination.set(link.target);
    }
  });
  const hereWindow = isPhone() ? undefined : currentWindow();
  if (isPhone() || platform.os === "macos")
    cleanup(
      UrlScheme.on("open", ({ url }) => {
        try {
          hereWindow?.focus();
          const link = readNativeLink(url);
          error.set("");
          destination.set(undefined);
          invitation.set(undefined);
          if (link.kind === "relay") {
            if (state().phase !== "paired") error.set("Join a Network to review this relay.");
            invitation.set(link);
            return;
          }
          if (link.kind === "app") {
            navigatePage("conversations");
            return;
          }
          if (link.kind === "invite") {
            invitation.set(link);
          } else {
            destination.set(link.target);
            error.set("Waiting for the linked conversation. Pair with its Network if needed.");
          }
        } catch (cause) {
          error.set(String(cause));
        }
      }),
    );
  effect(() => {
    const target = destination();
    if (!target) return;
    try {
      const snapshot = state();
      if (snapshot.phase === "paired" && target.network === snapshot.networkId) {
        const key = target.nodeIsKey ? target.node : replyNode(target, snapshot);
        if (key && key !== snapshot.nodeId) {
          if (props.client.snapshot.nodeId !== key)
            void props.client.selectNode(key).catch((cause) => {
              if (disposed || destination() !== target) return;
              destination.set(undefined);
              error.set(String(cause));
            });
          return;
        }
        if (!key && target.node !== snapshot.nodeResourceId) return;
      }
      const id = linkedSession(target, snapshot);
      if (id) openSession(id);
    } catch (cause) {
      destination.set(undefined);
      error.set(String(cause));
    }
  });
  const frames = frameSnapshot((next: typeof props.client.snapshot) => {
    measured("uiPublish", () => latest.set(next));
    profileFrame();
  });
  // A Node change can come from the roster as well as navigation. The live
  // client can already be there while the view still paints the previous Node.
  const selectedProject = signal<{ networkId: string; nodeId: string; path: string } | undefined>(
    undefined,
  );
  const setProject = (path: string | undefined) => {
    const { networkId, nodeId } = props.client.snapshot;
    selectedProject.set(path ? { networkId, nodeId, path } : undefined);
  };
  const projectOn = (state: Snapshot) => {
    const at = selectedProject();
    if (!at || at.networkId !== state.networkId || at.nodeId !== state.nodeId) return undefined;
    return at.path;
  };
  const project = () => projectOn(view);
  // Once a pairing is gone, so are the pages opened with it: the next one
  // starts at home.
  let paired = false;
  const leaveEnded = (phase: typeof props.client.snapshot.phase) => {
    const ended = paired && phase === "unpaired";
    if (phase === "paired" || phase === "unpaired") paired = phase === "paired";
    if (!ended) return;
    destination.set(undefined);
    setProject(undefined);
    history.clear();
    historyState.set({ back: false, forward: false });
    navigatePage("conversations");
  };
  cleanup(
    props.client.watch((next) => {
      if (selectedProject() && !projectOn(next)) {
        setProject(undefined);
        if (page() === "project") navigatePage("conversations");
      }
      // Native input can arrive before the next frame unmounts the old panel.
      if (
        terminalOpen() &&
        (next.networkId !== state().networkId ||
          next.nodeId !== state().nodeId ||
          next.selected !== state().selected)
      ) {
        terminalOpen.set(false);
      }
      // Invalidation can keep the selected ID. Local uploads have no entry
      // in the media index, but their viewer belongs to the same session.
      const image = openedImage();
      if (image && !imageAvailable(image, next, openedImageGuest())) closeOpenedImage();
      const preview = attachmentPreview.currentRequest();
      const nextScope = `${next.networkId}/${next.nodeId}/${next.selected}`;
      if (preview && (preview.scope !== nextScope || !attachmentAvailable(preview.file.blob, next)))
        attachmentPreview.close();
      frames.update(next);
      leaveEnded(next.phase);
    }),
  );
  cleanup(frames.close);
  const networkStore = signal(props.client.network);
  cleanup(props.client.watchNetwork(networkStore.set));
  const runningFromStore = signal(0);
  const sidebarTick = signal(0);
  effect(() => {
    const net = networkStore();
    if (!net) return;
    let tick = 0;
    let pending = false;
    let closed = false;
    const bump = () => {
      if (pending || closed) return;
      pending = true;
      requestAnimationFrame(() => {
        pending = false;
        if (!closed) sidebarTick.set(++tick);
      });
    };
    const uRun = net.watchTotalRunning(runningFromStore.set, true);
    const uOrder = watchSidebarNodes(net, bump, () => sidebarTick.set(++tick));
    return () => {
      closed = true;
      uRun();
      uOrder();
    };
  });
  const selectedFromStore = signal<Session | undefined>(undefined);
  effect(() => {
    const net = networkStore();
    const id = view.selected;
    const nodeId = view.nodeId;
    const node = nodeId ? net?.node(nodeId) : net?.activeNode();
    if (!node || !id) {
      selectedFromStore.set(undefined);
      return;
    }
    return node.sessions.watchRow(id, (value) => selectedFromStore.set(value), true);
  });
  const sessionById = (id: string) =>
    networkStore()?.activeNode()?.sessions.get(id) ??
    view.sessions.find((session) => session.id === id);
  // Anchor the multi-node sidebar tree to the Network's primary Node so
  // switching tabs never rewrites thousands of row IDs or remounts the sidebar.
  const sidebarPrimaryKey = computed(() => {
    const net = networkStore();
    if (net && net.nodeKeys.length > 0) {
      sidebarTick();
      return net.nodeKeys[0]!;
    }
    return view.nodeId;
  });

  const sidebarIdFor = (nodeId: string, itemId: string | undefined) => {
    if (!itemId) return itemId;
    const primary = sidebarPrimaryKey();
    return !nodeId || nodeId === primary ? itemId : `${nodeId}:${itemId}`;
  };
  // Every sidebar row follows what is current: a new object only when it is.
  const sidebarCurrent = computed(() => ({
    conversation: sidebarIdFor(view.nodeId, view.selected) ?? "",
    project: sidebarIdFor(view.nodeId, project()),
  }));
  // Selection may clear an unread badge. It must never sample a different
  // slice of a mirror while the sidebar's next frame is still pending.
  const sidebarInput = computed(() => {
    const net = networkStore();
    if (net && net.nodeKeys.length > 0) {
      sidebarTick();
      const all: SidebarNode[] = [];
      for (const key of net.nodeKeys) {
        const node = net.node(key);
        if (!node) continue;
        const proj = node.projects.completeList;
        all.push({
          key: node.key,
          resource: node.connection.resourceId,
          name: node.connection.name || "Node",
          sessions: node.sessions.completeList,
          sessionsReady: node.sessions.completeReady,
          projects: proj,
          requests: node.requests.completeList,
        });
      }
      return { nodes: all, primary: net.nodeKeys[0]!, source: net };
    }
    return {
      nodes: [
        {
          key: view.nodeId,
          resource: view.nodeResourceId,
          name: view.nodeName,
          sessions: view.sessions,
          projects: view.projects,
          requests: view.requests,
        },
        ...view.sidebarNodes,
      ],
      primary: view.nodeId,
      source: undefined,
    };
  });
  // Only advance local read watermarks while the app and window are in use.
  const windowActive = computed(() => {
    if (lifecycle() !== "active") return false;
    const current = hereWindow?.state();
    return current ? current.visible && current.focused : true;
  });
  const seenRevision = signal(0);
  cleanup(props.client.sidebarSeen.watch(() => seenRevision.set(props.client.sidebarSeen.version)));
  // Pure read-only derivation; per-machine read state updates run in the effect below.
  const sidebar = computed((previous: ReturnType<typeof sidebarNavigation> | undefined) => {
    seenRevision();
    const { nodes, primary } = sidebarInput();
    const selected = sidebarCurrent().conversation || undefined;
    return sidebarNavigation(nodes, primary, previous, selected, {
      store: props.client.sidebarSeen,
      network: state().networkId,
      activeWindow: windowActive(),
    });
  });
  effect(() => {
    const { nodes, primary, source } = sidebarInput();
    if (!source || source !== props.client.network) return;
    const network = state().networkId;
    const selected = sidebarCurrent().conversation || undefined;
    syncSidebarSeen(connectedSidebarNodes(source, network, nodes), primary, selected, {
      store: props.client.sidebarSeen,
      network,
      activeWindow: windowActive(),
    });
  });
  // The picker needs paths and dates only. Conversation titles live in the sidebar.
  const pickerCatalog = computed(
    (previous: { id: string; path: string; active: number }[] | undefined) => {
      const tree = sidebar();
      const result = tree.projects.flatMap((entry) => {
        const target = tree.targets.get(entry.id);
        if (target?.node !== view.nodeId) return [];
        return [{ id: target.id, path: entry.path, active: entry.active }];
      });
      return reuse(
        previous,
        result.sort((a, b) => a.path.localeCompare(b.path)),
      );
    },
  );
  const selectedSession = computed(() =>
    networkStore() ? selectedFromStore() : view.sessions.find((s) => s.id === view.selected),
  );
  const liveAgentTerminal = computed(() => {
    const session = selectedSession();
    return Boolean(
      session &&
        !session.nativeTerminal &&
        !session.unlisted &&
        state().agents.find((a) => a.id === session.agent)?.liveTerminal,
    );
  });
  const listed = computed(() => view.sessions.filter((session) => !session.unlisted));
  const running = computed(() =>
    networkStore()
      ? runningFromStore()
      : [view.sessions, ...view.sidebarNodes.map((node) => node.sessions)].reduce(
          (sum, list) =>
            sum +
            list.filter(
              (session) =>
                !session.unlisted &&
                (session.state === SessionState.RUNNING ||
                  session.state === SessionState.CANCELLING),
            ).length,
          0,
        ),
  );
  // Projects come named: the sidebar otherwise works each name out again,
  // across every project, wherever it shows one.
  const sidebarAgents = computed(() => sidebar().agents);
  const rawProjects = computed(() => sidebar().projects);
  let named: ReturnType<typeof projectNames> | undefined;
  let lastProjects: ReturnType<typeof rawProjects> = [];
  const sidebarProjects = computed((previous: AppSidebarProject[] | undefined) => {
    const projects = rawProjects();
    const stable =
      named &&
      projects.length === lastProjects.length &&
      projects.every((p, i) => p.id === lastProjects[i]!.id);
    if (!stable) named = projectNames(projects);
    const next = projects.map((entry, i) => {
      if (stable && previous && entry === lastProjects[i]) return previous[i]!;
      const name = named!.get(entry.id);
      return { ...entry, name: name?.name, hint: name?.hint };
    });
    lastProjects = projects;
    return next;
  });
  // Web's phone home has the menu alone above the machine's page.
  // A Node's home has no title, as web's; on phone the menu is alone there.
  const atHome = () => !state().selected && page() === "conversations";
  const phoneHome = () => platform.idiom === "phone" && atHome();
  const switchNode = nodeSwitch(
    (node) => props.client.selectNode(node),
    () => props.client.resumed(),
  );
  // toNode goes to node's machine and says whether that is still wanted then. Of
  // a way that no longer is, a failure is nothing to the page there is now.
  const toNode = async (node: string, wanted: () => boolean) => {
    try {
      await switchNode(node, wanted);
    } catch (cause) {
      if (wanted()) error.set(String(cause));
      return false;
    }
    return wanted();
  };
  const openNodeSession = async (node: string, id: string, wanted: () => boolean) => {
    // Restore the cached transcript in the same update as the Node switch.
    await props.client.selectNode(node, id);
    if (disposed || !wanted()) return;
    destination.set(undefined);
    error.set("");
    setProject(undefined);
    navigatePage("conversations");
    search.set(undefined);
    remember();
  };
  const replyLinks = {
    state: view,
    network: networkStore,
    open: async (target: SessionDestination) => {
      const wanted = readerMoved();
      try {
        const state = props.client.snapshot;
        const key = replyNodeKey(target, state);
        linkError.set("");
        if (key === state.nodeId) showSession(target.session);
        else await openNodeSession(key, target.session, wanted);
      } catch (cause) {
        if (!disposed && wanted())
          linkError.set(cause instanceof Error ? cause.message : String(cause));
      }
    },
  };
  const selectSidebar = async (id: string, kind: "session" | "project") => {
    const target = sidebar().targets.get(id);
    if (!target) return;
    const wanted = readerMoved();
    if (target.node === props.client.snapshot.nodeId && !props.client.resumed()) {
      try {
        if (kind === "session") {
          setProject(undefined);
          openSession(target.id);
        } else showPage("project", target.id);
      } catch (cause) {
        error.set(String(cause));
      }
      return;
    }
    if (kind === "session" && target.node !== props.client.snapshot.nodeId) {
      try {
        const back = props.client.resumed();
        if (back) await back;
        if (!wanted()) return;
        await openNodeSession(target.node, target.id, wanted);
      } catch (cause) {
        if (wanted()) error.set(String(cause));
      }
      return;
    }
    if (!(await toNode(target.node, wanted))) return;
    try {
      if (kind === "session") {
        setProject(undefined);
        openSession(target.id);
      } else showPage("project", target.id);
    } catch (cause) {
      error.set(String(cause));
    }
  };
  // onNode goes to node's machine, then does there what is asked, unless the
  // reader went elsewhere or a notification was pressed in the meantime.
  const onNode = async (node: string, then: (wanted: () => boolean) => Promise<void>) => {
    const wanted = readerMoved();
    if (!(await toNode(node, wanted))) return;
    try {
      await then(wanted);
    } catch (cause) {
      if (disposed || !wanted()) return;
      if (page() === "project" && !projectOn(props.client.snapshot)) showPage("conversations");
      error.set(commandMessage(cause));
    }
  };
  const networkMachines = (): NetworkMachine[] =>
    state().topology.length > 0
      ? state().topology
      : state().nodeId
        ? [
            {
              id: state().nodeId,
              name: state().nodeName,
              os: state().nodeOS,
              connection: nodeConnection(state()),
            },
          ]
        : [];
  const ownMachineId = () =>
    state().devices.find((device) => device.app && device.key === state().ownKey)?.nodeKey;
  const openMachine = (id: string) => {
    if (!id) {
      showPage("machine");
      return;
    }
    void onNode(id, async (wanted) => {
      if (wanted()) showPage("machine");
    });
  };
  useNotifications(
    props.client,
    () => (page() === "conversations" ? props.client.snapshot.selected : undefined),
    async ({ network, node, session }, wanted) => {
      if (network !== props.client.snapshot.networkId) {
        error.set(t("notices.elsewhere"));
        return;
      }
      if (!(await toNode(node, wanted))) return;
      try {
        setProject(undefined);
        showSession(session);
      } catch (cause) {
        error.set(String(cause));
      }
    },
  );
  const trouble = noticesTrouble();
  const currentProject = computed(() => {
    const selected = selectedSession();
    if (!selected || selected.unlisted || selected.scratch || selected.home || !selected.cwd)
      return undefined;
    const path = selected.checkout || selected.cwd;
    const project = view.projects.find((p) => p.path === path);
    return navigation([selected], project ? [project] : [], view.requests).projects.find(
      (p) => p.conversations.length > 0,
    );
  });
  // Four independent reads keep a slow repository from holding up its
  // neighbours. Publish at most once per frame, and only in this scope.
  const readBranches = async (
    paths: readonly string[],
    signal: AbortSignal,
    publish: (values: Map<string, string>) => void,
  ) => {
    const values = new Map<string, string>();
    let cursor = 0,
      frame = false;
    const worker = async () => {
      while (!signal.aborted && cursor < paths.length) {
        const path = paths[cursor++]!;
        try {
          const branch = await props.client.projectBranch(path, signal);
          if (signal.aborted) return;
          values.set(path, branch);
          if (!frame) {
            frame = true;
            requestAnimationFrame(() => {
              frame = false;
              if (!signal.aborted) publish(new Map(values));
            });
          }
        } catch {
          // Missing branch details do not prevent choosing the project.
        }
      }
    };
    await Promise.all(Array.from({ length: 4 }, worker));
  };
  const pickerBranches = signal<{
    node: string;
    values: ReadonlyMap<string, string>;
  }>({
    node: "",
    values: new Map(),
  });
  let pickerRead: AbortController | undefined;
  cleanup(() => pickerRead?.abort());
  const refreshPicker = (open: boolean) => {
    pickerRead?.abort();
    if (!open || !state().connected) return;
    const node = state().nodeId;
    pickerRead = new AbortController();
    void readBranches(
      pickerCatalog()
        .slice(0, 512)
        .map((p) => p.path),
      pickerRead.signal,
      (values) => {
        if (node === state().nodeId) pickerBranches.set({ node, values });
      },
    );
  };
  const pickerProjects = () =>
    pickerCatalog().map((entry) => ({
      ...entry,
      ...projectDetail(
        pickerBranches().node === state().nodeId
          ? pickerBranches().values.get(entry.path)
          : undefined,
        entry.active > 0 ? relative(entry.active) : undefined,
      ),
    }));
  // On a Node's home the place is chosen already, as on web: no project chip.
  const homeComposer = () => (
    <ProjectComposer
      onManageProviders={() => showPage("providers")}
      capture={props.capture}
      client={props.client}
      state={state()}
      draft={NEW_DRAFT}
      prepare={async () => project() ?? ""}
      project={project()}
      disabled={!state().connected}
      onSession={openSession}
    />
  );
  const draft = () => (
    <NewDraft
      onManageProviders={() => showPage("providers")}
      capture={props.capture}
      client={props.client}
      state={state()}
      project={project()}
      onProject={setProject}
      toNode={switchNode}
      projects={isPhone() ? pickerProjects() : []}
      readBranches={readBranches}
      onProjects={(open) => void refreshPicker(open)}
      onSession={openSession}
    />
  );
  const visiblePaths = signal<{ node: string; paths: readonly string[] } | undefined>(undefined);
  const homeBranches = signal<{ node: string; values: ReadonlyMap<string, string> }>({
    node: "",
    values: new Map(),
  });
  const branchScope = computed(() => {
    if (
      !view.connected ||
      view.selected ||
      page() !== "conversations" ||
      platform.idiom === "phone"
    )
      return "";
    const paths = networkStore()
      ? visiblePaths()?.node === view.nodeId
        ? visiblePaths()?.paths
        : undefined
      : view.projects
          .filter((p) => !p.hidden)
          .slice(0, 30)
          .map((p) => p.path);
    return paths?.length ? JSON.stringify([view.nodeId, paths.slice(0, 512)]) : "";
  });
  effect(() => {
    const scope = branchScope();
    if (!scope) return;
    const [node, paths] = JSON.parse(scope) as [string, string[]];
    const ac = new AbortController();
    requestAnimationFrame(() => {
      if (ac.signal.aborted || node !== state().nodeId) return;
      void readBranches(paths, ac.signal, (values) => homeBranches.set({ node, values }));
    });
    return () => ac.abort();
  });
  // The home page's search asks this machine what was said, with its
  // agents' history mirrored while it searches, to name and open it.
  const homeMentions = pageMentions(props.client);
  const homeQuery = signal("");
  let dialogNode = state().nodeId;
  effect(() => {
    const next = state().nodeId;
    if (next === dialogNode) return;
    dialogNode = next;
    pickerRead?.abort();
    renaming.set(undefined);
    renamingNode.set("");
    renameTitle.set("");
    renameError.set("");
    addingProject.set(false);
    addingProjectNode.set("");
    sharingConversation.set(false);
    homeQuery.set("");
    homeMentions.search("");
  });
  const homeHistory = signal(props.client.machineSearch.history);
  cleanup(props.client.machineSearch.watch(homeHistory.set));
  effect(() => {
    if (homeQuery().trim()) return props.client.machineSearch.hold();
  });
  const homePast = () => homeHistory().get(state().nodeId) ?? [];
  const homeMergedPast = () => withArchived(homePast(), state().sessions);
  const homeUnarchiving = signal<ReadonlySet<string>>(new Set());
  const homeRestoreFailures = signal<readonly ProjectRestoreFailure[]>([]);
  const homeRetryingRestoreIds = signal<ReadonlySet<string>>(new Set());
  const visibleHomeRestoreFailures = computed(() =>
    homeRestoreFailures().filter((failure) => failure.nodeId === state().nodeId),
  );
  const openHomePast = (entry: PastSession, fork = false) => {
    if (entry.session && !fork) return openSession(entry.session);
    const originNode = state().nodeId;
    void openMade(props.client.projectSettings.openPast(entry, fork), (id) => {
      if (!disposed && props.client.snapshot.nodeId === originNode) openSession(id);
    }).catch((cause) => {
      if (!disposed && props.client.snapshot.nodeId === originNode)
        error.set(commandMessage(cause));
    });
  };
  const unarchiveHomePast = (entry: PastSession) => {
    const id = entry.session;
    if (!id || !state().connected || homeUnarchiving().has(id)) return;
    const originNode = state().nodeId;
    const projects = state().projects;
    const next = new Set(homeUnarchiving());
    next.add(id);
    homeUnarchiving.set(next);
    void unarchivePastEntry({
      client: props.client,
      entry,
      nodeId: originNode,
      projects,
      onOpenSession: (sessionId) => {
        if (!disposed && props.client.snapshot.nodeId === originNode) openSession(sessionId);
      },
    })
      .catch((cause) => {
        if (disposed) return;
        if (cause instanceof ProjectRestoreError) {
          homeRestoreFailures.set(
            upsertRestoreFailure(homeRestoreFailures(), {
              nodeId: originNode,
              path: cause.path,
              sessionId: cause.sessionId,
              message: cause.causeMessage,
            }),
          );
        } else if (props.client.snapshot.nodeId === originNode) {
          error.set(commandMessage(cause));
        }
      })
      .finally(() => {
        if (disposed) return;
        const done = new Set(homeUnarchiving());
        done.delete(id);
        homeUnarchiving.set(done);
      });
  };
  const retryHomeRestore = (failed: ProjectRestoreFailure) => {
    const key = `${failed.nodeId}:${failed.sessionId}`;
    if (!state().connected || homeRetryingRestoreIds().has(key)) return;
    const next = new Set(homeRetryingRestoreIds());
    next.add(key);
    homeRetryingRestoreIds.set(next);
    void props.client
      .addProject(failed.path, failed.nodeId)
      .then(() => {
        if (!disposed) homeRestoreFailures.set(removeRestoreFailure(homeRestoreFailures(), failed));
      })
      .catch((cause) => {
        if (!disposed) {
          homeRestoreFailures.set(
            upsertRestoreFailure(homeRestoreFailures(), {
              ...failed,
              message: cause instanceof Error ? cause.message : String(cause),
            }),
          );
        }
      })
      .finally(() => {
        if (disposed) return;
        const done = new Set(homeRetryingRestoreIds());
        done.delete(key);
        homeRetryingRestoreIds.set(done);
      });
  };
  const home = () => (
    <HomePage
      state={state()}
      network={networkStore()}
      history={homePast()}
      restoreFailures={visibleHomeRestoreFailures()}
      retryingRestoreIds={homeRetryingRestoreIds()}
      onRetryRestore={state().connected ? retryHomeRestore : undefined}
      onDismissRestoreFailure={(failure) =>
        homeRestoreFailures.set(removeRestoreFailure(homeRestoreFailures(), failure))
      }
      unarchivingIds={homeUnarchiving()}
      onPast={(entry) => openHomePast(entry)}
      onUnarchivePast={state().connected ? unarchiveHomePast : undefined}
      onForkPast={state().connected ? (entry) => openHomePast(entry, true) : undefined}
      onArchive={() => showPage("archive")}
      mentions={
        homeQuery().trim()
          ? homeMentions.found(homeQuery(), state().sessions, homeMergedPast())
          : undefined
      }
      onSearch={(text) => {
        homeQuery.set(text);
        homeMentions.search(text);
      }}
      onOpenMention={(mention) => {
        const target = mention.target;
        if ("session" in target) return openSession(target.session);
        const entry = homeMergedPast().find((p) => p.id === target.past);
        if (entry) openHomePast(entry);
      }}
      composer={homeComposer()}
      onSession={openSession}
      onVisibleProjects={(node, paths) => visiblePaths.set({ node, paths })}
      branches={homeBranches().node === view.nodeId ? homeBranches().values : new Map()}
      onProject={(path) => showPage("project", path)}
      onAddProject={() => {
        addingProjectNode.set(state().nodeId);
        addingProject.set(true);
      }}
      projectMenu={(entry) => (
        <>
          <DropdownMenuItem
            onPress={() => {
              void Clipboard.writeText(entry.path).catch((cause) => error.set(String(cause)));
            }}
          >
            {sharedText("projects.copy")}
          </DropdownMenuItem>
          <DropdownMenuItem
            disabled={!state().connected}
            onPress={() => {
              void props.client.projectSettings
                .remove(entry.path)
                .catch((cause) => error.set(commandMessage(cause)));
            }}
          >
            Remove from sidebar
          </DropdownMenuItem>
        </>
      )}
      onNode={(id) => {
        void toNode(id, readerMoved());
      }}
    />
  );
  const pair = async () => {
    if (probing()) return;
    props.client.cancelRestore();
    // What went wrong is told below the field, where the on-screen keyboard is:
    // left up, it covers that, and then the field too as the page grows.
    const covered = keyboard() > 0;
    if (covered) Keyboard.dismiss();
    probing.set(true);
    error.set("");
    try {
      if (covered) await new Promise((resolve) => setTimeout(resolve, leaving()));
      await props.client.pair(invite(), password());
    } catch (cause) {
      if (cause instanceof PasswordRequired) passwordRequired.set(true);
      else error.set(String(cause));
    } finally {
      password.set("");
      probing.set(false);
    }
  };
  const connectLocal = async (node: LocalNode) => {
    if (pairingBusy()) return;
    props.client.cancelRestore();
    const covered = keyboard() > 0;
    if (covered) Keyboard.dismiss();
    probing.set(true);
    error.set("");
    try {
      if (covered) await new Promise((resolve) => setTimeout(resolve, leaving()));
      await props.client.pairLocal(node, localPassword() || undefined);
    } catch (cause) {
      if (cause instanceof PasswordRequired) localPasswordRequired.set(true);
      else error.set(String(cause));
    } finally {
      localPassword.set("");
      probing.set(false);
    }
  };
  const forgetPending = async (version: number) => {
    if (!(await props.client.forgetPendingPairing(version)) || disposed) return;
    invite.set("");
    password.set("");
    passwordRequired.set(false);
    localPassword.set("");
    error.set("");
  };
  const requestStartNetwork = async () => {
    if (
      !props.network ||
      probing() ||
      checkingLocalBeforeStart() ||
      props.network.busy() ||
      state().phase !== "unpaired"
    )
      return;
    const name = networkName();
    let found = local();
    checkIssue.set(undefined);
    if (!found && !sawLocalForCreate() && props.network.waitForLocalProbe) {
      const check = ++startCheck;
      checkingLocalBeforeStart.set(true);
      try {
        const result = await props.network.waitForLocalProbe();
        if (disposed || check !== startCheck || name !== networkName()) return;
        if (typeof result === "string") checkIssue.set(result);
        else found = result;
      } finally {
        if (!disposed && check === startCheck) checkingLocalBeforeStart.set(false);
      }
      if (check !== startCheck) return;
    }
    if (disposed || probing() || state().phase !== "unpaired" || props.network.exists()) return;
    if (found) sawLocalForCreate.set(true);
    if (
      checkIssue() ||
      shouldConfirmNewNetwork({
        hasOwnNetwork: !!props.network.exists(),
        localNode: found,
        sawLocal: sawLocalForCreate(),
      })
    ) {
      confirmingNewNetwork.set(true);
      return;
    }
    void props.network.start(name);
  };
  const submitRename = () => {
    const originNode = renamingNode();
    if (
      !state().connected ||
      !fitsTitle(renameTitle().trim()) ||
      !originNode ||
      props.client.snapshot.nodeId !== originNode
    )
      return;
    const id = renaming();
    if (!id || sessionBusy(id, "rename")) return;
    const nextTitle = renameTitle().trim();
    renameError.set("");
    void props.client
      .renameSession(id, nextTitle, originNode)
      .then(() => {
        if (props.client.snapshot.nodeId !== originNode) return;
        if (renaming() === id) renaming.set(undefined);
        else onNotice(`Renamed conversation to ${nextTitle}.`);
      })
      .catch((cause) => {
        if (props.client.snapshot.nodeId !== originNode) return;
        const msg = commandMessage(cause);
        if (renaming() === id)
          renameError.set(typeof msg === "string" ? msg : `${msg.title}. ${msg.message}`);
        else error.set(msg);
      });
  };

  let foldRef: FoldProviderRef | undefined;
  let hydratingFolds = false;
  const savedFolds = signal<Record<string, boolean> | undefined>(undefined);
  void Storage.getItem("vandra.sidebar.folds")
    .then((raw) => {
      if (!raw) return;
      const parsed = JSON.parse(raw) as unknown;
      if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return;
      const clean: Record<string, boolean> = {};
      for (const [k, v] of Object.entries(parsed)) {
        if (typeof v === "boolean") clean[k] = v;
      }
      savedFolds.set(clean);
      if (foldRef) {
        hydratingFolds = true;
        try {
          for (const [k, v] of Object.entries(clean)) foldRef.set(k, v);
        } finally {
          hydratingFolds = false;
        }
      }
    })
    .catch(() => {});

  return (
    <If
      when={state().phase === "paired"}
      else={
        <View
          class="flex-1 bg-background text-foreground"
          onLayout={(event) => firstWidth.set(event.bounds.size.width)}
          // Keep pairing actions above the keyboard and clear of system bars.
          style={
            platform.os === "ios"
              ? { paddingLeft: safeArea().left, paddingRight: safeArea().right }
              : platform.os === "android"
                ? {
                    paddingTop: safeArea().top,
                    paddingBottom: Math.max(safeArea().bottom, keyboard()),
                    paddingLeft: safeArea().left,
                    paddingRight: safeArea().right,
                  }
                : {}
          }
        >
          <ScrollArea class="flex-1">
            <View class="min-h-full items-center justify-center gap-10 px-6 py-12">
              <FirstLaunchBrand busy={!!props.network?.busy() || state().phase === "pairing"} />
              <View class={wide() ? "flex-row items-start gap-12" : "w-full max-w-sm gap-10"}>
                <View class={wide() ? "w-96 gap-6" : "gap-6"}>
                  <If when={creatingShown()}>
                    <Text weight="medium">Join a Network</Text>
                  </If>
                  <If when={showLocal()}>
                    <View
                      testID="local-node-card"
                      class="gap-3 rounded-lg border border-border bg-card p-4"
                    >
                      <View class="flex-row items-center gap-3">
                        <Icon name="Computer" />
                        <View class="min-w-0 flex-1 gap-0.5">
                          <Text weight="medium">{local()?.networkName || local()?.name || ""}</Text>
                          <Text size="sm" tone="muted">
                            {local()?.networkName && local()?.name !== local()?.networkName
                              ? `${local()?.name} · Running on this Mac`
                              : "Running on this Mac"}
                          </Text>
                        </View>
                      </View>
                      <If when={localRequiresPassword()}>
                        <Field>
                          <FieldLabel text="Password" />
                          <Input
                            testID="local-node-password"
                            accessibilityLabel="Password"
                            type="password"
                            autoCapitalize="none"
                            autoCorrect="off"
                            value={localPassword()}
                            disabled={probing() || state().phase !== "unpaired"}
                            onValueChange={(event) => localPassword.set(event.value)}
                          />
                        </Field>
                      </If>
                      <Button
                        testID="connect-local-node"
                        variant="default"
                        disabled={
                          probing() ||
                          scanning() ||
                          (localRequiresPassword() && !localPassword()) ||
                          props.network?.busy() ||
                          state().phase !== "unpaired"
                        }
                        onPress={() => {
                          const node = local();
                          if (node) void connectLocal(node);
                        }}
                      >
                        Connect to this Mac
                      </Button>
                    </View>
                  </If>
                  <If when={shownNearby().length}>
                    <View class="items-center gap-4">
                      <View
                        class={`flex-row flex-wrap gap-4 ${creatingShown() ? "self-start" : "justify-center"}`}
                      >
                        <Each
                          of={shownNearby().filter(
                            (node, index, all) =>
                              all.findIndex((other) => other.network === node.network) === index,
                          )}
                          key={(node) => node.network}
                        >
                          {(node) => (
                            <BaseButton
                              class="w-36 items-center gap-2 rounded-lg cursor-pointer disabled:cursor-default"
                              disabled={pairingBusy()}
                              onPress={() =>
                                void props.client
                                  .pairNearby(node())
                                  .catch((cause) => error.set(String(cause)))
                              }
                            >
                              <DoodleBox width={144} height={88} draw>
                                <Icon name="Computer" />
                              </DoodleBox>
                              <Text class="self-stretch text-center" size="sm">
                                {node().networkName || node().name}
                              </Text>
                            </BaseButton>
                          )}
                        </Each>
                      </View>
                    </View>
                  </If>
                  <View class="gap-2">
                    <InputGroup size="lg">
                      <InputGroupAddon>
                        <Icon name="Link01" />
                      </InputGroupAddon>
                      <InputGroupInput
                        testID="pair-link"
                        // Android paints even a zero-width ring. Only the group owns the outline.
                        style={platform.os === "android" ? { boxShadow: "none" } : undefined}
                        accessibilityLabel="Pairing link or address"
                        value={invite()}
                        onValueChange={(event) => {
                          invite.set(event.value);
                          passwordRequired.set(false);
                          password.set("");
                        }}
                        disabled={props.network?.busy() || state().phase !== "unpaired"}
                        placeholder="Paste a pairing link, or an address"
                      />
                      <InputGroupAddon align="inline-end">
                        <If when={platform.os === "ios"}>
                          <IconButton
                            testID="scan-pairing"
                            icon="QrCodeScan"
                            label="Scan QR code"
                            disabled={scanning() || state().phase !== "unpaired"}
                            onPress={() => void scan()}
                          />
                        </If>
                        <InputGroupButton
                          testID="pair"
                          variant="default"
                          size="sm"
                          disabled={
                            probing() ||
                            scanning() ||
                            !invite().trim() ||
                            (passwordRequired() && !password()) ||
                            props.network?.busy() ||
                            state().phase !== "unpaired"
                          }
                          onPress={() => void pair()}
                        >
                          {state().pendingPairing ? "Retry pairing" : "Connect"}
                        </InputGroupButton>
                      </InputGroupAddon>
                    </InputGroup>
                    <If when={passwordRequired()}>
                      <Field>
                        <FieldLabel text="Password" />
                        <Input
                          testID="pair-password"
                          accessibilityLabel="Password"
                          type="password"
                          autoCapitalize="none"
                          autoCorrect="off"
                          value={password()}
                          disabled={probing() || state().phase !== "unpaired"}
                          onValueChange={(event) => password.set(event.value)}
                        />
                      </Field>
                    </If>
                  </View>
                  <If
                    when={
                      state().phase === "unpaired" &&
                      state().pendingPairing &&
                      state().pairingVersion !== undefined
                    }
                  >
                    <Text size="sm" tone="muted">
                      Use a fresh link from the same Node to retry with this device.
                    </Text>
                    <ForgetPairing
                      testID="forget-pending"
                      pending
                      version={state().pairingVersion}
                      disabled={probing() || scanning() || props.network?.busy()}
                      onForget={(version) => void forgetPending(version)}
                    />
                  </If>
                  <If when={discoveryStatus()}>
                    <Text size="sm" tone="muted">
                      {discoveryStatus()}
                    </Text>
                  </If>
                  <If when={state().code}>
                    <Text mono>Confirm {state().code} on your Node.</Text>
                  </If>
                  <If when={state().phase === "pairing"}>
                    <Button variant="outline" onPress={() => props.client.cancelPairing()}>
                      Cancel pairing
                    </Button>
                  </If>
                  <If when={error() || state().error}>
                    <MessageError
                      title="Could not connect"
                      description={errorText() || state().error}
                    />
                  </If>
                  <If when={relaying()}>
                    <RelayPairing
                      client={props.client}
                      expanded={relaying()}
                      disabled={!!props.network?.busy() || state().phase !== "unpaired"}
                    />
                  </If>
                  <View
                    class={`flex-row flex-wrap gap-x-4 gap-y-2 ${creatingShown() ? "" : "justify-center"}`}
                  >
                    <DropdownMenu
                      align={creatingShown() ? "start" : "center"}
                      trigger={<QuietLink testID="more-ways" label="Other ways" />}
                    >
                      <DropdownMenuItem
                        disabled={props.network?.busy() || state().phase !== "unpaired"}
                        onPress={() => relaying.set(!relaying())}
                      >
                        Join with a relay code
                      </DropdownMenuItem>
                      <If when={props.onAnonymous}>
                        <DropdownMenuItem onPress={() => props.onAnonymous?.()}>
                          Open a shared conversation
                        </DropdownMenuItem>
                      </If>
                    </DropdownMenu>
                    <If
                      when={
                        !!props.network?.refreshLocal &&
                        (!props.network.exists() || props.network.recovering?.())
                      }
                    >
                      <QuietLink
                        testID="refresh-local-node"
                        label={props.network?.probingLocal?.() ? "Checking…" : "Refresh"}
                        disabled={
                          !!props.network?.probingLocal?.() ||
                          !!props.network?.busy() ||
                          state().phase !== "unpaired"
                        }
                        onPress={() => void props.network?.refreshLocal?.()}
                      />
                    </If>
                    <If when={props.network && !creatingShown()}>
                      <QuietLink
                        testID="new-network"
                        label="New Network"
                        disabled={props.network?.busy() || state().phase !== "unpaired"}
                        onPress={() => creating.set(true)}
                      />
                    </If>
                  </View>
                </View>
                <If when={creatingShown()}>
                  <View
                    class={
                      wide()
                        ? "w-80 gap-6 border-l border-border pl-12"
                        : "gap-6 border-t border-border pt-10"
                    }
                  >
                    <If
                      when={props.network?.exists()}
                      else={
                        <View class="gap-4">
                          <Text weight="medium">Start a new Network</Text>
                          <If when={mode().kind === "local-node" || sawLocalForCreate()}>
                            <Text size="sm" tone="muted">
                              Starts a separate Network without existing sessions.
                            </Text>
                          </If>
                          <Field>
                            <FieldLabel text="Network name" />
                            <Input
                              testID="network-name"
                              accessibilityLabel="Network name"
                              placeholder="My Network"
                              value={networkName()}
                              disabled={
                                checkingLocalBeforeStart() ||
                                props.network?.busy() ||
                                state().phase !== "unpaired"
                              }
                              onValueChange={(event) => networkName.set(event.value)}
                            />
                          </Field>
                          <Button
                            testID="start-network"
                            variant={
                              mode().kind === "local-node" ||
                              sawLocalForCreate() ||
                              shownNearby().length
                                ? "outline"
                                : "default"
                            }
                            disabled={
                              !networkName().trim() ||
                              probing() ||
                              checkingLocalBeforeStart() ||
                              props.network?.busy() ||
                              state().phase !== "unpaired"
                            }
                            onPress={() => void requestStartNetwork()}
                          >
                            {props.network?.busy()
                              ? "Starting Node…"
                              : checkingLocalBeforeStart()
                                ? "Checking…"
                                : "Start"}
                          </Button>
                          <If when={checkingLocalBeforeStart()}>
                            <Button
                              testID="cancel-start-check"
                              variant="ghost"
                              onPress={cancelStartCheck}
                            >
                              Cancel
                            </Button>
                          </If>
                          <If when={creating() && !checkingLocalBeforeStart()}>
                            <Button
                              variant="ghost"
                              disabled={props.network?.busy()}
                              onPress={() => {
                                creating.set(false);
                                if (!local()) sawLocalForCreate.set(false);
                              }}
                            >
                              Cancel
                            </Button>
                          </If>
                        </View>
                      }
                    >
                      <View class="gap-4">
                        <Text weight="medium">Your Network</Text>
                        <Button
                          testID="start-network"
                          disabled={pairingBusy()}
                          onPress={() => void props.network?.start(networkName())}
                        >
                          {props.network?.busy() ? "Starting Node…" : "Start saved Network"}
                        </Button>
                        <Button
                          variant="ghost"
                          disabled={pairingBusy()}
                          onPress={() => void props.network?.reconnect()}
                        >
                          Reconnect saved pairing
                        </Button>
                      </View>
                    </If>
                    <If when={props.network?.error()}>
                      <MessageError title="Could not start" description={props.network?.error()} />
                    </If>
                  </View>
                </If>
              </View>
            </View>
          </ScrollArea>
          <AlertDialog
            open={confirmingNewNetwork()}
            onOpenChange={(event) => confirmingNewNetwork.set(event.open)}
          >
            <AlertDialogHeader>
              <AlertDialogTitle text="Start a separate Network?" />
              <AlertDialogDescription
                text={
                  checkIssue() === "timeout"
                    ? "The check for a Node on this Mac timed out. Cancel to retry, or confirm to start a separate Network."
                    : checkIssue() === "incomplete"
                      ? "The response from this Mac was incomplete. Cancel to retry, or confirm to start a separate Network."
                      : "This starts a second Network on this Mac. Existing sessions on your running Vandra Node will not appear here."
                }
              />
            </AlertDialogHeader>
            <AlertDialogFooter>
              <View class="flex-row gap-2">
                <Button
                  testID="cancel-new-network"
                  variant="outline"
                  onPress={() => confirmingNewNetwork.set(false)}
                >
                  Cancel
                </Button>
                <Button
                  testID="confirm-start-network"
                  variant="default"
                  disabled={pairingBusy()}
                  onPress={() => {
                    confirmingNewNetwork.set(false);
                    void props.network?.start(networkName());
                  }}
                >
                  Start new Network
                </Button>
              </View>
            </AlertDialogFooter>
          </AlertDialog>
          {props.networkPicker?.(false)}
        </View>
      }
    >
      <TranscriptPreviewProviders onOpenImage={openImage} onOpenAttachment={openAttachment}>
        <FoldProvider
          ref={(ref) => {
            foldRef = ref;
            const held = savedFolds();
            if (ref && held) {
              hydratingFolds = true;
              try {
                for (const [k, v] of Object.entries(held)) ref.set(k, v);
              } finally {
                hydratingFolds = false;
              }
            }
          }}
          defaultValue={savedFolds()}
          onValueChange={({ value }) => {
            if (hydratingFolds) return;
            savedFolds.set(value);
            void Storage.setItem("vandra.sidebar.folds", JSON.stringify(value)).catch(() => {});
          }}
        >
          <AgentApp
            titlebar
            titlebarInsets={bar.present() ? undefined : { inset: 80, end: 16 }}
            back={bar.present() ? undefined : { disabled: !historyState().back }}
            forward={bar.present() ? undefined : { disabled: !historyState().forward }}
            shellBar={bar.present()}
            shellBottom={bar.foot()}
            defaultSidebarWidth={bar.present() ? 320 : undefined}
            // Beside the bar as the web app has them: how narrow a wider list may
            // make the main area, and when a panel or the list has no room.
            minMainWidthBesideSidebar={bar.present() ? 432 : undefined}
            minTouchMainWidth={bar.present() ? 368 : undefined}
            open={bar.present() ? listDocked() : undefined}
            onOpenChange={({ open }) => listDocked.set(open)}
            sheetOpen={bar.present() || platform.os === "android" ? listSheet() : undefined}
            onSheetOpenChange={({ open }) => listSheet.set(open)}
            onSidebarSheetChange={({ sheet }) => listOver.set(sheet)}
            onBack={() => void move(-1)}
            onForward={() => void move(1)}
            rail={() => (
              <AgentAppRail
                label="Workspace"
                header={
                  <AgentAppRailBrand label="Vandra">
                    <BrandMark size={24} />
                  </AgentAppRailBrand>
                }
              >
                <AgentAppRailItem
                  icon="Folder01"
                  label={sharedText("projects.title")}
                  current={page() === "conversations" || page() === "new"}
                  onPress={() => {
                    try {
                      showPage("conversations");
                    } catch (cause) {
                      error.set(String(cause));
                    }
                  }}
                />
                <AgentAppRailItem
                  testID="providers-page"
                  icon="CloudServer"
                  label="Providers"
                  current={
                    page() === "providers" ||
                    page() === "own-configuration" ||
                    page() === "provider-console"
                  }
                  onPress={() => showPage("providers")}
                />
                <AgentAppRailItem
                  testID="plugins-page"
                  icon="GridView"
                  label={pt("plugins.title")}
                  current={page() === "plugins"}
                  onPress={() => {
                    pluginPage.set(undefined);
                    showPage("plugins");
                  }}
                />
                <AgentAppRailItem
                  testID="network-page"
                  icon="LaptopPhoneSync"
                  label={sharedText("network.title")}
                  current={areaSidebar()?.title === "Network"}
                  onPress={() => showPage("network")}
                />
                <AgentAppRailItem
                  icon="Share01"
                  label="Sharing"
                  current={page() === "sharing"}
                  onPress={() => showPage("sharing")}
                />
                <AgentAppRailItem
                  testID="usage-page"
                  icon="ChartColumn"
                  label="Usage"
                  current={page() === "usage"}
                  onPress={() => showPage("usage")}
                />
                <AgentAppRailFooter>
                  <AgentAppRailItem
                    icon="Settings01"
                    label={sharedText("settings.title")}
                    current={areaSidebar()?.title === "Settings"}
                    onPress={() => showPage("settings")}
                  />
                  <DropdownMenu
                    side="top"
                    trigger={
                      <AgentAppRailItem
                        icon="Globe02"
                        label={sharedText("language.title")}
                        pressed={false}
                      />
                    }
                  >
                    <Each
                      of={[
                        {
                          value: "system" as const,
                          label: sharedText("language.system"),
                        },
                        ...languageOptions,
                      ]}
                      key={(entry) => entry.value}
                    >
                      {(entry) => (
                        <DropdownMenuItem
                          role="radio"
                          accessibilityLabel={entry().label}
                          onPress={() => {
                            void savePreferences(
                              themePreference(),
                              enterSends(),
                              pictureQuality(),
                              entry().value,
                            ).catch((cause) => error.set(String(cause)));
                          }}
                        >
                          <If when={languagePreference() === entry().value}>
                            <Icon name="Tick02" />
                          </If>
                          {entry().label}
                        </DropdownMenuItem>
                      )}
                    </Each>
                  </DropdownMenu>
                  <AgentAppRailItem
                    icon={themePreference() === "dark" ? "Moon02" : "Sun03"}
                    label={`Theme: ${themePreference()}`}
                    onPress={() => {
                      const next =
                        themePreference() === "system"
                          ? "light"
                          : themePreference() === "light"
                            ? "dark"
                            : "system";
                      void savePreferences(next, enterSends()).catch((cause) =>
                        error.set(String(cause)),
                      );
                    }}
                  />
                  <AgentAppRailItem
                    testID="pair-device-page"
                    icon="SmartPhone01"
                    label="Connect phone"
                    current={page() === "pair-device"}
                    disabled={!state().connected}
                    onPress={() => showPage("pair-device")}
                  />
                </AgentAppRailFooter>
              </AgentAppRail>
            )}
            sidebar={() => (
              <If
                when={!!areaSidebar()}
                else={
                  <AgentAppSidebar
                    labels={{
                      projects: sharedText("projects.title"),
                      moreConversations: sharedText("chats.moreConversations"),
                      status: {
                        running: sharedText("projects.running"),
                        waiting: sharedText("projects.waiting"),
                        error: sharedText("projects.error"),
                        unread: sharedText("chats.unread"),
                      },
                      subconversationStatus: {
                        running: sharedText("chats.subconversationRunning"),
                        waiting: sharedText("chats.subconversationWaiting"),
                        error: sharedText("chats.subconversationError"),
                        unread: sharedText("chats.subconversationUnread"),
                      },
                    }}
                    compactChildren
                    onSearch={() => {
                      search.set("");
                    }}
                    layout="tree"
                    onAddProject={() => {
                      addingProjectNode.set(state().nodeId);
                      addingProject.set(true);
                    }}
                    searchable
                    addable
                    newConversations
                    defaultProjectsOpen
                    projects={sidebarProjects()}
                    conversations={sidebar().loose}
                    renderIcon={({ id }) => (
                      <AgentMark
                        id={sidebarAgents().get(id) ?? ""}
                        class="size-4 tint-muted-foreground shrink-0"
                      />
                    )}
                    conversationMenu={(conversation) => {
                      const target = sidebar().targets.get(conversation.id);
                      return target?.node === state().nodeId ? (
                        <SessionActions id={target.id} />
                      ) : undefined;
                    }}
                    projectMenu={(entry) => (
                      <>
                        <DropdownMenuItem
                          onPress={() => {
                            void selectSidebar(entry.id, "project");
                          }}
                        >
                          Open project
                        </DropdownMenuItem>
                        <DropdownMenuItem
                          onPress={() => {
                            void Clipboard.writeText(entry.path).catch((cause) =>
                              error.set(String(cause)),
                            );
                          }}
                        >
                          Copy path
                        </DropdownMenuItem>
                        <DropdownMenuItem
                          disabled={
                            !state().connected ||
                            sidebar().targets.get(entry.id)?.node !== state().nodeId
                          }
                          onPress={() => {
                            const target = sidebar().targets.get(entry.id);
                            showPage("project", target?.id ?? entry.path);
                            void props.client.projectSettings
                              .remove(entry.path)
                              .catch((cause) => error.set(commandMessage(cause)));
                          }}
                        >
                          Remove from sidebar
                        </DropdownMenuItem>
                      </>
                    )}
                    newConversationProject="none"
                    onNewConversation={({ project }) =>
                      void startSidebarDraft(sidebar(), project, onNode, startDraft)
                    }
                    header={
                      <NetworkTitle
                        name={state().networkName}
                        available={state().connected}
                        onRename={(name) => props.client.networkSettings.rename(name)}
                        onNotice={onNotice}
                        running={running()}
                      />
                    }
                    current={sidebarCurrent()}
                    onSelect={({ target }) => {
                      if (target.conversation) void selectSidebar(target.conversation, "session");
                      else if (target.project) void selectSidebar(target.project, "project");
                      else showPage("conversations");
                    }}
                  />
                }
              >
                <AgentAppAreaSidebar
                  searchable
                  newConversations
                  labels={{
                    search: areaSidebar()!.title === "Settings" ? "Search workspace" : "Search",
                  }}
                  header={
                    areaSidebar()!.title === "Settings" ? (
                      <Text weight="medium">Settings</Text>
                    ) : (
                      <NetworkTitle
                        name={state().networkName}
                        available={state().connected}
                        onRename={(name) => props.client.networkSettings.rename(name)}
                        onNotice={onNotice}
                      />
                    )
                  }
                  onSearch={() => search.set("")}
                  onNewConversation={() => startDraft()}
                  sections={areaRows(areaSidebar()!.sections)}
                  renderIcon={({ id }) => areaItem(id)?.mark ?? null}
                  onSelect={({ item }) => {
                    const row = areaItem(item);
                    if (!row?.disabled) row?.onSelect();
                  }}
                />
              </If>
            )}
          >
            <If
              when={
                !state().connected || (settingPages.has(page()) && state().writes === "checking")
              }
            >
              <Text size="xs" tone="muted">
                {state().connected ? "Syncing…" : "Offline"}
              </Text>
            </If>
            <If when={search() !== undefined}>
              <WorkspaceSearch
                client={props.client}
                state={state()}
                query={search() ?? ""}
                onQuery={search.set}
                onClose={() => search.set(undefined)}
                onProject={(row) =>
                  void onNode(row.node.key, async (wanted) => {
                    const path = row.listed ? row.path : await props.client.addProject(row.path);
                    if (wanted()) showPage("project", path);
                  })
                }
                onConversation={(node, id) => void onNode(node, async () => openSession(id))}
                onAddPath={(path) =>
                  void onNode(state().nodeId, async (wanted) => {
                    const added = await props.client.addProject(path);
                    if (wanted()) showPage("project", added);
                  })
                }
                onMessages={(text) => {
                  searchText.set(text);
                  showPage("search");
                }}
              />
            </If>
            <If when={addingProject()}>
              <AddProject
                client={props.client}
                node={addingProjectNode()}
                nodeName={state().nodeName}
                onClose={() => addingProject.set(false)}
                onNotice={onNotice}
              />
            </If>
            <If when={sharingConversation() && state().selected}>
              <ShareConversation
                client={props.client}
                state={state()}
                onClose={() => sharingConversation.set(false)}
              />
            </If>
            <PairingApproval
              pairings={state().pairings}
              commands={state().pairingCommands}
              multi={state().topology.length > 1}
              onAnswer={(nodeId, id, allow) => props.client.answerPairing(nodeId, id, allow)}
              onStop={(nodeId, id) => props.client.stopPairing(nodeId, id)}
              onCheck={(nodeId, id) => props.client.checkPairing(nodeId, id)}
              onDismiss={(nodeId, id) => props.client.abandonPairing(nodeId, id)}
            />
            <FieldDialog
              open={!!renaming()}
              onOpenChange={({ open }) => {
                if (!open) renaming.set(undefined);
              }}
              title="Rename conversation"
              labels={{ save: "Rename", cancel: "Cancel" }}
              pending={sessionAction(renaming(), "rename")?.phase === "pending"}
              canSave={
                state().connected &&
                !sessionBusy(renaming(), "rename") &&
                fitsTitle(renameTitle().trim())
              }
              onSave={submitRename}
            >
              {/* FieldDialog children are not lazy in agentui-nsh 0.1.43, so mount
                  them only while open to avoid nsh 0.8.1 disposing kept inputs on close. */}
              <If when={!!renaming()}>
                <Field>
                  <FieldLabel text="Title" />
                  <Input
                    testID="conversation-title"
                    value={renameTitle()}
                    onValueChange={(event) => renameTitle.set(event.value)}
                    onSubmit={submitRename}
                  />
                  <If when={renameError()}>
                    <Text tone="destructive">{renameError()}</Text>
                  </If>
                  <If when={sessionAction(renaming(), "rename")?.phase === "uncertain"}>
                    <View class="flex-row gap-2">
                      <Button
                        disabled={!state().connected}
                        onPress={() => {
                          const id = renaming();
                          if (id)
                            void props.client
                              .checkSessionCommand(id, "rename")
                              .catch((cause) => renameError.set(String(cause)));
                        }}
                      >
                        Check outcome
                      </Button>
                      <Button
                        variant="ghost"
                        onPress={() => {
                          const id = renaming();
                          if (id) props.client.abandonSessionCommand(id, "rename");
                          renameError.set("");
                        }}
                      >
                        Dismiss
                      </Button>
                    </View>
                  </If>
                </Field>
              </If>
            </FieldDialog>
            <AgentAppPanels
              bar={!!openedImage() || attachmentOpen() || terminalOpen()}
              title={
                terminalOpen()
                  ? liveAgentTerminal()
                    ? sharedText("terminal.agent")
                    : "Terminal"
                  : attachmentOpen()
                    ? (attachmentPreview.currentRequest()?.file.name ?? "Preview")
                    : String(openedImage()?.title || openedImage()?.alt || "Browser")
              }
              open={panelOpen()}
              onOpenChange={({ open }) => {
                if (!open) closePanel();
                else if (!openedImage() && !attachmentOpen()) browserOpen.set(true);
              }}
              defaultSize={600}
              minSize={400}
              panel={() => (
                <If
                  when={openedImage()}
                  else={
                    <If
                      when={attachmentOpen()}
                      else={
                        <If
                          when={terminalOpen()}
                          else={
                            <If when={browserOpen()}>
                              <BrowserPage client={props.client.browser} panel />
                            </If>
                          }
                        >
                          <WorkspaceTerminal
                            client={props.client}
                            inputEnabled={terminalOpen}
                            session={state().selected}
                            connected={state().connected}
                            liveAgentTerminal={liveAgentTerminal()}
                          />
                        </If>
                      }
                    >
                      <AttachmentPreviewPanel
                        state={attachmentPreview.state}
                        onRetry={attachmentPreview.retry}
                      />
                    </If>
                  }
                >
                  <View class="flex-1 min-h-0">
                    <If when={sharpImageStatus() === "failed"}>
                      <View
                        testID="sharp-image-error"
                        class="flex-row flex-wrap items-center justify-between gap-2 border-b border-border bg-muted px-3 py-2"
                      >
                        <Text size="xs" tone="muted">
                          {t("image.sharpFailed")}
                        </Text>
                        <Button
                          testID="retry-sharp-image"
                          size="sm"
                          variant="outline"
                          onPress={() => {
                            const current = openedImage();
                            if (current) loadSharpImage(current);
                          }}
                        >
                          {t("dialog.retry")}
                        </Button>
                      </View>
                    </If>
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
                          ...(openedImage()?.description
                            ? [String(openedImage()!.description)]
                            : []),
                        ]}
                      />
                    </View>
                  </View>
                </If>
              )}
            >
              <AgentAppHeader
                // Settings and Archive render the sidebar button in their own title rows.
                sidebarButton={
                  bar.present() && !!areaSidebar() && page() !== "settings" && page() !== "archive"
                }
                project={currentProject()}
                projectLink={platform.idiom !== "phone" && !!currentProject()}
                // On phone web names the project in muted text under the title.
                onProjectSelect={
                  platform.idiom === "phone"
                    ? undefined
                    : () => {
                        const selectedProject = currentProject();
                        showPage("project", selectedProject?.id);
                      }
                }
                title={
                  atHome()
                    ? ""
                    : selectedSession()?.title ||
                      (page() === "project"
                        ? project()?.split("/").at(-1) || "Project"
                        : page() === "new"
                          ? "New conversation"
                          : page() === "conversations"
                            ? "Conversations"
                            : "")
                }
                actions={() => (
                  <View class="flex-row items-center gap-1">
                    <If
                      when={
                        !!state().selected && (platform.idiom !== "phone" || liveAgentTerminal())
                      }
                    >
                      <IconButton
                        icon="CommandLine"
                        label={liveAgentTerminal() ? sharedText("terminal.agent") : "Terminal"}
                        testID="terminal-panel"
                        disabled={!state().connected}
                        onPress={() => {
                          closeOpenedImage();
                          attachmentPreview.close();
                          browserOpen.set(false);
                          terminalOpen.set(!terminalOpen());
                        }}
                      />
                    </If>
                    <BackgroundWorkButton session={selectedSession()} now={Date.now()} />
                    <If when={!phoneHome() && !bar.present()}>
                      <AgentAppPanelTrigger />
                    </If>
                    <If when={state().selected}>
                      <DropdownMenu
                        trigger={<IconButton icon="MoreHorizontal" label="Conversation actions" />}
                      >
                        <SessionActions id={state().selected} />
                        <If when={platform.idiom === "phone"}>
                          <DropdownMenuItem
                            disabled={!state().connected}
                            onPress={() => {
                              closeOpenedImage();
                              attachmentPreview.close();
                              browserOpen.set(false);
                              terminalOpen.set(true);
                            }}
                          >
                            Terminal
                          </DropdownMenuItem>
                        </If>
                        <DropdownMenuItem
                          disabled={!state().connected}
                          onPress={() => sharingConversation.set(true)}
                        >
                          Share
                        </DropdownMenuItem>
                        <DropdownMenuItem
                          disabled={
                            forking() ||
                            !state().connected ||
                            !state().agents.find((a) => a.id === selectedSession()?.agent)?.fork ||
                            !state().items.some(
                              (i) => i.kind.case === "agent" && state().itemOffsets.has(i.id),
                            )
                          }
                          onPress={() => {
                            const last = state().items.findLast(
                              (i) => i.kind.case === "agent" && state().itemOffsets.has(i.id),
                            );
                            const origin = forkScope(state());
                            const current = () =>
                              !disposed && forkScope(props.client.snapshot) === origin;
                            if (!last || forking() || !current()) return;
                            forkPending.set(new Set(forkPending()).add(origin));
                            void openMade(props.client.fork(last.id, state().nodeId), (id) => {
                              if (current()) openSession(id);
                            })
                              .catch((cause) => {
                                if (current()) error.set(commandMessage(cause));
                              })
                              .finally(() => {
                                if (disposed) return;
                                const pending = new Set(forkPending());
                                pending.delete(origin);
                                forkPending.set(pending);
                              });
                          }}
                        >
                          Fork from latest reply
                        </DropdownMenuItem>
                      </DropdownMenu>
                    </If>
                  </View>
                )}
              />
              <If when={page() === "settings"}>
                <View class="px-4 pb-3">{props.networkPicker?.(true)}</View>
              </If>
              <If when={linkError()}>
                <View class="px-4 pb-3">
                  <MessageError
                    title={linkError()}
                    action={
                      <Button
                        testID="dismiss-link-error"
                        size="sm"
                        variant="ghost"
                        onPress={() => linkError.set("")}
                      >
                        Dismiss
                      </Button>
                    }
                  />
                </View>
              </If>
              <AsideKeyboard>
                <If
                  when={
                    creation().command?.phase === "uncertain" &&
                    !["new", "conversations", "project"].includes(page())
                  }
                >
                  <View class="px-4 pb-3">
                    <MessageError
                      title="Creation outcome unknown"
                      description="Check with the Node before starting another conversation."
                    />
                    <Button
                      disabled={!state().connected}
                      onPress={() => {
                        const originNode = state().nodeId;
                        const checked = props.client.creation.check().then((id) => {
                          if (!disposed && id && props.client.snapshot.nodeId === originNode)
                            error.set("");
                          return id;
                        });
                        void openMade(checked, (id) => {
                          if (!disposed && props.client.snapshot.nodeId === originNode)
                            openSession(id);
                        }).catch((cause) => {
                          if (!disposed && props.client.snapshot.nodeId === originNode)
                            error.set(String(cause));
                        });
                      }}
                    >
                      Check creation outcome
                    </Button>
                  </View>
                </If>
                <If
                  when={(() => {
                    const ops = pageWriteOps(page(), networkSection());
                    return (
                      ops.length > 0 &&
                      state().writes !== undefined &&
                      props.client.writesFor(ops) === "refused"
                    );
                  })()}
                >
                  <View class="px-4 pb-3">
                    <MessageError title="Settings are read-only" description={MISMATCH} />
                  </View>
                </If>
                <If when={requestNotice().message}>
                  <View class="px-4 pb-3">
                    <MessageError
                      title={requestNotice().title}
                      status={requestNotice().unknown ? "unknown" : undefined}
                      description={requestNotice().message}
                    />
                  </View>
                </If>
              </AsideKeyboard>
              <If
                when={[
                  "machines",
                  "settings",
                  "archive",
                  "usage",
                  "search",
                  "devices",
                  "defaults",
                  "providers",
                  "provider-console",
                  "plugins",
                  "own-configuration",
                  "sharing",
                  "project",
                  "voice",
                  "exits",
                  "network-settings",
                  "pair-device",
                ].includes(page())}
                else={
                  <If
                    when={state().selected}
                    else={
                      <If
                        when={page() === "new"}
                        else={
                          <If
                            when={page() === "machine"}
                            else={
                              <If when={page() === "network"} else={home()}>
                                <NetworkPage
                                  name={state().networkName}
                                  machines={networkMachines()}
                                  devices={state().devices}
                                  relays={state().relays}
                                  connections={state().connections}
                                  now={Date.now()}
                                  ownKey={state().ownKey}
                                  onMachine={openMachine}
                                  onDevices={() => showPage("devices")}
                                  onPairDevice={() => showPage("pair-device")}
                                  onRelays={() => showNetwork("relays")}
                                />
                              </If>
                            }
                          >
                            <MachinePage
                              joining={
                                <JoiningManagement
                                  client={props.client}
                                  connected={state().connected}
                                />
                              }
                              lending={
                                <ExitManagement
                                  client={props.client}
                                  connected={state().connected}
                                  mode="lending"
                                />
                              }
                              name={state().nodeName}
                              os={state().nodeOS}
                              installations={state().installations}
                              connection={nodeConnection(state())}
                              agents={state().agents}
                              projects={state().projects}
                              sessions={listed()}
                              requests={state().requests}
                              onSession={openSession}
                              onLan={() => showNetwork("lan")}
                              onHttps={() => showNetwork("https")}
                              onPassword={() => showNetwork("password")}
                              onProject={(path) => {
                                showPage("project", path);
                              }}
                            />
                          </If>
                        }
                      >
                        {draft()}
                      </If>
                    }
                  >
                    <ReplyLinks.Provider value={replyLinks}>
                      <Conversation
                        onManageProviders={() => showPage("providers")}
                        client={props.client}
                        snapshot={state()}
                        capture={props.capture}
                      />
                    </ReplyLinks.Provider>
                  </If>
                }
              >
                <If when={page() === "machines"}>
                  <MachinesPage
                    machines={networkMachines()}
                    ownId={ownMachineId()}
                    onMachine={openMachine}
                  />
                </If>
                <If when={page() === "network-settings" || page() === "pair-device"}>
                  <NetworkSettings
                    offeredRelay={offeredRelay()}
                    inlinePairings={false}
                    onOfferRead={() => offeredRelay.set(undefined)}
                    onBack={() => showPage("network")}
                    client={props.client}
                    state={state()}
                    page={page() === "pair-device" ? "pair" : networkSection()}
                  />
                </If>
                <If when={page() === "exits"}>
                  <ExitManagement
                    client={props.client}
                    connected={state().connected}
                    mode="exits"
                  />
                </If>
                <If when={page() === "voice"}>
                  <Each of={[String(state().voice?.changedMs ?? "")]} key={(value) => value}>
                    {() => (
                      <VoiceSettings
                        held={state().voice}
                        available={state().connected}
                        command={state().voiceCommand}
                        onSave={(value) => props.client.setVoice(value)}
                        onCheck={() => props.client.checkVoiceCommand()}
                      />
                    )}
                  </Each>
                </If>
                <If when={page() === "project" && project()}>
                  <Each
                    of={[{ network: state().networkId, node: state().nodeId, path: project()! }]}
                    key={(place) => JSON.stringify(place)}
                  >
                    {(place) => (
                      <ProjectDetails
                        onManageProviders={() => showPage("providers")}
                        client={props.client}
                        state={state()}
                        path={place().path}
                        unarchivingIds={homeUnarchiving()}
                        restoreFailures={visibleHomeRestoreFailures()}
                        retryingRestoreIds={homeRetryingRestoreIds()}
                        onUnarchive={unarchiveHomePast}
                        onRetryRestore={state().connected ? retryHomeRestore : undefined}
                        onDismissRestoreFailure={(failure) =>
                          homeRestoreFailures.set(
                            removeRestoreFailure(homeRestoreFailures(), failure),
                          )
                        }
                        onSession={openSession}
                        onStart={startDraft}
                        onDefaults={() => {
                          const path = project();
                          showPage("defaults", path);
                        }}
                      />
                    )}
                  </Each>
                </If>
                <If when={page() === "sharing"}>
                  <Sharing
                    client={props.client}
                    state={state()}
                    onSession={openSession}
                    view={sharingView()}
                    onViewChange={sharingView.set}
                  />
                </If>
                <If when={page() === "own-configuration"}>
                  <OwnConfigurations
                    bridges={
                      <BridgeAccounts client={props.client.bridges} connected={state().connected} />
                    }
                    nodeName={state().nodeName}
                    agents={state().agents}
                    states={
                      new Map(
                        [...state().ownCommands].map(([id, command]) => [
                          id,
                          {
                            pending: command.phase === "pending",
                            uncertain: command.phase === "uncertain",
                            error: command.error,
                          },
                        ]),
                      )
                    }
                    onChange={
                      state().connected
                        ? (agent, off) => {
                            void props.client.setOwnConfiguration(agent, off).catch(() => {});
                          }
                        : undefined
                    }
                    onCheck={
                      state().connected
                        ? (agent) => {
                            void props.client
                              .checkOwnConfiguration(agent)
                              .catch((cause) => error.set(String(cause)));
                          }
                        : undefined
                    }
                  />
                </If>
                <If when={page() === "provider-console" && providerAdminUI()?.available}>
                  <ProviderConsolePage
                    pluginId={providerAdminUI()?.pluginId ?? ""}
                    canOpen={providerAdminUI()?.canOpen ?? false}
                    onOpen={async () => (await props.client.providerAdminUI()).url}
                  />
                </If>
                <If when={page() === "providers"}>
                  <If when={providerId()}>
                    <Each
                      of={
                        providerId()
                          ? [
                              {
                                id: providerId()!,
                                revision:
                                  state().providers.find((p) => p.id === providerId())?.updatedMs ??
                                  0n,
                              },
                            ]
                          : []
                      }
                      key={(entry) => `${entry.id}:${entry.revision}`}
                    >
                      {(id) => (
                        <ProviderEditor
                          id={id().id}
                          kind={
                            providerAgent()
                              ? ProviderKind.AGENT_ACCOUNT
                              : providerPreset() === "claude"
                                ? ProviderKind.ACCOUNT
                                : ProviderKind.ENDPOINT
                          }
                          agent={providerAgent()}
                          onSignIn={(id) => props.client.signInProvider(id)}
                          catalogId={
                            !providerAgent() &&
                            providerPreset() &&
                            !["endpoint", "claude"].includes(providerPreset()!)
                              ? providerPreset()
                              : undefined
                          }
                          provider={state().providers.find((p) => p.id === id().id)}
                          agents={state().agents}
                          limits={state().limits}
                          nodeName={state().nodeName}
                          available={state().connected}
                          commands={state().providerCommands}
                          commandActions={state().providerCommandActions}
                          onCheckCommand={(id, op) => props.client.checkProviderCommand(id, op)}
                          onDismissCommand={(id, op) => props.client.abandonProviderCommand(id, op)}
                          onSave={(input) => props.client.saveProvider(input)}
                          onDelete={async (id, expected) => {
                            await props.client.deleteProvider(id, expected);
                            providerId.set(undefined);
                            showPage("own-configuration");
                          }}
                          onListModels={(ask) => props.client.providerModels(ask)}
                          onCatalog={(dialects) => props.client.providerCatalog(dialects)}
                          onResolve={(target, dialects) =>
                            props.client.resolveProvider(target, dialects)
                          }
                        />
                      )}
                    </Each>
                  </If>
                </If>
                <If when={page() === "plugins"}>
                  <Plugins
                    client={props.client}
                    state={state()}
                    selectedMachine={pluginSelection()?.nodeId}
                    selectedPlugin={pluginSelection()?.plugin}
                    selectedSession={pluginSelection()?.session}
                    onSelect={(nodeId, plugin, session) => {
                      pluginPage.set({ networkId: state().networkId, nodeId, plugin, session });
                      remember();
                    }}
                    onOpenUpdates={() => showNetwork("updates")}
                    onOpenProviders={() => showPage("providers")}
                    onOpenOwnConfig={() => showPage("own-configuration")}
                    onOpenChildDefaults={() => showPage("defaults")}
                    onOpenJoining={() => showNetwork("joining")}
                    onOpenMachine={() => showPage("machine")}
                  />
                </If>
                <If when={page() === "archive"}>
                  <ArchiveView
                    client={props.client}
                    state={state()}
                    unarchivingIds={homeUnarchiving()}
                    restoreFailures={visibleHomeRestoreFailures()}
                    retryingRestoreIds={homeRetryingRestoreIds()}
                    onUnarchive={unarchiveHomePast}
                    onRetryRestore={state().connected ? retryHomeRestore : undefined}
                    onDismissRestoreFailure={(failure) =>
                      homeRestoreFailures.set(removeRestoreFailure(homeRestoreFailures(), failure))
                    }
                    onList={bar.present() && listOver() ? () => listSheet.set(true) : undefined}
                    onNode={(id) => {
                      void toNode(id, readerMoved());
                    }}
                    onSession={openSession}
                    onProject={(path) => showPage("project", path)}
                  />
                </If>
                <If when={page() === "settings"}>
                  <SettingsPage
                    onList={bar.present() && listOver() ? () => listSheet.set(true) : undefined}
                    language={languagePreference()}
                    onLanguageChange={(language) =>
                      void updatePreferences({ language }).catch((cause) =>
                        error.set(String(cause)),
                      )
                    }
                    pictureQuality={pictureQuality()}
                    onPictureQualityChange={(pictureQuality) =>
                      void updatePreferences({ pictureQuality }).catch((cause) =>
                        error.set(String(cause)),
                      )
                    }
                    theme={themePreference()}
                    noticesTrouble={trouble()}
                    enterSends={platform.idiom === "phone" ? undefined : enterSends()}
                    followUp={followUpBehavior()}
                    defaultPermission={defaultPermissionPreference()}
                    preferencesError={
                      preferencesStatus() === "error"
                        ? preferencesError()
                          ? `${t("defaultPermission.loadFailed")} (${preferencesError()})`
                          : t("defaultPermission.loadFailed")
                        : undefined
                    }
                    onReloadPreferences={() => void reloadPreferences()}
                    onThemeChange={(theme) => {
                      void updatePreferences({ theme }).catch((cause) => error.set(String(cause)));
                    }}
                    onEnterSendsChange={(enterSends) => {
                      void updatePreferences({ enterSends }).catch((cause) =>
                        error.set(String(cause)),
                      );
                    }}
                    onFollowUpChange={(followUp) => {
                      void updatePreferences({ followUp }).catch((cause) =>
                        error.set(String(cause)),
                      );
                    }}
                    onDefaultPermissionChange={(defaultPermission) => {
                      void updatePreferences({ defaultPermission }).catch((cause) =>
                        error.set(String(cause)),
                      );
                    }}
                  />
                  <View class="px-4">
                    <If when={!props.network?.owned() && !props.networkPicker}>
                      <ForgetPairing
                        testID="forget-pairing"
                        version={state().pairingVersion}
                        onForget={(version) => {
                          void props.client
                            .forget(version)
                            .catch((cause) => error.set(String(cause)));
                        }}
                      />
                    </If>
                  </View>
                </If>
                <If when={page() === "search"}>
                  <MessageSearch
                    client={props.client}
                    state={state()}
                    text={searchText()}
                    onText={(text) => {
                      searchText.set(text);
                      history.replace({
                        page: "search",
                        networkId: props.client.snapshot.networkId,
                        nodeId: props.client.snapshot.nodeId,
                        search: text,
                      });
                    }}
                    onOpen={(node, target) =>
                      void onNode(node, async (wanted) => {
                        const id =
                          "session" in target
                            ? target.session
                            : await props.client.projectSettings.openPast(target.past);
                        if (wanted()) openSession(id);
                      })
                    }
                  />
                </If>
                <If when={page() === "usage"}>
                  <UsagePage
                    sources={usageSources()}
                    now={usageNow()}
                    prices={state().prices}
                    agents={state().agents}
                    providers={state().providers}
                    limits={state().connected ? state().limits : undefined}
                    nodeName={state().nodeName}
                    status={state().hoursStatus}
                    syncing={state().hoursSyncing}
                    error={!state().connected && state().hours ? "" : state().hoursError}
                    failedCount={state().hoursFailed}
                    onRetry={() => props.client.retryUsage()}
                    onPriceSourceChange={(source) => props.client.setPriceSource(source)}
                  />
                </If>
                <If when={page() === "devices"}>
                  <DevicesPage
                    devices={state().devices}
                    commands={state().deviceCommands}
                    commandActions={state().deviceCommandActions}
                    onCheckCommand={
                      state().connected
                        ? (key, op) => props.client.checkDeviceCommand(key, op)
                        : undefined
                    }
                    onStopRevoke={(key) => props.client.stopRevoke(key)}
                    onDismissCommand={(key, op) => props.client.abandonDeviceCommand(key, op)}
                    ownKey={state().ownKey}
                    now={Date.now()}
                    manages={() => state().connected}
                    onRename={
                      state().connected
                        ? (key, name) => props.client.renameDevice(key, name)
                        : undefined
                    }
                    onRevoke={
                      state().connected ? (key) => props.client.revokeDevice(key) : undefined
                    }
                    onKeep={state().connected ? (key) => props.client.keepDevice(key) : undefined}
                  />
                </If>
                <If when={page() === "defaults"}>
                  <View class="px-4">
                    <WorkspaceChoice
                      title="Defaults for"
                      value={project() ?? ""}
                      items={[
                        { value: "", label: "Network" },
                        ...state()
                          .projects.filter((p) => !p.hidden)
                          .map((p) => ({ value: p.path, label: p.path })),
                      ]}
                      onValueChange={(path) => setProject(path || undefined)}
                    />
                  </View>
                  <Each of={[project() ?? ""]} key={(path) => path}>
                    {() => (
                      <ChildDefaultsPage
                        held={
                          project()
                            ? state().projectDefaults.get(project()!)
                            : state().childDefaults
                        }
                        network={state().childDefaults}
                        project={!!project()}
                        agents={state().agents}
                        providers={state().providers}
                        onChange={(next) => props.client.saveDefaults(next, project())}
                      />
                    )}
                  </Each>
                </If>
              </If>
            </AgentAppPanels>
          </AgentApp>
        </FoldProvider>
      </TranscriptPreviewProviders>
    </If>
  );
}

// QuietLink is a first-page way in that most people do not need: small,
// muted text that brightens under the pointer.
function QuietLink(props: {
  label: string;
  testID?: string;
  disabled?: boolean;
  onPress?: () => void;
}) {
  return (
    <BaseButton
      testID={props.testID}
      accessibilityLabel={props.label}
      class="group rounded-md px-1 py-1 disabled:opacity-50 cursor-pointer disabled:cursor-default"
      disabled={props.disabled}
      onPress={props.onPress}
    >
      <Text size="sm" tone="muted" class="group-hover:text-foreground">
        {props.label}
      </Text>
    </BaseButton>
  );
}
