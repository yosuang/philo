import {
  computed,
  Keyboard,
  setColorScheme,
  signal,
  Storage,
  type Accessor,
  type InputRef,
  type ListRef,
  type Signal,
} from "nsh";
import process from "process";
import * as client from "./client";
import type { SocketConnector, WsHandle } from "./client";
import {
  agentMatchesQuery,
  agentShape,
  applyStreamDeltaToMessage,
  buildThreadEntries,
  coveredByHighWater,
  envelopeIntoFrame,
  eventInsideSnapshot,
  formatErrorText,
  isApprovalNewerThan,
  isHealthOk,
  isStreamingMessage,
  normalizeBase,
  replaceTranscript,
  serverConnectionBadge,
  serverHostLabel,
  sessionActivities,
  slugifyIdentifier,
  sortMessages,
  threadEntryKey,
  transcriptSummary,
  tryNormalizeBase,
  wsFrameCursor,
  wsFrameSessionId,
} from "./protocol";
import {
  DEFAULT_SERVER,
  DIALECT_OPENAI_RESPONSES,
  ROLE_BRAIN_PRIMARY,
  type Agent,
  type AgentWriteRequest,
  type AppearanceChoice,
  type Approval,
  type ConnectionBadge,
  type CreateModelEndpointRequest,
  type CreateTimerRequest,
  type DiscoveredModel,
  type EventsReplay,
  type HandTask,
  type HandsCatalog,
  type Health,
  type MemoryFile,
  type Message,
  type ModelEndpoint,
  type RoleBinding,
  type Route,
  type ScoredMemoryChunk,
  type Session,
  type SessionSnapshot,
  type SettingsTab,
  type ThreadEntry,
  type Timer,
  type ToolActivitySummary,
  type WsFrame,
} from "./types";

export const SERVER_STORAGE_KEY = "serverUrl";
export const APPEARANCE_STORAGE_KEY = "appearance";

const SUBSCRIBE_ACK_BUDGET_MS = 5000;
const SUBSCRIBE_ACK_SLICE_MS = 10;
const READ_RETRY_BASE_MS = 1000;
const READ_RETRY_CAP_MS = 20000;

export const LABEL_CONNECTING = "Events: connecting";
export const LABEL_CATCHING_UP = "Events: catching up";
export const LABEL_FAILED = "Events: subscribe failed";
export const LABEL_CONNECTED = "Events: connected";
export const LABEL_RECOVERED = "Events: recovered";
export const LABEL_DISCONNECTED = "Events: disconnected";

export function readRetryDelayMs(retry: number): number {
  const shift = Math.min(Math.max(retry, 0), 16);
  return Math.min(READ_RETRY_BASE_MS * 2 ** shift, READ_RETRY_CAP_MS);
}

function reportSynced(readStartedSubscribed: boolean, readOk: boolean): boolean {
  return readStartedSubscribed && readOk;
}

function extraReadAfterUnready(subscribedBefore: boolean, subscribedAfter: boolean): boolean {
  return !subscribedBefore && subscribedAfter;
}

let nonceSeq = 0;
function newSubmitNonce(): string {
  nonceSeq += 1;
  let rand = "";
  try {
    rand = crypto.randomUUID().replace(/-/g, "").slice(0, 16);
  } catch {
    rand = Math.floor(Math.random() * 0xffffffff)
      .toString(16)
      .padStart(8, "0");
  }
  return `${Date.now().toString(16)}-${nonceSeq.toString(16)}-${rand}`;
}

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => {
    setTimeout(resolve, ms);
  });
}

function createAsyncMutex(): <T>(fn: () => Promise<T>) => Promise<T> {
  let chain = Promise.resolve();
  return <T>(fn: () => Promise<T>): Promise<T> => {
    const next = chain.then(fn, fn);
    chain = next.then(
      () => undefined,
      () => undefined,
    );
    return next;
  };
}

interface LiveGate {
  buffering: boolean;
  connGeneration: number;
  wsGeneration: number;
  pending: WsFrame[];
}

export interface ReplayStep {
  sawExpired: boolean;
  next: number | null;
  appliedCount: number;
}

export interface StoreOptions {
  connector?: SocketConnector;
  persistStorage?: boolean;
  useEnvironment?: boolean;
  enableInterval?: boolean;
}

export interface Store {
  readonly serverUrl: Signal<string>;
  readonly authToken: Signal<string>;
  readonly serverDraft: Signal<string>;
  readonly tokenDraft: Signal<string>;
  readonly health: Signal<Health | null>;
  readonly serverError: Signal<string | null>;
  readonly actionError: Signal<string | null>;
  readonly statusNotice: Signal<string | null>;
  readonly hands: Signal<HandsCatalog>;
  readonly endpoints: Signal<ModelEndpoint[]>;
  readonly discoveredModels: Signal<Record<string, DiscoveredModel[]>>;
  readonly roleBindings: Signal<RoleBinding[]>;
  readonly agents: Signal<Agent[]>;
  readonly previews: Signal<Record<string, string>>;
  readonly selectedAgent: Signal<string | null>;
  readonly selectedSession: Signal<string | null>;
  readonly currentSession: Signal<Session | null>;
  readonly messages: Signal<Message[]>;
  readonly approvals: Signal<Approval[]>;
  readonly threadEntries: Accessor<ThreadEntry[]>;
  readonly handTasks: Signal<HandTask[]>;
  readonly timers: Signal<Timer[]>;
  readonly memories: Signal<MemoryFile[]>;
  readonly memoryHits: Signal<ScoredMemoryChunk[]>;
  readonly route: Signal<Route>;
  readonly settingsTab: Signal<SettingsTab>;
  readonly endpointEditorOpen: Signal<boolean>;
  readonly endpointEditingId: Signal<string | null>;
  readonly discoveringEndpoint: Signal<string | null>;
  readonly savingEndpoint: Signal<boolean>;
  readonly sidebarCollapsed: Signal<boolean>;
  readonly searchOpen: Signal<boolean>;
  readonly searchQuery: Signal<string>;
  readonly detailsOpen: Signal<boolean>;
  readonly memoryTab: Signal<boolean>;
  readonly expandedItems: Signal<Set<string>>;
  readonly awayFromBottom: Signal<boolean>;
  readonly appearance: Signal<AppearanceChoice>;
  readonly draft: Signal<string>;
  readonly sending: Signal<boolean>;
  readonly socketLabel: Signal<string>;
  readonly rebuiltFromSnapshot: Signal<boolean>;
  readonly editingAgent: Signal<string | null>;
  readonly formName: Signal<string>;
  readonly formInstructions: Signal<string>;
  readonly formModel: Signal<string>;
  readonly formSandboxDriver: Signal<string>;
  readonly formCodingDriver: Signal<string>;
  readonly epId: Signal<string>;
  readonly epLabel: Signal<string>;
  readonly epDialect: Signal<string>;
  readonly epBaseUrl: Signal<string>;
  readonly epApiKey: Signal<string>;
  readonly epSessionHeader: Signal<string>;
  readonly epAllowHttp: Signal<boolean>;
  readonly bindingEndpointId: Signal<string>;
  readonly bindingModelId: Signal<string>;
  readonly timerName: Signal<string>;
  readonly timerSchedule: Signal<string>;
  readonly timerPrompt: Signal<string>;
  readonly memoryQuery: Signal<string>;
  readonly memoryPath: Signal<string>;
  readonly memoryLayer: Signal<string>;
  readonly memoryContent: Signal<string>;
  readonly connectionGeneration: Signal<number>;
  readonly wsGeneration: Signal<number>;
  readonly openGeneration: Signal<number>;
  readonly businessHighWater: Signal<number>;

  setTranscriptRef(ref: ListRef | null): void;
  setSearchFieldRef(ref: InputRef | null): void;
  setNameFieldRef(ref: InputRef | null): void;
  setComposerRef(ref: InputRef | null): void;

  boot(): Promise<void>;
  dispose(): void;
  startBackgroundTasks(): void;
  supervise(): void;

  isConnected(): boolean;
  connectionBadge(): ConnectionBadge;
  hostLabel(): string;
  bannerText(): string | null;
  dismissBanner(): void;

