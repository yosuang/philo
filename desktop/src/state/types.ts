export const DEFAULT_SERVER = "http://127.0.0.1:8080";
export const ROLE_BRAIN_PRIMARY = "brain.primary";
export const DIALECT_ANTHROPIC_MESSAGES = "anthropic-messages";
export const DIALECT_OPENAI_RESPONSES = "openai-responses";
export const DIALECT_OPENAI_CHAT = "openai-chat";

export const SUPPORTED_DIALECTS = [
  DIALECT_ANTHROPIC_MESSAGES,
  DIALECT_OPENAI_RESPONSES,
  DIALECT_OPENAI_CHAT,
] as const;

export const MEMORY_LAYERS = ["working", "semantic", "episodic", "procedural"] as const;

export type Route = "chat" | "agentForm" | "settings";
export type SettingsTab = "general" | "server" | "models";
export type AppearanceChoice = "system" | "light" | "dark";
export type ConnectionBadge = "Cloud" | "Local server" | "Disconnected";

export interface Health {
  status: string;
  driver: string;
}

export interface Agent {
  id: string;
  ownerId: string;
  name: string;
  instructions: string;
  defaultModelId: string;
  sandboxDriver: string;
  codingDriver: string;
  createdAt: string;
  updatedAt: string;
}

export interface AgentWriteRequest {
  name: string;
  instructions: string;
  defaultModelId: string;
  sandboxDriver: string;
  codingDriver: string;
}

export interface Session {
  id: string;
  ownerId: string;
  agentId: string;
  isDefault: boolean;
  taints: string[];
  activeCheckpointSeq: number;
  highWater: number;
  createdAt: string;
  updatedAt: string;
}

export interface ThinkingPart {
  summary: string;
  sourceDialect: string;
  upstreamModel: string;
}

export interface ToolCallPart {
  callId: string;
  name: string;
  argumentsJson: string;
}

export interface ToolResultPart {
  callId: string;
  name: string;
  output: string;
  isError: boolean;
  exemptFromClearing: boolean;
  byteSize: number;
}

export interface ImagePart {
  mediaType: string;
  url: string;
}

export interface ContentPart {
  kind: string;
  text?: string;
  thinking?: ThinkingPart | null;
  toolCall?: ToolCallPart | null;
  toolResult?: ToolResultPart | null;
  image?: ImagePart | null;
}

export interface StoredError {
  code: string;
  message: string;
}

export interface ToolActivitySummary {
  id: string;
  kind: string;
  title: string;
  status: string;
  detail: string;
  isError: boolean;
}

export interface Message {
  id: string;
  sessionId: string;
  ownerId: string;
  turnId: string;
  seq: number;
  role: string;
  status: string;
  parts: ContentPart[];
  upstreamModel: string;
  error: StoredError | null;
  metadata: Record<string, string>;
  createdAt: string;
  updatedAt: string;
}

export interface Approval {
  id: string;
  ownerId: string;
  sessionId: string;
  runId: string;
  messageId: string;
  toolCallId: string;
  toolName: string;
  actionSummary: string;
  argumentsJson: string;
  argumentsHash: string;
  requesterActor: string;
  status: string;
  replacedBy: string | null;
  decidedBy: string;
  decidedAt: string | null;
  createdAt: string;
  updatedAt: string;
}

export interface HandTask {
  id: string;
  ownerId: string;
  sessionId: string;
  runId: string;
  slot: string;
  driver: string;
  externalTaskId: string;
  lastCursor: string;
  status: string;
  summary: string;
  resultJson: string;
  createdAt: string;
  updatedAt: string;
}

export interface Timer {
  id: string;
  ownerId: string;
  sessionId: string;
  name: string;
  cronExpr: string;
  nextFireAt: string;
  prompt: string;
  enabled: boolean;
  lastFiredAt: string | null;
  createdAt: string;
  updatedAt: string;
}

export interface CreateTimerRequest {
  name: string;
  cronExpr?: string;
  delaySeconds?: number;
  prompt: string;
}

export interface ModelEndpoint {
  id: string;
  ownerId: string;
  label: string;
  dialect: string;
  baseUrl: string;
  apiKeySecretId: string;
  staticHeaders: Record<string, string>;
  sessionHeaderName: string;
  allowPlainHttp: boolean;
  createdAt: string;
  updatedAt: string;
}