  setAppearance(choice: AppearanceChoice): void;
  toggleSidebar(): void;
  toggleDetails(): void;
  closeDetails(): void;
  showMemoryTab(memory: boolean): void;
  toggleExpanded(key: string): void;
  isExpanded(key: string): boolean;
  revealSearch(): void;
  takeSearchFocus(): boolean;
  openSearch(): void;
  dismissTop(): void;
  focusComposer(): void;
  showNewest(animated: boolean): void;
  jumpBottom(): void;
  noteScroll(offsetY: number, contentHeight: number, viewportHeight: number): void;

  openSettings(): void;
  openSettingsTab(tab: SettingsTab): void;
  openNewEndpoint(): void;
  openEditEndpoint(ep: ModelEndpoint): void;
  closeEndpointEditor(): void;
  openChat(): void;

  switchConnection(rawUrl: string, rawToken: string): number;
  saveConnection(): void;
  disconnectAndClearToken(): void;
  disconnectEvents(): void;
  reconnectEvents(): void;

  refreshAll(): void;
  refreshAllAsync(): Promise<void>;
  refreshAdminAsync(): Promise<void>;
  refreshStatus(): void;
  acceptHealthReply(connGen: number, result: { ok: true; value: Health } | { ok: false; error: string }): boolean;
  acceptAgentsReply(connGen: number, result: { ok: true; value: Agent[] } | { ok: false; error: string }): boolean;

  visibleAgents(): Agent[];
  activeAgent(): Agent | null;
  activeAgentName(): string;
  activeAgentShape(): number;
  primaryBinding(): RoleBinding | null;
  preview(agentId: string): string;
  streaming(): boolean;
  threadCount(): number;
  threadKeys(): string[];
  threadEntryAt(index: number): ThreadEntry | undefined;
  showsSuggestions(): boolean;
  fillComposer(prompt: string): void;
  activities(): ToolActivitySummary[];

  selectAgent(id: string): void;
  openAgentAsync(id: string): Promise<void>;
  openNewAgent(): void;
  openEditAgent(): void;
  saveAgent(): void;
  saveAgentAsync(): Promise<void>;

  send(): void;
  sendTextAsync(content: string): Promise<void>;
  cancelReply(): void;
  decideApproval(approvalId: string, decision: string): void;
  decideApprovalAsync(approvalId: string, decision: string): Promise<void>;

  existingEndpointSecretId(endpointId: string): string;
  saveModelEndpoint(): void;
  saveModelEndpointAsync(): Promise<void>;
  removeModelEndpoint(endpointId: string): void;
  discoverEndpointModels(endpointId: string): void;
  bindPrimaryRole(endpointId: string, modelId: string): void;
  savePrimaryBinding(): void;

  addTimer(): void;
  removeTimer(timerId: string): void;
  saveMemoryFile(): void;
  runMemorySearch(): void;

  loadTranscript(sessionId: string): Promise<void>;
  installReplay(replay: EventsReplay, after: number, sawExpired: boolean): ReplayStep;
  installSnapshot(snap: SessionSnapshot): void;
  acceptWsFrame(connGen: number, wsGen: number, frame: WsFrame): boolean;
  upsertMessage(message: Message): void;
  submitKey(sessionId: string, content: string): string;
  clearSubmit(sessionId: string, content: string): void;
}

function parseAppearance(raw: string | null | undefined): AppearanceChoice {
  if (raw === "light" || raw === "dark") return raw;
  return "system";
}