export interface CreateModelEndpointRequest {
  id?: string;
  label: string;
  dialect: string;
  baseUrl: string;
  apiKeySecretId?: string;
  sessionHeaderName?: string;
  allowPlainHttp: boolean;
}

export interface ModelCapabilities {
  contextWindow: number;
  maxOutputTokens: number;
  supportsVision: boolean;
  supportsTools: boolean;
  reasoningLevels: string[];
  kind: string;
}

export interface DiscoveredModel {
  id: string;
  displayName: string;
  ownedBy: string;
  capabilities: ModelCapabilities;
}

export interface RoleBinding {
  ownerId: string;
  role: string;
  endpointId: string;
  modelId: string;
  updatedAt: string;
}

export interface HandsCatalog {
  sandboxDrivers: string[];
  codingDrivers: string[];
}

export interface MemoryFile {
  path: string;
  ownerId: string;
  agentId: string;
  layer: string;
  content: string;
  version: number;
  updatedAt: string;
}

export interface MemoryChunk {
  id: string;
  filePath: string;
  layer: string;
  chunkIndex: number;
  contextPrefix: string;
  content: string;
  updatedAt: string;
}

export interface ScoredMemoryChunk {
  chunk: MemoryChunk;
  lexicalRank: number;
  vectorRank: number;
  rrfScore: number;
}

export interface SessionSnapshot {
  session: Session;
  highWater: number;
  messages: Message[];
  approvals: Approval[];
  handTasks: HandTask[];
  timers: Timer[];
}

export interface PostMessageResponse {
  turnId: string;
  replayed: boolean;
  message: Message;
  cursor: number;
}

export interface BusinessEventEnvelope {
  cursor: number;
  sessionId: string;
  eventType: string;
  payloadJson: unknown;
  createdAt: string;
}

export type EventsReplay =
  | { kind: "events"; events: BusinessEventEnvelope[]; highWater: number }
  | { kind: "expired"; snapshot: SessionSnapshot };

export type WsFrame =
  | { kind: "subscribed"; sessionId: string }
  | {
      kind: "message.delta";
      sessionId: string;
      messageId: string;
      textDelta: string;
      thinkingDelta: string;
      toolCallId: string;
      toolArgsDelta: string;
    }
  | {
      kind: "message";
      eventType: string;
      cursor: number;
      sessionId: string;
      message: Message;
    }
  | {
      kind: "approval";
      eventType: string;
      cursor: number;
      sessionId: string;
      approval: Approval;
    }
  | {
      kind: "hand_task";
      cursor: number;
      sessionId: string;
      handTask: HandTask;
    }
  | { kind: "error"; error: StoredError }
  | { kind: "unknown"; eventType: string; cursor: number; sessionId: string };

export type ThreadEntry =
  | { kind: "message"; message: Message }
  | { kind: "approval"; approval: Approval };

export interface StarterPrompt {
  icon: "sparkle" | "check" | "clock" | "terminal";
  color: string;
  title: string;
  detail: string;
  prompt: string;
}

export const STARTER_CARDS: readonly StarterPrompt[] = [
  {
    icon: "sparkle",
    color: "#d97736",
    title: "Plan today's priorities",
    detail: "Turn open work into an ordered checklist with clear next actions.",
    prompt: "Help me organize today's top priorities into an actionable plan.",
  },
  {
    icon: "check",
    color: "#2b8a6e",
    title: "Save standing notes",
    detail: "Record project context or preferences in agent memory files.",
    prompt: "Save a semantic memory note summarizing our current engineering goals.",
  },
  {
    icon: "clock",
    color: "#3b7bbf",
    title: "Schedule a reminder",
    detail: "Create a server-side timer that wakes the session even while offline.",
    prompt: "Schedule a timer in 15 minutes to check on deployment readiness.",
  },
  {
    icon: "terminal",
    color: "#636ae0",
    title: "Review workspace state",
    detail: "Run sandbox checks with inline non-blocking approval cards.",
    prompt: "Inspect the workspace and summarize any blockers before we proceed.",
  },
];

export const STARTER_CHIPS: readonly string[] = [
  "What do you have in memory so far?",
  "Draft a concise weekly status update",
  "Set a 5-minute check-in timer",
  "Outline tradeoffs between two designs",
];