function errMsg(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

export function createStore(
  initialUrl = DEFAULT_SERVER,
  initialToken = "",
  options: StoreOptions = {},
): Store {
  const persist = options.persistStorage ?? true;
  const connector = options.connector;
  const normalized = tryNormalizeBase(initialUrl) ?? DEFAULT_SERVER;
  const cleanToken = initialToken.trim();

  const serverUrl = signal(normalized);
  const authToken = signal(cleanToken);
  const serverDraft = signal(normalized);
  const tokenDraft = signal(cleanToken);
  const health = signal<Health | null>(null);
  const serverError = signal<string | null>(null);
  const actionError = signal<string | null>(null);
  const statusNotice = signal<string | null>(null);
  const hands = signal<HandsCatalog>({
    sandboxDrivers: ["none"],
    codingDrivers: ["disabled"],
  });
  const endpoints = signal<ModelEndpoint[]>([]);
  const discoveredModels = signal<Record<string, DiscoveredModel[]>>({});
  const roleBindings = signal<RoleBinding[]>([]);
  const agents = signal<Agent[]>([]);
  const previews = signal<Record<string, string>>({});
  const selectedAgent = signal<string | null>(null);
  const selectedSession = signal<string | null>(null);
  const currentSession = signal<Session | null>(null);
  const messages = signal<Message[]>([]);
  const approvals = signal<Approval[]>([]);
  const threadEntries = computed<ThreadEntry[]>(() =>
    buildThreadEntries(messages(), approvals()).reverse(),
  );
  const handTasks = signal<HandTask[]>([]);
  const timers = signal<Timer[]>([]);
  const memories = signal<MemoryFile[]>([]);
  const memoryHits = signal<ScoredMemoryChunk[]>([]);
  const route = signal<Route>("chat");
  const settingsTab = signal<SettingsTab>("general");
  const endpointEditorOpen = signal(false);
  const endpointEditingId = signal<string | null>(null);
  const discoveringEndpoint = signal<string | null>(null);
  const savingEndpoint = signal(false);
  const sidebarCollapsed = signal(false);
  const searchOpen = signal(false);
  const searchQuery = signal("");
  const detailsOpen = signal(false);
  const memoryTab = signal(false);
  const expandedItems = signal<Set<string>>(new Set());
  const awayFromBottom = signal(false);
  const appearance = signal<AppearanceChoice>("system");
  const draft = signal("");
  const sending = signal(false);
  const socketLabel = signal(LABEL_CONNECTING);
  const rebuiltFromSnapshot = signal(false);
  const editingAgent = signal<string | null>(null);
  const formName = signal("");
  const formInstructions = signal("");
  const formModel = signal("");
  const formSandboxDriver = signal("none");
  const formCodingDriver = signal("disabled");
  const epId = signal("");
  const epLabel = signal("");
  const epDialect = signal<string>(DIALECT_OPENAI_RESPONSES);
  const epBaseUrl = signal("");
  const epApiKey = signal("");
  const epSessionHeader = signal("");
  const epAllowHttp = signal(false);
  const bindingEndpointId = signal("");
  const bindingModelId = signal("");
  const timerName = signal("");
  const timerSchedule = signal("60");
  const timerPrompt = signal("");
  const memoryQuery = signal("");
  const memoryPath = signal("/memories/notes.md");
  const memoryLayer = signal("semantic");
  const memoryContent = signal("");
  const connectionGeneration = signal(1);
  const wsGeneration = signal(1);
  const openGeneration = signal(1);
  const businessHighWater = signal(0);

  const socketHeld = signal(false);
  const liveSubscribed = signal("");
  const readUnsubscribed = signal(false);
  const subscribeFailed = signal(false);
  const retryTicket = signal(0);
  const readAttempt = signal(0);
  const submitSerial = signal(0);

  let disposed = false;
  let supervising = false;
  let searchFocusPending = false;
  let healthIntervalId: number | undefined;
  let wsHandle: WsHandle | null = null;
  let wakeResolvers: (() => void)[] = [];
  let pendingSubmit: [string, string, string] | null = null;
  let transcriptRef: ListRef | null = null;
  let searchFieldRef: InputRef | null = null;
  let nameFieldRef: InputRef | null = null;
  let composerRef: InputRef | null = null;

  const resumeLock = createAsyncMutex();
  const catchupLock = createAsyncMutex();
  const liveGate: LiveGate = {
    buffering: false,
    connGeneration: 1,
    wsGeneration: 1,
    pending: [],
  };

  function sameConnection(connGen: number): boolean {
    return !disposed && connectionGeneration() === connGen;
  }

  function sameSession(sessionId: string): boolean {
    return selectedSession() === sessionId;
  }

  function stillOpening(connGen: number, agentId: string, openGen: number): boolean {
    return sameConnection(connGen) && selectedAgent() === agentId && openGeneration() === openGen;
  }

  function stillLive(connGen: number, wsGen: number): boolean {
    return sameConnection(connGen) && wsGeneration() === wsGen && !socketHeld();
  }

  function wakeSupervisor(): void {
    const waiting = wakeResolvers;
    wakeResolvers = [];
    for (const resolve of waiting) resolve();
  }

  function waitForSupervisorWake(): Promise<void> {
    return new Promise((resolve) => {
      wakeResolvers.push(resolve);
    });
  }

  function closeActiveSocket(): void {
    const active = wsHandle;
    wsHandle = null;
    if (active) active.close();
  }

  function subscribeSocket(sessionId: string): void {
    wsHandle?.subscribe(sessionId);
  }

  function beginLiveBuffer(): void {
    const connGen = connectionGeneration();
    const wsGen = wsGeneration();
    if (liveGate.connGeneration !== connGen || liveGate.wsGeneration !== wsGen) {
      liveGate.pending = [];
    }
    liveGate.connGeneration = connGen;
    liveGate.wsGeneration = wsGen;
    liveGate.buffering = true;
  }

  function discardLiveBuffer(): void {
    liveGate.pending = [];
    liveGate.buffering = false;
  }

  function cancelReadRetry(): void {
    retryTicket.update((t) => t + 1);
    readAttempt.set(0);
  }

  function rememberPreview(): void {
    const agentId = selectedAgent();
    if (!agentId) return;
    const summary = transcriptSummary(messages());
    previews.update((prev) => ({ ...prev, [agentId]: summary }));
  }

  function clearSessionState(): void {
    selectedSession.set(null);
    currentSession.set(null);
    messages.set([]);
    approvals.set([]);
    handTasks.set([]);
    timers.set([]);
    memories.set([]);
    memoryHits.set([]);
    businessHighWater.set(0);
    rebuiltFromSnapshot.set(false);
    awayFromBottom.set(false);
  }

  function clearConnectionData(): void {
    health.set(null);
    agents.set([]);
    previews.set({});
    endpoints.set([]);
    discoveredModels.set({});
    roleBindings.set([]);
    selectedAgent.set(null);
    clearSessionState();
    sending.set(false);
    savingEndpoint.set(false);
    discoveringEndpoint.set(null);
    endpointEditorOpen.set(false);
    endpointEditingId.set(null);
  }

  function installHands(catalog: HandsCatalog): void {
    const sandbox = catalog.sandboxDrivers.length > 0 ? catalog.sandboxDrivers : ["none"];
    const coding = catalog.codingDrivers.length > 0 ? catalog.codingDrivers : ["disabled"];
    if (!sandbox.includes(formSandboxDriver())) {
      formSandboxDriver.set(sandbox[0]);
    }
    if (!coding.includes(formCodingDriver())) {
      formCodingDriver.set(coding[0]);
    }
    hands.set({ sandboxDrivers: sandbox, codingDrivers: coding });
  }

  function upsertAgent(agent: Agent): void {
    agents.update((list) => {
      const idx = list.findIndex((item) => item.id === agent.id);
      if (idx >= 0) {
        const next = [...list];
        next[idx] = agent;
        return next;
      }
      return [...list, agent];
    });
  }

  function upsertMessage(message: Message): void {
    if (message.sessionId && !sameSession(message.sessionId)) return;
    messages.update((list) => {
      const next = [...list];
      const idx = next.findIndex((item) => item.id === message.id);
      if (idx >= 0) next[idx] = message;
      else next.push(message);
      return sortMessages(next);
    });
    rememberPreview();
  }

  function applyStreamDelta(
    sessionId: string,
    messageId: string,
    textDelta: string,
    thinkingDelta: string,
    toolCallId: string,
    toolArgsDelta: string,
  ): void {
    if (!sameSession(sessionId)) return;
    messages.update((list) => {
      const next = [...list];
      const idx = next.findIndex((msg) => msg.id === messageId);
      if (idx >= 0) {
        next[idx] = applyStreamDeltaToMessage(
          next[idx],
          textDelta,
          thinkingDelta,
          toolCallId,
          toolArgsDelta,
        );
      } else {
        const created: Message = {
          id: messageId,
          sessionId,
          ownerId: "",
          turnId: "",
          seq: 0,
          role: "assistant",
          status: "streaming",
          parts: [],
          upstreamModel: "",
          error: null,
          metadata: {},
          createdAt: "",
          updatedAt: "",
        };
        next.push(
          applyStreamDeltaToMessage(created, textDelta, thinkingDelta, toolCallId, toolArgsDelta),
        );
      }
      return sortMessages(next);
    });
    rememberPreview();
  }

  function upsertApproval(approval: Approval): void {
    if (approval.sessionId && !sameSession(approval.sessionId)) return;
    approvals.update((list) => {
      const idx = list.findIndex((item) => item.id === approval.id);
      if (idx >= 0) {
        if (!isApprovalNewerThan(approval, list[idx])) return list;
        const next = [...list];
        next[idx] = approval;
        return next;
      }
      return [...list, approval];
    });
  }

  function mergeApprovals(cards: readonly Approval[]): void {
    for (const card of cards) upsertApproval(card);
  }

  function upsertHandTask(task: HandTask): void {
    if (task.sessionId && !sameSession(task.sessionId)) return;
    handTasks.update((list) => {
      const idx = list.findIndex((item) => item.id === task.id);
      if (idx >= 0) {
        const next = [...list];
        next[idx] = task;
        return next;
      }
      return [...list, task];
    });
  }

  async function refreshAgentMemories(connGen: number, agentId: string): Promise<void> {
    if (!sameConnection(connGen)) return;
    try {
      const files = await client.listMemories(serverUrl(), authToken(), agentId);
      if (sameConnection(connGen) && selectedAgent() === agentId) {
        memories.set(files);
      }
    } catch {
      // Non-fatal auxiliary refresh.
    }
  }

  async function refreshSessionAux(connGen: number, sessionId: string): Promise<void> {
    if (!sameConnection(connGen) || !sameSession(sessionId)) return;
    const url = serverUrl();
    const token = authToken();
    try {
      const sess = await client.getSession(url, token, sessionId);
      if (sameConnection(connGen) && sameSession(sessionId)) {
        currentSession.set(sess);
      }
    } catch {
      // ignore
    }
    try {
      const list = await client.listTimers(url, token, sessionId);
      if (sameConnection(connGen) && sameSession(sessionId)) {
        timers.set(list);
      }
    } catch {
      // ignore
    }
    const agentId = selectedAgent();
    if (agentId) {
      await refreshAgentMemories(connGen, agentId);
    }
  }

  function applyFrame(frame: WsFrame, fromReplay: boolean): void {
    const frameSession = wsFrameSessionId(frame);
    if (frameSession && !sameSession(frameSession)) return;
    const cursor = wsFrameCursor(frame);
    if (cursor !== null && eventInsideSnapshot(cursor, businessHighWater())) return;

    let triggerGapCatchup: string | null = null;
    let refreshAuxSession: string | null = null;
    if (!fromReplay && cursor !== null) {
      const high = businessHighWater();
      if (cursor === high + 1) {
        businessHighWater.set(cursor);
      } else if (cursor > high + 1) {
        triggerGapCatchup = selectedSession();
      }
    }

    switch (frame.kind) {
      case "subscribed":
      case "unknown":
        break;
      case "message.delta":
        applyStreamDelta(
          frame.sessionId,
          frame.messageId,
          frame.textDelta,
          frame.thinkingDelta,
          frame.toolCallId,
          frame.toolArgsDelta,
        );
        break;
      case "message": {
        const isTool = frame.message.role === "tool";
        const errText = frame.eventType === "message.error" ? formatErrorText(frame.message.error) : "";
        upsertMessage(frame.message);
        if (errText) actionError.set(errText);
        if (isTool && !fromReplay) refreshAuxSession = frame.sessionId;
        break;
      }
      case "approval":
        upsertApproval(frame.approval);
        break;
      case "hand_task":
        upsertHandTask(frame.handTask);
        break;
      case "error": {
        const text = formatErrorText(frame.error);
        if (text) actionError.set(text);
        break;
      }
    }

    if (triggerGapCatchup && !liveGate.buffering) {
      void loadTranscript(triggerGapCatchup);
    } else if (refreshAuxSession) {
      const connGen = connectionGeneration();
      void refreshSessionAux(connGen, refreshAuxSession);
    }
  }

  function finishLiveBuffer(): void {
    const connGen = connectionGeneration();
    const wsGen = wsGeneration();
    while (true) {
      if (liveGate.connGeneration !== connGen || liveGate.wsGeneration !== wsGen) {
        liveGate.pending = [];
        liveGate.buffering = false;
        return;
      }
      const batch = liveGate.pending;
      liveGate.pending = [];
      if (batch.length === 0) {
        liveGate.buffering = false;
        return;
      }
      if (!sameConnection(connGen) || wsGeneration() !== wsGen) {
        discardLiveBuffer();
        return;
      }
      const open = selectedSession();
      for (const frame of batch) {
        const sid = wsFrameSessionId(frame);
        if (sid && open !== sid) continue;
        if (coveredByHighWater(frame, businessHighWater())) continue;
        applyFrame(frame, false);
      }
    }
  }

  function installSnapshot(snap: SessionSnapshot): void {
    const installed = replaceTranscript(snap.messages);
    if (snap.session.id) currentSession.set(snap.session);
    messages.set(installed);
    approvals.set(snap.approvals);
    handTasks.set(snap.handTasks);
    timers.set(snap.timers);
    businessHighWater.set(snap.highWater);
    rememberPreview();
  }

  function installReplay(replay: EventsReplay, after: number, sawExpired: boolean): ReplayStep {
    if (replay.kind === "expired") {
      const high = replay.snapshot.highWater;
      const count = replay.snapshot.messages.length;
      installSnapshot(replay.snapshot);
      rebuiltFromSnapshot.set(true);
      return {
        sawExpired: true,
        next: high > after ? high : null,
        appliedCount: count,
      };
    }
    if (replay.events.length === 0) {
      if (replay.highWater > businessHighWater()) {
        businessHighWater.set(replay.highWater);
      }
      return { sawExpired, next: null, appliedCount: 0 };
    }
    if (!sawExpired) rebuiltFromSnapshot.set(false);
    let applied = 0;
    for (const envelope of replay.events) {
      try {
        applyFrame(envelopeIntoFrame(envelope), true);
        applied += 1;
      } catch {
        // Ignore individual malformed envelope.
      }
      if (envelope.cursor > businessHighWater()) {
        businessHighWater.set(envelope.cursor);
      }
    }
    if (replay.highWater > businessHighWater()) {
      businessHighWater.set(replay.highWater);
    }
    const nextCursor = businessHighWater();
    return {
      sawExpired,
      next: replay.events.length >= 500 && nextCursor > after ? nextCursor : null,
      appliedCount: applied,
    };
  }

  function markSynced(connGen: number, wsGen: number): void {
    if (!stillLive(connGen, wsGen)) return;
    readUnsubscribed.set(false);
    retryTicket.update((t) => t + 1);
    socketLabel.set(subscribeFailed() ? LABEL_RECOVERED : LABEL_CONNECTED);
  }

  function markSubscribeFailed(connGen: number, wsGen: number): void {
    if (!stillLive(connGen, wsGen)) return;
    subscribeFailed.set(true);
    socketLabel.set(LABEL_FAILED);
  }

  function spawnReadRetry(sessionId: string, connGen: number, wsGen: number, delayMs: number): void {
    retryTicket.update((t) => t + 1);
    const ticket = retryTicket();
    void (async () => {
      if (delayMs > 0) await sleep(delayMs);
      if (retryTicket() !== ticket || !stillLive(connGen, wsGen) || !sameSession(sessionId)) return;
      await loadTranscript(sessionId);
    })();
  }

  function scheduleReadRetry(sessionId: string, connGen: number, wsGen: number): void {
    const attempt = readAttempt();
    readAttempt.set(attempt + 1);
    spawnReadRetry(sessionId, connGen, wsGen, readRetryDelayMs(attempt));
  }

  async function catchUp(connGen: number, wsGen: number, sessionId: string): Promise<boolean> {
    const url = serverUrl();
    const token = authToken();
    if (!sameSession(sessionId) || !stillLive(connGen, wsGen)) return false;

    if (messages().length === 0 && businessHighWater() === 0) {
      try {
        const snap = await client.getSnapshot(url, token, sessionId);
        if (sameSession(sessionId) && stillLive(connGen, wsGen)) {
          installSnapshot(snap);
          return true;
        }
        return false;
      } catch {
        return false;
      }
    }

    let after = businessHighWater();
    let sawExpired = false;
    let readOk = false;
    let totalApplied = 0;
    for (let page = 0; page < 8; page++) {
      if (!sameSession(sessionId) || !stillLive(connGen, wsGen)) break;
      try {
        const replay = await client.listSessionEvents(url, token, sessionId, after);
        if (!sameSession(sessionId) || !stillLive(connGen, wsGen)) break;
        readOk = true;
        const step = installReplay(replay, after, sawExpired);
        sawExpired = step.sawExpired;
        totalApplied += step.appliedCount;
        if (step.next === null) break;
        after = step.next;
      } catch {
        readOk = false;
        break;
      }
    }
    if (totalApplied > 0 && !sawExpired) {
      await refreshSessionAux(connGen, sessionId);
    }
    rememberPreview();
    return readOk;
  }

  async function loadTranscript(sessionId: string): Promise<void> {
    return catchupLock(async () => {
      const connGen = connectionGeneration();
      const wsGen = wsGeneration();
      if (!sameSession(sessionId) || !sameConnection(connGen)) return;

      if (socketHeld()) {
        try {
          const snap = await client.getSnapshot(serverUrl(), authToken(), sessionId);
          if (sameConnection(connGen) && sameSession(sessionId)) {
            installSnapshot(snap);
          }
        } catch {
          // ignore while held
        }
        return;
      }

      beginLiveBuffer();
      if (liveSubscribed() !== sessionId && wsHandle !== null) {
        subscribeSocket(sessionId);
        const maxPolls = Math.floor(SUBSCRIBE_ACK_BUDGET_MS / SUBSCRIBE_ACK_SLICE_MS);
        for (let i = 0; i < maxPolls; i++) {
          if (liveSubscribed() === sessionId || !sameSession(sessionId) || !stillLive(connGen, wsGen)) {
            break;
          }
          await sleep(SUBSCRIBE_ACK_SLICE_MS);
        }
      }
      if (!sameSession(sessionId) || !stillLive(connGen, wsGen)) {
        discardLiveBuffer();
        return;
      }

      const startedSubscribed = liveSubscribed() === sessionId;
      readUnsubscribed.set(!startedSubscribed);
      let readOk = await catchUp(connGen, wsGen, sessionId);
      const ackDuring = extraReadAfterUnready(
        startedSubscribed,
        sameSession(sessionId) && stillLive(connGen, wsGen) && liveSubscribed() === sessionId,
      );
      if (ackDuring) {
        readUnsubscribed.set(false);
        readOk = await catchUp(connGen, wsGen, sessionId);
      }

      if (sameSession(sessionId) && stillLive(connGen, wsGen)) {
        finishLiveBuffer();
      } else {
        discardLiveBuffer();
        return;
      }
      if (!sameSession(sessionId) || !stillLive(connGen, wsGen)) return;

      if (reportSynced(startedSubscribed || ackDuring, readOk)) {
        readAttempt.set(0);
        markSynced(connGen, wsGen);
      } else if (!readOk) {
        markSubscribeFailed(connGen, wsGen);
        scheduleReadRetry(sessionId, connGen, wsGen);
      } else {
        markSubscribeFailed(connGen, wsGen);
        if (wsHandle !== null) {
          spawnReadRetry(sessionId, connGen, wsGen, 200);
        }
      }
    });
  }

  async function resumeBot(connGen: number, agentId: string, openGen: number): Promise<void> {
    return resumeLock(async () => {
      if (!stillOpening(connGen, agentId, openGen)) return;
      let session: Session;
      try {
        session = await client.openConversation(serverUrl(), authToken(), agentId);
      } catch (err) {
        if (stillOpening(connGen, agentId, openGen)) {
          actionError.set(errMsg(err));
        }
        return;
      }
      if (!stillOpening(connGen, agentId, openGen)) return;
      currentSession.set(session);
      selectedSession.set(session.id);
      beginLiveBuffer();
      subscribeSocket(session.id);
      await loadTranscript(session.id);
      await refreshAgentMemories(connGen, agentId);
    });
  }

  async function loadPreviews(connGen: number): Promise<void> {
    const list = agents();
    const url = serverUrl();
    const token = authToken();
    for (const agent of list) {
      if (!sameConnection(connGen)) return;
      if (selectedAgent() === agent.id && messages().length > 0) {
        rememberPreview();
        continue;
      }
      try {
        const session = await client.openConversation(url, token, agent.id);
        if (!sameConnection(connGen)) return;
        const snap = await client.getSnapshot(url, token, session.id);
        if (!sameConnection(connGen)) return;
        const summary = transcriptSummary(snap.messages);
        previews.update((prev) => ({ ...prev, [agent.id]: summary }));
      } catch {
        // Non-fatal preview prefetch.
      }
    }
  }

  function acceptHealthReply(
    connGen: number,
    result: { ok: true; value: Health } | { ok: false; error: string },
  ): boolean {
    if (!sameConnection(connGen)) return false;
    if (result.ok) {
      const ok = isHealthOk(result.value);
      health.set(result.value);
      serverError.set(ok ? null : "Server health reported unavailable.");
      return ok;
    }
    health.set(null);
    serverError.set(result.error);
    return false;
  }

  function acceptAgentsReply(
    connGen: number,
    result: { ok: true; value: Agent[] } | { ok: false; error: string },
  ): boolean {
    if (!sameConnection(connGen)) return false;
    if (result.ok) {
      const cur = selectedAgent();
      if (cur && !result.value.some((a) => a.id === cur)) {
        selectedAgent.set(null);
        clearSessionState();
      }
      agents.set(result.value);
      serverError.set(null);
      return true;
    }
    serverError.set(result.error);
    return false;
  }

  async function refreshAdminAsync(): Promise<void> {
    const connGen = connectionGeneration();
    const url = serverUrl();
    const token = authToken();
    try {
      const eps = await client.listModelEndpoints(url, token);
      if (sameConnection(connGen)) {
        if (!bindingEndpointId().trim() && eps.length > 0) {
          bindingEndpointId.set(eps[0].id);
        }
        endpoints.set(eps);
      }
    } catch {
      // ignore
    }
    try {
      const bindings = await client.getRoleBindings(url, token);
      if (sameConnection(connGen)) {
        const primary = bindings.find((b) => b.role === ROLE_BRAIN_PRIMARY);
        if (primary) {
          bindingEndpointId.set(primary.endpointId);
          bindingModelId.set(primary.modelId);
        }
        roleBindings.set(bindings);
      }
    } catch {
      // ignore
    }
  }

  async function refreshAllAsync(): Promise<void> {
    const connGen = connectionGeneration();
    const url = serverUrl();
    const token = authToken();

    let healthOk = false;
    try {
      const h = await client.health(url, token);
      healthOk = acceptHealthReply(connGen, { ok: true, value: h });
    } catch (err) {
      healthOk = acceptHealthReply(connGen, { ok: false, error: errMsg(err) });
    }
    if (!healthOk) return;

    try {
      const h = await client.getHands(url, token);
      if (sameConnection(connGen)) installHands(h);
    } catch {
      // ignore
    }

    let agentsOk = false;
    try {
      const list = await client.listAgents(url, token);
      agentsOk = acceptAgentsReply(connGen, { ok: true, value: list });
    } catch (err) {
      agentsOk = acceptAgentsReply(connGen, { ok: false, error: errMsg(err) });
    }
    if (!agentsOk) return;

    await refreshAdminAsync();
    if (!sameConnection(connGen)) return;

    const autoSelect = selectedAgent() ?? agents()[0]?.id ?? null;
    const currentSess = selectedSession();
    if (currentSess) {
      await loadTranscript(currentSess);
    } else if (autoSelect) {
      selectedAgent.set(autoSelect);
      await resumeBot(connGen, autoSelect, openGeneration());
    }

    await loadPreviews(connGen);
  }

  function acceptWsFrame(connGen: number, wsGen: number, frame: WsFrame): boolean {
    if (!stillLive(connGen, wsGen)) return false;
    if (frame.kind === "subscribed") {
      if (frame.sessionId && sameSession(frame.sessionId)) {
        const becameReady = liveSubscribed() !== frame.sessionId;
        liveSubscribed.set(frame.sessionId);
        if (becameReady && readUnsubscribed() && !liveGate.buffering) {
          readUnsubscribed.set(false);
          void loadTranscript(frame.sessionId);
        }
      }
      return true;
    }
    if (liveGate.buffering && liveGate.connGeneration === connGen && liveGate.wsGeneration === wsGen) {
      liveGate.pending.push(frame);
      return true;
    }
    applyFrame(frame, false);
    return true;
  }

  function supervise(): void {
    if (supervising) return;
    supervising = true;
    void (async () => {
      while (!disposed) {
        while (!disposed && socketHeld()) {
          socketLabel.set(LABEL_DISCONNECTED);
          await waitForSupervisorWake();
        }
        if (disposed) break;

        const connGen = connectionGeneration();
        const wsGen = wsGeneration();
        const base = serverUrl();
        const token = authToken();
        socketLabel.set(LABEL_CONNECTING);

        let resolveClosed!: () => void;
        const closedPromise = new Promise<void>((resolve) => {
          resolveClosed = resolve;
        });

        const handle = client.driveSocket(
          base,
          token,
          {
            onOpen() {
              if (!stillLive(connGen, wsGen)) return;
              subscribeFailed.set(false);
              socketLabel.set(LABEL_CATCHING_UP);
              const sid = selectedSession();
              if (sid) {
                liveSubscribed.set("");
                beginLiveBuffer();
                subscribeSocket(sid);
                void loadTranscript(sid);
              } else {
                socketLabel.set(LABEL_CONNECTED);
              }
            },
            onFrame(frame) {
              acceptWsFrame(connGen, wsGen, frame);
            },
            onClosed(reason) {
              if (stillLive(connGen, wsGen)) {
                liveSubscribed.set("");
                socketLabel.set(
                  reason === "stopped" ? LABEL_DISCONNECTED : `Events: disconnected (${reason})`,
                );
              }
              resolveClosed();
            },
          },
          connector,
        );
        wsHandle = handle;
        const sid = selectedSession();
        if (sid) handle.subscribe(sid);

        await closedPromise;
        if (wsGeneration() === wsGen) {
          if (wsHandle === handle) wsHandle = null;
          liveSubscribed.set("");
        }
        if (disposed) break;
        if (socketHeld()) {
          socketLabel.set(LABEL_DISCONNECTED);
          continue;
        }
        for (let i = 0; i < 20; i++) {
          if (!stillLive(connGen, wsGen)) break;
          await sleep(100);
        }
      }
    })();
  }

  function submitKey(sessionId: string, content: string): string {
    if (pendingSubmit && pendingSubmit[0] === sessionId && pendingSubmit[1] === content) {
      return pendingSubmit[2];
    }
    submitSerial.update((n) => n + 1);
    const key = `philo-desktop-${newSubmitNonce()}-${connectionGeneration()}-${sessionId}-${submitSerial()}`;
    pendingSubmit = [sessionId, content, key];
    return key;
  }

  function clearSubmit(sessionId: string, content: string): void {
    if (pendingSubmit && pendingSubmit[0] === sessionId && pendingSubmit[1] === content) {
      pendingSubmit = null;
    }
  }

  function focusComposer(): void {
    if (!composerRef) return;
    setTimeout(() => {
      if (route() === "chat" && !searchOpen()) {
        composerRef?.focus();
      }
    }, 24);
  }

  const store: Store = {
    serverUrl,
    authToken,
    serverDraft,
    tokenDraft,
    health,
    serverError,
    actionError,
    statusNotice,
    hands,
    endpoints,
    discoveredModels,
    roleBindings,
    agents,
    previews,
    selectedAgent,
    selectedSession,
    currentSession,
    messages,
    approvals,
    threadEntries,
    handTasks,
    timers,
    memories,
    memoryHits,
    route,
    settingsTab,
    endpointEditorOpen,
    endpointEditingId,
    discoveringEndpoint,
    savingEndpoint,
    sidebarCollapsed,
    searchOpen,
    searchQuery,
    detailsOpen,
    memoryTab,
    expandedItems,
    awayFromBottom,
    appearance,
    draft,
    sending,
    socketLabel,
    rebuiltFromSnapshot,
    editingAgent,
    formName,
    formInstructions,
    formModel,
    formSandboxDriver,
    formCodingDriver,
    epId,
    epLabel,
    epDialect,
    epBaseUrl,
    epApiKey,
    epSessionHeader,
    epAllowHttp,
    bindingEndpointId,
    bindingModelId,
    timerName,
    timerSchedule,
    timerPrompt,
    memoryQuery,
    memoryPath,
    memoryLayer,
    memoryContent,
    connectionGeneration,
    wsGeneration,
    openGeneration,
    businessHighWater,

    setTranscriptRef(ref) {
      transcriptRef = ref;
    },
    setSearchFieldRef(ref) {
      searchFieldRef = ref;
    },
    setNameFieldRef(ref) {
      nameFieldRef = ref;
    },
    setComposerRef(ref) {
      composerRef = ref;
    },

    async boot() {
      let envUrl: string | null = null;
      let envToken = "";
      if (options.useEnvironment ?? true) {
        try {
          const env = process.env;
          if (env.PHILO_SERVER_URL) {
            envUrl = tryNormalizeBase(env.PHILO_SERVER_URL);
          }
          if (env.PHILO_ACTOR_TOKEN) {
            envToken = env.PHILO_ACTOR_TOKEN.trim();
          }
        } catch {
          // Environment unavailable on non-desktop targets.
        }
      }

      let savedUrl: string | null = null;
      let savedAppearance: AppearanceChoice = "system";
      if (persist) {
        try {
          const rawUrl = await Storage.getItem(SERVER_STORAGE_KEY);
          if (rawUrl) savedUrl = tryNormalizeBase(rawUrl);
          const rawAppearance = await Storage.getItem(APPEARANCE_STORAGE_KEY);
          savedAppearance = parseAppearance(rawAppearance);
        } catch {
          // Storage unavailable.
        }
      }

      const resolvedUrl = envUrl ?? savedUrl ?? DEFAULT_SERVER;
      serverUrl.set(resolvedUrl);
      serverDraft.set(resolvedUrl);
      authToken.set(envToken);
      tokenDraft.set(envToken);
      store.setAppearance(savedAppearance);
      store.startBackgroundTasks();
      focusComposer();
    },

    dispose() {
      disposed = true;
      cancelReadRetry();
      discardLiveBuffer();
      closeActiveSocket();
      wakeSupervisor();
      if (healthIntervalId !== undefined) {
        clearInterval(healthIntervalId);
        healthIntervalId = undefined;
      }
    },

    startBackgroundTasks() {
      store.refreshAll();
      supervise();
      if (options.enableInterval ?? true) {
        if (healthIntervalId !== undefined) clearInterval(healthIntervalId);
        healthIntervalId = setInterval(() => {
          store.refreshStatus();
        }, 15000);
      }
    },

    supervise,

    isConnected() {
      return !socketHeld() && isHealthOk(health()) && serverError() === null;
    },

    connectionBadge() {
      return serverConnectionBadge(serverUrl(), store.isConnected());
    },

    hostLabel() {
      return serverHostLabel(serverUrl());
    },

    bannerText() {
      return actionError() ?? serverError() ?? statusNotice();
    },

    dismissBanner() {
      actionError.set(null);
      serverError.set(null);
      statusNotice.set(null);
    },

    setAppearance(choice) {
      appearance.set(choice);
      try {
        setColorScheme(choice);
      } catch {
        // Headless unit test without render runtime.
      }
      if (persist) {
        void Storage.setItem(APPEARANCE_STORAGE_KEY, choice).catch(() => {});
      }
    },

    toggleSidebar() {
      sidebarCollapsed.update((v) => !v);
    },

    toggleDetails() {
      detailsOpen.update((v) => !v);
    },

    closeDetails() {
      detailsOpen.set(false);
    },

    showMemoryTab(memory) {
      memoryTab.set(memory);
      detailsOpen.set(true);
    },

    toggleExpanded(key) {
      expandedItems.update((prev) => {
        const next = new Set(prev);
        if (next.has(key)) next.delete(key);
        else next.add(key);
        return next;
      });
    },

    isExpanded(key) {
      return expandedItems().has(key);
    },

    revealSearch() {
      searchFocusPending = true;
      sidebarCollapsed.set(false);
      searchOpen.set(true);
    },

    takeSearchFocus() {
      if (!searchFocusPending) return false;
      searchFocusPending = false;
      return true;
    },

    openSearch() {
      if (sidebarCollapsed()) {
        store.revealSearch();
        return;
      }
      const next = !searchOpen();
      searchOpen.set(next);
      if (next) {
        setTimeout(() => searchFieldRef?.focus(), 16);
      } else {
        searchQuery.set("");
        focusComposer();
      }
    },

    dismissTop() {
      if (endpointEditorOpen()) {
        store.closeEndpointEditor();
      } else if (searchQuery().trim() || searchOpen()) {
        searchOpen.set(false);
        searchQuery.set("");
        focusComposer();
      } else if (route() !== "chat") {
        route.set("chat");
        focusComposer();
      } else if (store.bannerText()) {
        store.dismissBanner();
      } else if (detailsOpen()) {
        store.closeDetails();
      }
    },

    focusComposer,

    showNewest(animated) {
      transcriptRef?.scrollToIndex({ index: 0, viewPosition: 0, viewOffset: 0, animated });
    },

    jumpBottom() {
      awayFromBottom.set(false);
      store.showNewest(true);
    },

    noteScroll(offsetY, contentHeight, viewportHeight) {
      const max = Math.max(contentHeight - viewportHeight, 0);
      awayFromBottom.set(max - offsetY > 56);
    },

    openSettings() {
      try {
        Keyboard.dismiss();
      } catch {
        // ignore in unit tests
      }
      serverDraft.set(serverUrl());
      tokenDraft.set(authToken());
      actionError.set(null);
      route.set("settings");
      void refreshAdminAsync();
    },

    openSettingsTab(tab) {
      settingsTab.set(tab);
      store.openSettings();
    },

    openNewEndpoint() {
      endpointEditingId.set(null);
      epId.set("");
      epLabel.set("");
      epDialect.set(DIALECT_OPENAI_RESPONSES);
      epBaseUrl.set("");
      epApiKey.set("");
      epSessionHeader.set("");
      epAllowHttp.set(false);
      actionError.set(null);
      endpointEditorOpen.set(true);
    },

    openEditEndpoint(ep) {
      endpointEditingId.set(ep.id);
      epId.set(ep.id);
      epLabel.set(ep.label);
      epDialect.set(ep.dialect || DIALECT_OPENAI_RESPONSES);
      epBaseUrl.set(ep.baseUrl);
      epApiKey.set("");
      epSessionHeader.set(ep.sessionHeaderName);
      epAllowHttp.set(ep.allowPlainHttp);
      actionError.set(null);
      endpointEditorOpen.set(true);
    },

    closeEndpointEditor() {
      endpointEditorOpen.set(false);
      endpointEditingId.set(null);
      actionError.set(null);
    },

    openChat() {
      route.set("chat");
      focusComposer();
    },

    switchConnection(rawUrl, rawToken) {
      const url = normalizeBase(rawUrl);
      const token = rawToken.trim();
      const changed = serverUrl() !== url || authToken() !== token;

      cancelReadRetry();
      discardLiveBuffer();
      connectionGeneration.update((g) => g + 1);
      wsGeneration.update((g) => g + 1);
      openGeneration.update((g) => g + 1);

      socketHeld.set(false);
      liveSubscribed.set("");
      readUnsubscribed.set(false);
      subscribeFailed.set(false);
      closeActiveSocket();
      wakeSupervisor();

      serverUrl.set(url);
      serverDraft.set(url);
      authToken.set(token);
      tokenDraft.set(token);
      if (persist) {
        // Persist serverUrl only; bearer token stays in memory only.
        void Storage.setItem(SERVER_STORAGE_KEY, url).catch(() => {});
      }

      serverError.set(null);
      actionError.set(null);
      statusNotice.set(null);
      socketLabel.set(LABEL_CONNECTING);

      if (changed) {
        clearConnectionData();
      }
      return connectionGeneration();
    },

    saveConnection() {
      try {
        store.switchConnection(serverDraft(), tokenDraft());
        store.refreshAll();
      } catch (err) {
        actionError.set(errMsg(err));
      }
    },

    disconnectAndClearToken() {
      authToken.set("");
      tokenDraft.set("");
      store.disconnectEvents();
      clearConnectionData();
      statusNotice.set("Disconnected and cleared bearer token from memory.");
    },

    disconnectEvents() {
      cancelReadRetry();
      discardLiveBuffer();
      socketHeld.set(true);
      liveSubscribed.set("");
      wsGeneration.update((g) => g + 1);
      closeActiveSocket();
      socketLabel.set(LABEL_DISCONNECTED);
    },

    reconnectEvents() {
      socketHeld.set(false);
      liveSubscribed.set("");
      wsGeneration.update((g) => g + 1);
      closeActiveSocket();
      wakeSupervisor();
      socketLabel.set(LABEL_CONNECTING);
    },

    refreshAll() {
      void refreshAllAsync();
    },

    refreshAllAsync,
    refreshAdminAsync,

    refreshStatus() {
      if (socketHeld() || disposed) return;
      const connGen = connectionGeneration();
      const url = serverUrl();
      const token = authToken();
      void (async () => {
        try {
          const h = await client.health(url, token);
          acceptHealthReply(connGen, { ok: true, value: h });
        } catch (err) {
          acceptHealthReply(connGen, { ok: false, error: errMsg(err) });
        }
      })();
    },

    acceptHealthReply,
    acceptAgentsReply,

    visibleAgents() {
      const q = searchQuery();
      return agents().filter((agent) => agentMatchesQuery(agent, q, store.preview(agent.id)));
    },

    activeAgent() {
      const id = selectedAgent();
      if (!id) return null;
      return agents().find((a) => a.id === id) ?? null;
    },

    activeAgentName() {
      return store.activeAgent()?.name ?? "Philo";
    },

    activeAgentShape() {
      const active = store.activeAgent();
      return active ? agentShape(active) : 0;
    },

    primaryBinding() {
      return roleBindings().find((b) => b.role === ROLE_BRAIN_PRIMARY) ?? null;
    },

    preview(agentId) {
      return previews()[agentId] ?? "No messages yet";
    },

    streaming() {
      return messages().some(isStreamingMessage);
    },

    threadCount() {
      return threadEntries().length;
    },

    threadKeys() {
      return threadEntries().map(threadEntryKey);
    },

    threadEntryAt(index) {
      return threadEntries()[index];
    },

    showsSuggestions() {
      return route() === "chat" && selectedAgent() !== null && store.threadCount() === 0;
    },

    fillComposer(prompt) {
      draft.set(prompt);
      focusComposer();
    },

    activities() {
      return sessionActivities(messages());
    },

    selectAgent(id) {
      const same = selectedAgent() === id;
      route.set("chat");
      actionError.set(null);
      if (same && selectedSession() !== null) {
        focusComposer();
        return;
      }
      if (!same) {
        cancelReadRetry();
        discardLiveBuffer();
        subscribeFailed.set(false);
        openGeneration.update((g) => g + 1);
        selectedAgent.set(id);
        clearSessionState();
      }
      const connGen = connectionGeneration();
      const openGen = openGeneration();
      void resumeBot(connGen, id, openGen);
      focusComposer();
    },

    async openAgentAsync(id) {
      cancelReadRetry();
      discardLiveBuffer();
      openGeneration.update((g) => g + 1);
      selectedAgent.set(id);
      clearSessionState();
      await resumeBot(connectionGeneration(), id, openGeneration());
    },

    openNewAgent() {
      const h = hands();
      editingAgent.set(null);
      formName.set("");
      formInstructions.set("");
      formModel.set("");
      formSandboxDriver.set(h.sandboxDrivers[0] ?? "none");
      formCodingDriver.set(h.codingDrivers[0] ?? "disabled");
      actionError.set(null);
      route.set("agentForm");
      setTimeout(() => nameFieldRef?.focus(), 16);
    },

    openEditAgent() {
      const active = store.activeAgent();
      if (!active) {
        actionError.set("Select a bot first to edit its configuration.");
        return;
      }
      editingAgent.set(active.id);
      formName.set(active.name);
      formInstructions.set(active.instructions);
      formModel.set(active.defaultModelId);
      formSandboxDriver.set(active.sandboxDriver || "none");
      formCodingDriver.set(active.codingDriver || "disabled");
      actionError.set(null);
      route.set("agentForm");
      setTimeout(() => nameFieldRef?.focus(), 16);
    },

    saveAgent() {
      void store.saveAgentAsync();
    },

    async saveAgentAsync() {
      const name = formName().trim();
      if (!name) {
        actionError.set("Bot name is required.");
        return;
      }
      const req: AgentWriteRequest = {
        name,
        instructions: formInstructions(),
        defaultModelId: formModel().trim(),
        sandboxDriver: formSandboxDriver().trim(),
        codingDriver: formCodingDriver().trim(),
      };
      const editing = editingAgent();
      const connGen = connectionGeneration();
      const url = serverUrl();
      const token = authToken();
      sending.set(true);
      actionError.set(null);

      try {
        const saved = editing
          ? await client.patchAgent(url, token, editing, req)
          : await client.createAgent(url, token, req);
        if (!sameConnection(connGen)) return;
        sending.set(false);
        upsertAgent(saved);
        openGeneration.update((g) => g + 1);
        const openGen = openGeneration();
        selectedAgent.set(saved.id);
        route.set("chat");
        if (!editing) clearSessionState();
        try {
          const list = await client.listAgents(url, token);
          if (sameConnection(connGen)) agents.set(list);
        } catch {
          // ignore
        }
        await resumeBot(connGen, saved.id, openGen);
        focusComposer();
      } catch (err) {
        if (!sameConnection(connGen)) return;
        sending.set(false);
        actionError.set(errMsg(err));
      }
    },

    send() {
      const content = draft().trim();
      if (!content || sending()) return;
      draft.set("");
      void store.sendTextAsync(content);
    },

    async sendTextAsync(content) {
      const trimmed = content.trim();
      if (!trimmed) return;
      const agentId = selectedAgent();
      if (!agentId) {
        draft.set(trimmed);
        actionError.set("Create or select a bot before sending.");
        return;
      }
      const connGen = connectionGeneration();
      const openGen = openGeneration();
      sending.set(true);
      actionError.set(null);

      let sessionId = selectedSession();
      if (!sessionId) {
        await resumeBot(connGen, agentId, openGen);
        if (!sameConnection(connGen) || selectedAgent() !== agentId) {
          sending.set(false);
          return;
        }
        sessionId = selectedSession();
        if (!sessionId) {
          sending.set(false);
          draft.set(trimmed);
          if (!actionError()) actionError.set("Session is not ready yet.");
          return;
        }
      }

      const key = submitKey(sessionId, trimmed);
      try {
        const posted = await client.postMessage(serverUrl(), authToken(), sessionId, trimmed, key);
        if (!sameConnection(connGen)) return;
        sending.set(false);
        clearSubmit(sessionId, trimmed);
        if (selectedSession() !== sessionId) return;
        upsertMessage(posted.message);
        if (posted.cursor === businessHighWater() + 1) {
          businessHighWater.set(posted.cursor);
        }
        awayFromBottom.set(false);
        store.showNewest(false);
        focusComposer();
      } catch (err) {
        if (!sameConnection(connGen)) return;
        sending.set(false);
        const msg = errMsg(err);
        if (msg.includes("idempotency_conflict")) {
          clearSubmit(sessionId, trimmed);
        }
        if (selectedAgent() === agentId) {
          draft.set(trimmed);
          actionError.set(msg);
        }
      }
    },

    cancelReply() {
      const sessionId = selectedSession();
      if (!sessionId) return;
      const connGen = connectionGeneration();
      actionError.set(null);
      void (async () => {
        try {
          await client.cancelSession(serverUrl(), authToken(), sessionId);
          if (sameConnection(connGen)) await loadTranscript(sessionId);
        } catch (err) {
          if (sameConnection(connGen)) actionError.set(errMsg(err));
        }
      })();
    },

    decideApproval(approvalId, decision) {
      void store.decideApprovalAsync(approvalId, decision);
    },

    async decideApprovalAsync(approvalId, decision) {
      const connGen = connectionGeneration();
      const url = serverUrl();
      const token = authToken();
      actionError.set(null);

      try {
        const updated = await client.decideApproval(url, token, approvalId, decision);
        if (!sameConnection(connGen)) return;
        upsertApproval(updated);
      } catch (err) {
        if (!sameConnection(connGen)) return;
        actionError.set(errMsg(err));
      }

      const sid = selectedSession();
      if (sid) {
        try {
          const cards = await client.listApprovals(url, token, sid);
          if (sameConnection(connGen) && sameSession(sid)) {
            mergeApprovals(cards);
          }
        } catch {
          // ignore
        }
      }
    },

    existingEndpointSecretId(endpointId) {
      return endpoints().find((ep) => ep.id === endpointId)?.apiKeySecretId ?? "";
    },

    saveModelEndpoint() {
      void store.saveModelEndpointAsync();
    },

    async saveModelEndpointAsync() {
      const label = epLabel().trim();
      const baseUrl = epBaseUrl().trim();
      const dialect = epDialect().trim();
      if (!label || !baseUrl) {
        actionError.set("Endpoint label and base URL are required.");
        return;
      }
      const rawId = epId().trim();
      const resolvedId = slugifyIdentifier(rawId || label, "endpoint");
      const apiKey = epApiKey().trim();
      const connGen = connectionGeneration();
      const url = serverUrl();
      const token = authToken();
      actionError.set(null);
      savingEndpoint.set(true);

      let secretId = store.existingEndpointSecretId(resolvedId);
      if (apiKey) {
        secretId = `ep-${resolvedId}-key`;
        try {
          await client.putSecret(url, token, secretId, apiKey);
        } catch (err) {
          if (sameConnection(connGen)) {
            savingEndpoint.set(false);
            actionError.set(errMsg(err));
          }
          return;
        }
      }
      if (!sameConnection(connGen)) return;

      const req: CreateModelEndpointRequest = {
        id: resolvedId,
        label,
        dialect,
        baseUrl,
        apiKeySecretId: secretId || undefined,
        sessionHeaderName: epSessionHeader().trim() || undefined,
        allowPlainHttp: epAllowHttp(),
      };
      try {
        const saved = await client.createModelEndpoint(url, token, req);
        if (!sameConnection(connGen)) return;
        savingEndpoint.set(false);
        endpointEditorOpen.set(false);
        endpointEditingId.set(null);
        epId.set("");
        epLabel.set("");
        epBaseUrl.set("");
        epApiKey.set("");
        epSessionHeader.set("");
        statusNotice.set(`Saved model endpoint ${saved.label}.`);
        await refreshAdminAsync();
        if (sameConnection(connGen) && store.primaryBinding() === null) {
          bindingEndpointId.set(saved.id);
        }
      } catch (err) {
        if (sameConnection(connGen)) {
          savingEndpoint.set(false);
          actionError.set(errMsg(err));
        }
      }
    },

    removeModelEndpoint(endpointId) {
      const connGen = connectionGeneration();
      actionError.set(null);
      void (async () => {
        try {
          await client.deleteModelEndpoint(serverUrl(), authToken(), endpointId);
          if (sameConnection(connGen)) {
            discoveredModels.update((prev) => {
              const next = { ...prev };
              delete next[endpointId];
              return next;
            });
            await refreshAdminAsync();
          }
        } catch (err) {
          if (sameConnection(connGen)) actionError.set(errMsg(err));
        }
      })();
    },

    discoverEndpointModels(endpointId) {
      const connGen = connectionGeneration();
      actionError.set(null);
      discoveringEndpoint.set(endpointId);
      void (async () => {
        try {
          const models = await client.listEndpointModels(serverUrl(), authToken(), endpointId);
          if (sameConnection(connGen) && discoveringEndpoint() === endpointId) {
            discoveringEndpoint.set(null);
          }
          if (sameConnection(connGen)) {
            discoveredModels.update((prev) => ({ ...prev, [endpointId]: models }));
            bindingEndpointId.set(endpointId);
            statusNotice.set(`Discovered ${models.length} models.`);
          }
        } catch (err) {
          if (sameConnection(connGen) && discoveringEndpoint() === endpointId) {
            discoveringEndpoint.set(null);
          }
          if (sameConnection(connGen)) actionError.set(errMsg(err));
        }
      })();
    },

    bindPrimaryRole(endpointId, modelId) {
      bindingEndpointId.set(endpointId);
      bindingModelId.set(modelId);
      store.savePrimaryBinding();
    },

    savePrimaryBinding() {
      const endpointId = bindingEndpointId().trim();
      const modelId = bindingModelId().trim();
      if (!endpointId || !modelId) {
        actionError.set("Endpoint ID and Model ID are required for brain.primary.");
        return;
      }
      const connGen = connectionGeneration();
      actionError.set(null);
      void (async () => {
        try {
          const saved = await client.putRoleBinding(
            serverUrl(),
            authToken(),
            ROLE_BRAIN_PRIMARY,
            endpointId,
            modelId,
          );
          if (sameConnection(connGen)) {
            statusNotice.set(`Bound ${saved.role} to ${saved.endpointId} / ${saved.modelId}.`);
            await refreshAdminAsync();
          }
        } catch (err) {
          if (sameConnection(connGen)) actionError.set(errMsg(err));
        }
      })();
    },

    addTimer() {
      const sessionId = selectedSession();
      if (!sessionId) {
        actionError.set("Open a bot conversation before adding a timer.");
        return;
      }
      const name = timerName().trim();
      const schedule = timerSchedule().trim();
      const prompt = timerPrompt().trim();
      if (!name || !schedule || !prompt) {
        actionError.set("Timer name, schedule, and prompt are required.");
        return;
      }
      let req: CreateTimerRequest;
      if (/^-?\d+$/.test(schedule)) {
        const seconds = Number(schedule);
        if (seconds <= 0) {
          actionError.set("Timer delay in seconds must be positive.");
          return;
        }
        req = { name, delaySeconds: seconds, prompt };
      } else {
        req = { name, cronExpr: schedule, prompt };
      }
      const connGen = connectionGeneration();
      actionError.set(null);
      void (async () => {
        try {
          const created = await client.createTimer(serverUrl(), authToken(), sessionId, req);
          if (sameConnection(connGen) && sameSession(sessionId)) {
            timerName.set("");
            timerPrompt.set("");
            timers.update((list) => [...list.filter((t) => t.id !== created.id), created]);
          }
        } catch (err) {
          if (sameConnection(connGen)) actionError.set(errMsg(err));
        }
      })();
    },

    removeTimer(timerId) {
      const sessionId = selectedSession();
      if (!sessionId) return;
      const connGen = connectionGeneration();
      actionError.set(null);
      void (async () => {
        try {
          await client.deleteTimer(serverUrl(), authToken(), timerId);
          if (sameConnection(connGen) && sameSession(sessionId)) {
            timers.update((list) => list.filter((t) => t.id !== timerId));
          }
        } catch (err) {
          if (sameConnection(connGen)) actionError.set(errMsg(err));
        }
      })();
    },

    saveMemoryFile() {
      const agentId = selectedAgent();
      if (!agentId) {
        actionError.set("Select a bot before saving a memory file.");
        return;
      }
      const path = memoryPath().trim();
      const layer = memoryLayer().trim();
      const content = memoryContent();
      if (!path || !content.trim()) {
        actionError.set("Memory path and content are required.");
        return;
      }
      const connGen = connectionGeneration();
      actionError.set(null);
      void (async () => {
        try {
          const saved = await client.putMemory(serverUrl(), authToken(), agentId, path, layer, content);
          if (sameConnection(connGen) && selectedAgent() === agentId) {
            memoryContent.set("");
            memories.update((files) => {
              const idx = files.findIndex((f) => f.path === saved.path);
              if (idx >= 0) {
                const next = [...files];
                next[idx] = saved;
                return next;
              }
              return [...files, saved];
            });
          }
        } catch (err) {
          if (sameConnection(connGen)) actionError.set(errMsg(err));
        }
      })();
    },

    runMemorySearch() {
      const agentId = selectedAgent();
      if (!agentId) return;
      const query = memoryQuery().trim();
      if (!query) {
        memoryHits.set([]);
        return;
      }
      const connGen = connectionGeneration();
      actionError.set(null);
      void (async () => {
        try {
          const hits = await client.searchMemories(serverUrl(), authToken(), agentId, query, 8);
          if (sameConnection(connGen) && selectedAgent() === agentId) {
            memoryHits.set(hits);
          }
        } catch (err) {
          if (sameConnection(connGen)) actionError.set(errMsg(err));
        }
      })();
    },

    loadTranscript,
    installReplay,
    installSnapshot,
    acceptWsFrame,
    upsertMessage,
    submitKey,
    clearSubmit,
  };

  return store;
}
