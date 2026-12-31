import {
  DIALECT_ANTHROPIC_MESSAGES,
  DIALECT_OPENAI_CHAT,
  DIALECT_OPENAI_RESPONSES,
  type Agent,
  type Approval,
  type BusinessEventEnvelope,
  type ConnectionBadge,
  type ContentPart,
  type DiscoveredModel,
  type HandTask,
  type HandsCatalog,
  type Health,
  type MemoryChunk,
  type MemoryFile,
  type Message,
  type ModelEndpoint,
  type PostMessageResponse,
  type RoleBinding,
  type ScoredMemoryChunk,
  type Session,
  type SessionSnapshot,
  type StoredError,
  type ThreadEntry,
  type Timer,
  type ToolActivitySummary,
  type ToolResultPart,
  type WsFrame,
} from "./types";

type JsonRecord = Record<string, unknown>;

function asRecord(value: unknown): JsonRecord {
  return value && typeof value === "object" && !Array.isArray(value) ? (value as JsonRecord) : {};
}

function asString(value: unknown, fallback = ""): string {
  return typeof value === "string" ? value : fallback;
}

function asOptionalString(value: unknown): string | null {
  return typeof value === "string" ? value : null;
}

function asNumber(value: unknown, fallback = 0): number {
  return typeof value === "number" && Number.isFinite(value) ? value : fallback;
}

function asBool(value: unknown, fallback = false): boolean {
  return typeof value === "boolean" ? value : fallback;
}

function asStringArray(value: unknown): string[] {
  return Array.isArray(value) ? value.filter((item): item is string => typeof item === "string") : [];
}

function asStringMap(value: unknown): Record<string, string> {
  const rec = asRecord(value);
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(rec)) {
    if (typeof v === "string") out[k] = v;
  }
  return out;
}

export function isHealthOk(health: Health | null | undefined): boolean {
  return health?.status === "ok";
}

export function decodeHealth(raw: unknown): Health {
  const r = asRecord(raw);
  return {
    status: asString(r.status),
    driver: asString(r.driver),
  };
}

export function decodeAgent(raw: unknown): Agent {
  const r = asRecord(raw);
  return {
    id: asString(r.id),
    ownerId: asString(r.ownerId),
    name: asString(r.name),
    instructions: asString(r.instructions),
    defaultModelId: asString(r.defaultModelId),
    sandboxDriver: asString(r.sandboxDriver),
    codingDriver: asString(r.codingDriver),
    createdAt: asString(r.createdAt),
    updatedAt: asString(r.updatedAt),
  };
}

export function decodeSession(raw: unknown): Session {
  const r = asRecord(raw);
  return {
    id: asString(r.id),
    ownerId: asString(r.ownerId),
    agentId: asString(r.agentId),
    isDefault: asBool(r.isDefault),
    taints: asStringArray(r.taints),
    activeCheckpointSeq: asNumber(r.activeCheckpointSeq),
    highWater: asNumber(r.highWater),
    createdAt: asString(r.createdAt),
    updatedAt: asString(r.updatedAt),
  };
}

export function decodeStoredError(raw: unknown): StoredError {
  const r = asRecord(raw);
  return {
    code: asString(r.code),
    message: asString(r.message),
  };
}

export function formatErrorText(error: StoredError | null | undefined): string {
  if (!error) return "";
  const code = error.code.trim();
  const msg = error.message.trim();
  if (code && msg) return `${code}: ${msg}`;
  return code || msg;
}

export function decodeContentPart(raw: unknown): ContentPart {
  const r = asRecord(raw);
  const thinkingRaw = r.thinking ? asRecord(r.thinking) : null;
  const toolCallRaw = r.toolCall ? asRecord(r.toolCall) : null;
  const toolResultRaw = r.toolResult ? asRecord(r.toolResult) : null;
  const imageRaw = r.image ? asRecord(r.image) : null;
  return {
    kind: asString(r.kind),
    text: asString(r.text),
    thinking: thinkingRaw
      ? {
          summary: asString(thinkingRaw.summary),
          sourceDialect: asString(thinkingRaw.sourceDialect),
          upstreamModel: asString(thinkingRaw.upstreamModel),
        }
      : null,
    toolCall: toolCallRaw
      ? {
          callId: asString(toolCallRaw.callId),
          name: asString(toolCallRaw.name),
          argumentsJson: asString(toolCallRaw.argumentsJson),
        }
      : null,
    toolResult: toolResultRaw
      ? {
          callId: asString(toolResultRaw.callId),
          name: asString(toolResultRaw.name),
          output: asString(toolResultRaw.output),
          isError: asBool(toolResultRaw.isError),
          exemptFromClearing: asBool(toolResultRaw.exemptFromClearing),
          byteSize: asNumber(toolResultRaw.byteSize),
        }
      : null,
    image: imageRaw
      ? {
          mediaType: asString(imageRaw.mediaType),
          url: asString(imageRaw.url),
        }
      : null,
  };
}

export function decodeMessage(raw: unknown): Message {
  const r = asRecord(raw);
  const partsRaw = Array.isArray(r.parts) ? r.parts : [];
  return {
    id: asString(r.id),
    sessionId: asString(r.sessionId),
    ownerId: asString(r.ownerId),
    turnId: asString(r.turnId),
    seq: asNumber(r.seq),
    role: asString(r.role),
    status: asString(r.status),
    parts: partsRaw.map(decodeContentPart),
    upstreamModel: asString(r.upstreamModel),
    error: r.error && typeof r.error === "object" ? decodeStoredError(r.error) : null,
    metadata: asStringMap(r.metadata),
    createdAt: asString(r.createdAt),
    updatedAt: asString(r.updatedAt),
  };
}

export function decodeApproval(raw: unknown): Approval {
  const r = asRecord(raw);
  return {
    id: asString(r.id),
    ownerId: asString(r.ownerId),
    sessionId: asString(r.sessionId),
    runId: asString(r.runId),
    messageId: asString(r.messageId),
    toolCallId: asString(r.toolCallId),
    toolName: asString(r.toolName),
    actionSummary: asString(r.actionSummary),
    argumentsJson: asString(r.argumentsJson),
    argumentsHash: asString(r.argumentsHash),
    requesterActor: asString(r.requesterActor),
    status: asString(r.status),
    replacedBy: asOptionalString(r.replacedBy),
    decidedBy: asString(r.decidedBy),
    decidedAt: asOptionalString(r.decidedAt),
    createdAt: asString(r.createdAt),
    updatedAt: asString(r.updatedAt),
  };
}

export function decodeHandTask(raw: unknown): HandTask {
  const r = asRecord(raw);
  return {
    id: asString(r.id),
    ownerId: asString(r.ownerId),
    sessionId: asString(r.sessionId),
    runId: asString(r.runId),
    slot: asString(r.slot),
    driver: asString(r.driver),
    externalTaskId: asString(r.externalTaskId),
    lastCursor: asString(r.lastCursor),
    status: asString(r.status),
    summary: asString(r.summary),
    resultJson: asString(r.resultJson),
    createdAt: asString(r.createdAt),
    updatedAt: asString(r.updatedAt),
  };
}

export function decodeTimer(raw: unknown): Timer {
  const r = asRecord(raw);
  return {
    id: asString(r.id),
    ownerId: asString(r.ownerId),
    sessionId: asString(r.sessionId),
    name: asString(r.name),
    cronExpr: asString(r.cronExpr),
    nextFireAt: asString(r.nextFireAt),
    prompt: asString(r.prompt),
    enabled: asBool(r.enabled),
    lastFiredAt: asOptionalString(r.lastFiredAt),
    createdAt: asString(r.createdAt),
    updatedAt: asString(r.updatedAt),
  };
}

export function decodeModelEndpoint(raw: unknown): ModelEndpoint {
  const r = asRecord(raw);
  return {
    id: asString(r.id),
    ownerId: asString(r.ownerId),
    label: asString(r.label),
    dialect: asString(r.dialect),
    baseUrl: asString(r.baseUrl),
    apiKeySecretId: asString(r.apiKeySecretId),
    staticHeaders: asStringMap(r.staticHeaders),
    sessionHeaderName: asString(r.sessionHeaderName),
    allowPlainHttp: asBool(r.allowPlainHttp),
    createdAt: asString(r.createdAt),
    updatedAt: asString(r.updatedAt),
  };
}

export function decodeDiscoveredModel(raw: unknown): DiscoveredModel {
  const r = asRecord(raw);
  const caps = asRecord(r.capabilities);
  return {
    id: asString(r.id),
    displayName: asString(r.displayName),
    ownedBy: asString(r.ownedBy),
    capabilities: {
      contextWindow: asNumber(caps.contextWindow),
      maxOutputTokens: asNumber(caps.maxOutputTokens),
      supportsVision: asBool(caps.supportsVision),
      supportsTools: asBool(caps.supportsTools),
      reasoningLevels: asStringArray(caps.reasoningLevels),
      kind: asString(caps.kind),
    },
  };
}

export function decodeRoleBinding(raw: unknown): RoleBinding {
  const r = asRecord(raw);
  return {
    ownerId: asString(r.ownerId),
    role: asString(r.role),
    endpointId: asString(r.endpointId),
    modelId: asString(r.modelId),
    updatedAt: asString(r.updatedAt),
  };
}

export function decodeHandsCatalog(raw: unknown): HandsCatalog {
  const r = asRecord(raw);
  return {
    sandboxDrivers: asStringArray(r.sandboxDrivers),
    codingDrivers: asStringArray(r.codingDrivers),
  };
}

export function decodeMemoryFile(raw: unknown): MemoryFile {
  const r = asRecord(raw);
  return {
    path: asString(r.path),
    ownerId: asString(r.ownerId),
    agentId: asString(r.agentId),
    layer: asString(r.layer),
    content: asString(r.content),
    version: asNumber(r.version),
    updatedAt: asString(r.updatedAt),
  };
}

export function decodeScoredMemoryChunk(raw: unknown): ScoredMemoryChunk {
  const r = asRecord(raw);
  const c = asRecord(r.chunk);
  const chunk: MemoryChunk = {
    id: asString(c.id),
    filePath: asString(c.filePath),
    layer: asString(c.layer),
    chunkIndex: asNumber(c.chunkIndex),
    contextPrefix: asString(c.contextPrefix),
    content: asString(c.content),
    updatedAt: asString(c.updatedAt),
  };
  return {
    chunk,
    lexicalRank: asNumber(r.lexicalRank),
    vectorRank: asNumber(r.vectorRank),
    rrfScore: asNumber(r.rrfScore),
  };
}

export function decodePostMessageResponse(raw: unknown): PostMessageResponse {
  const r = asRecord(raw);
  return {
    turnId: asString(r.turnId),
    replayed: asBool(r.replayed),
    message: decodeMessage(r.message),
    cursor: asNumber(r.cursor),
  };
}

export function decodeBusinessEventEnvelope(raw: unknown): BusinessEventEnvelope {
  const r = asRecord(raw);
  return {
    cursor: asNumber(r.cursor),
    sessionId: asString(r.sessionId),
    eventType: asString(r.eventType),
    payloadJson: r.payloadJson ?? null,
    createdAt: asString(r.createdAt),
  };
}

export function textPart(value: string): ContentPart {
  return { kind: "text", text: value };
}

export function agentShape(agent: Pick<Agent, "id" | "name">): number {
  const key = agent.id.trim() || agent.name.trim();
  const bytes = new TextEncoder().encode(key);
  let hash = 2166136261 >>> 0;
  for (let i = 0; i < bytes.length; i++) {
    hash ^= bytes[i];
    hash = Math.imul(hash, 16777619) >>> 0;
  }
  return hash % 4;
}

export function agentMatchesQuery(agent: Agent, query: string, preview: string): boolean {
  const needle = query.trim().toLowerCase();
  if (!needle) return true;
  return (
    agent.name.toLowerCase().includes(needle) ||
    agent.defaultModelId.toLowerCase().includes(needle) ||
    preview.toLowerCase().includes(needle)
  );
}

export function isUserMessage(msg: Message): boolean {
  return msg.role === "user";
}

export function isStreamingMessage(msg: Message): boolean {
  return msg.role === "assistant" && msg.status === "streaming";
}

export function hasToolCalls(msg: Message): boolean {
  return msg.parts.some((p) => p.kind === "tool_call");
}

export function thinkingSummary(msg: Message): string {
  const parts: string[] = [];
  for (const part of msg.parts) {
    const summary = part.kind === "thinking" ? part.thinking?.summary.trim() : "";
    if (summary) parts.push(summary);
  }
  return parts.join("\n");
}

export function displayText(msg: Message): string {
  let out = "";
  for (const part of msg.parts) {
    if (part.kind === "text" && part.text) {
      if (out && !out.endsWith("\n") && !part.text.startsWith("\n")) {
        out += "\n\n";
      }
      out += part.text;
    }
  }
  const errText = formatErrorText(msg.error);
  if (errText) {
    out = out.trim() ? `${out}\n\n${errText}` : errText;
  }
  if (!out.trim() && msg.status === "canceled") {
    return "Generation canceled";
  }
  return out;
}

export function bubbleText(msg: Message): string {
  const text = displayText(msg);
  if (text.trim()) return text;
  if (isStreamingMessage(msg)) {
    if (thinkingSummary(msg)) return "Thinking…";
    if (hasToolCalls(msg)) return "Running tool…";
    return "Streaming…";
  }
  const toolNames = msg.parts
    .map((part) => (part.kind === "tool_call" ? (part.toolCall?.name.trim() ?? "") : ""))
    .filter(Boolean);
  if (toolNames.length > 0) {
    return `Requested ${toolNames.join(", ")}`;
  }
  const thinking = thinkingSummary(msg);
  if (thinking) return thinking;
  return "";
}

export function isVisibleInThread(msg: Message): boolean {
  if (msg.role === "user" || msg.role === "system") {
    return displayText(msg).trim().length > 0;
  }
  if (msg.role === "assistant") {
    return bubbleText(msg).trim().length > 0;
  }
  return false;
}

export function isActivityOnlyMessage(msg: Message): boolean {
  return !displayText(msg).trim() && (hasToolCalls(msg) || thinkingSummary(msg).length > 0);
}

export function formatActivityLabel(msg: Message): string {
  const counts: [string, number][] = [];
  for (const part of msg.parts) {
    if (part.kind === "tool_call" && part.toolCall) {
      const name = part.toolCall.name.trim();
      if (!name) continue;
      const existing = counts.find(([n]) => n === name);
      if (existing) existing[1] += 1;
      else counts.push([name, 1]);
    }
  }
  if (counts.length > 0) {
    const prefix = isStreamingMessage(msg) ? "Running" : "Ran";
    const summary = counts.map(([name, n]) => (n > 1 ? `${name} ×${n}` : name));
    return `${prefix} ${summary.join(", ")}`;
  }
  if (thinkingSummary(msg)) {
    return isStreamingMessage(msg) ? "Thinking…" : "Thought process";
  }
  return bubbleText(msg);
}

export function formatActivityDetail(msg: Message): string {
  const sections: string[] = [];
  const thinking = thinkingSummary(msg);
  if (thinking) sections.push(thinking);
  for (const part of msg.parts) {
    if (part.kind === "tool_call" && part.toolCall) {
      const args = part.toolCall.argumentsJson.trim();
      if (args) {
        sections.push(`${part.toolCall.name.trim()}: ${args}`);
      }
    }
  }
  return sections.join("\n\n");
}

export function sourceBadge(msg: Message): string | null {
  switch (msg.metadata.source) {
    case "timer_fired":
      return "Timer";
    case "approval_executed":
      return "Approved tool";
    case "hand_task_completed":
      return "Coding hand";
    default:
      return null;
  }
}

export function messageToolActivities(msg: Message): ToolActivitySummary[] {
  const items: ToolActivitySummary[] = [];
  const streaming = isStreamingMessage(msg);
  for (let idx = 0; idx < msg.parts.length; idx++) {
    const part = msg.parts[idx];
    if (part.kind === "thinking" && part.thinking?.summary.trim()) {
      items.push({
        id: `${msg.id}:thinking:${idx}`,
        kind: "thinking",
        title: "Thinking",
        status: streaming ? "streaming" : "complete",
        detail: part.thinking.summary.trim(),
        isError: false,
      });
    } else if (part.kind === "tool_call" && part.toolCall) {
      const tc = part.toolCall;
      const callKey = tc.callId || String(idx);
      items.push({
        id: `${msg.id}:call:${callKey}`,
        kind: "tool_call",
        title: tc.name.trim() || "tool_call",
        status: streaming ? "streaming" : "called",
        detail: tc.argumentsJson,
        isError: false,
      });
    } else if (part.kind === "tool_result" && part.toolResult) {
      const tr = part.toolResult;
      const callKey = tr.callId || String(idx);
      items.push({
        id: `${msg.id}:result:${callKey}`,
        kind: "tool_result",
        title: tr.name.trim() || "tool_result",
        status: tr.isError ? "error" : "completed",
        detail: tr.output,
        isError: tr.isError,
      });
    }
  }
  return items;
}

export function applyStreamDeltaToMessage(
  msg: Message,
  textDelta: string,
  thinkingDelta: string,
  toolCallId: string,
  toolArgsDelta: string,
): Message {
  const parts: ContentPart[] = msg.parts.map((p) => ({
    ...p,
    thinking: p.thinking ? { ...p.thinking } : p.thinking,
    toolCall: p.toolCall ? { ...p.toolCall } : p.toolCall,
    toolResult: p.toolResult ? { ...p.toolResult } : p.toolResult,
    image: p.image ? { ...p.image } : p.image,
  }));
  const next: Message = {
    ...msg,
    role: msg.role || "assistant",
    status: msg.status || "streaming",
    parts,
  };
  if (thinkingDelta) {
    const last = parts[parts.length - 1];
    if (last && last.kind === "thinking" && last.thinking) {
      last.thinking.summary += thinkingDelta;
    } else {
      parts.push({
        kind: "thinking",
        thinking: { summary: thinkingDelta, sourceDialect: "", upstreamModel: "" },
      });
    }
  }
  if (textDelta) {
    const last = parts[parts.length - 1];
    if (last && last.kind === "text") {
      last.text = (last.text ?? "") + textDelta;
    } else {
      parts.push(textPart(textDelta));
    }
  }
  if (toolCallId || toolArgsDelta) {
    let existing: ContentPart | undefined;
    for (let i = parts.length - 1; i >= 0; i--) {
      const p = parts[i];
      if (p.kind === "tool_call" && p.toolCall && (!toolCallId || p.toolCall.callId === toolCallId)) {
        existing = p;
        break;
      }
    }
    if (existing?.toolCall) {
      if (!existing.toolCall.callId && toolCallId) existing.toolCall.callId = toolCallId;
      existing.toolCall.argumentsJson += toolArgsDelta;
    } else {
      parts.push({
        kind: "tool_call",
        toolCall: { callId: toolCallId, name: "tool", argumentsJson: toolArgsDelta },
      });
    }
  }
  return next;
}

export function sessionActivities(messages: readonly Message[]): ToolActivitySummary[] {
  const resultsByCall = new Map<string, ToolResultPart>();
  for (const msg of messages) {
    for (const part of msg.parts) {
      if (part.kind === "tool_result" && part.toolResult?.callId) {
        resultsByCall.set(part.toolResult.callId, part.toolResult);
      }
    }
  }
  const pairedCalls = new Set<string>();
  const out: ToolActivitySummary[] = [];
  for (const msg of messages) {
    for (const item of messageToolActivities(msg)) {
      if (item.kind === "tool_call") {
        const callId = item.id.split(":call:")[1] ?? "";
        const tr = resultsByCall.get(callId);
        if (tr) {
          pairedCalls.add(callId);
          const status = tr.isError
            ? "error"
            : tr.output.includes("deferred_for_approval")
              ? "awaiting approval"
              : "completed";
          const detail = !item.detail.trim()
            ? tr.output
            : !tr.output.trim()
              ? item.detail
              : `Args: ${item.detail}\nResult: ${tr.output}`;
          out.push({
            id: item.id,
            kind: "tool",
            title: item.title,
            status,
            detail,
            isError: tr.isError,
          });
        } else {
          out.push(item);
        }
      } else if (item.kind === "tool_result") {
        const callId = item.id.split(":result:")[1] ?? "";
        if (!pairedCalls.has(callId)) out.push(item);
      } else {
        out.push(item);
      }
    }
  }
  return out;
}

export function isApprovalPending(approval: Approval): boolean {
  return approval.status === "pending";
}

export function canDecideApproval(approval: Approval): boolean {
  return (
    isApprovalPending(approval) &&
    !(approval.replacedBy?.trim()) &&
    (approval.actionSummary.trim().length > 0 || approval.toolName.trim().length > 0)
  );
}

function approvalStatusRank(status: string): number {
  switch (status) {
    case "pending":
      return 1;
    case "approved":
    case "rejected":
    case "invalidated":
      return 2;
    case "executed":
      return 3;
    default:
      return 0;
  }
}

export function isApprovalNewerThan(next: Approval, current: Approval): boolean {
  const nextNs = rfc3339Nanos(next.updatedAt);
  const prevNs = rfc3339Nanos(current.updatedAt);
  if (nextNs !== null && prevNs !== null && nextNs !== prevNs) {
    return nextNs > prevNs;
  }
  if (nextNs !== null && prevNs === null) return true;
  if (nextNs === null && prevNs !== null) return false;
  return approvalStatusRank(next.status) > approvalStatusRank(current.status);
}

export function discoveredModelLabel(model: DiscoveredModel): string {
  return model.displayName.trim() || model.id;
}

export function dialectTitle(dialect: string): string {
  switch (dialect) {
    case DIALECT_ANTHROPIC_MESSAGES:
      return "Anthropic Messages";
    case DIALECT_OPENAI_RESPONSES:
      return "OpenAI Responses";
    case DIALECT_OPENAI_CHAT:
      return "OpenAI Chat";
    default:
      return dialect;
  }
}

export function endpointDisplayName(ep: ModelEndpoint): string {
  if (ep.label.toLowerCase() === ep.id.toLowerCase()) return ep.label;
  return `${ep.label} (${ep.id})`;
}

export function envelopeIntoFrame(env: BusinessEventEnvelope): WsFrame {
  switch (env.eventType) {
    case "message.created":
    case "message.completed":
    case "message.canceled":
    case "message.error": {
      const message = decodeMessage(env.payloadJson);
      if (!message.sessionId) message.sessionId = env.sessionId;
      return {
        kind: "message",
        eventType: env.eventType,
        cursor: env.cursor,
        sessionId: env.sessionId,
        message,
      };
    }
    case "approval.requested":
    case "approval.updated": {
      const approval = decodeApproval(env.payloadJson);
      if (!approval.sessionId) approval.sessionId = env.sessionId;
      return {
        kind: "approval",
        eventType: env.eventType,
        cursor: env.cursor,
        sessionId: env.sessionId,
        approval,
      };
    }
    case "hand_task.updated": {
      const handTask = decodeHandTask(env.payloadJson);
      if (!handTask.sessionId) handTask.sessionId = env.sessionId;
      return {
        kind: "hand_task",
        cursor: env.cursor,
        sessionId: env.sessionId,
        handTask,
      };
    }
    default:
      return {
        kind: "unknown",
        eventType: env.eventType,
        cursor: env.cursor,
        sessionId: env.sessionId,
      };
  }
}

function requiredStr(obj: JsonRecord, keys: readonly string[]): string {
  for (const key of keys) {
    const val = obj[key];
    if (typeof val === "string" && val.length > 0) return val;
  }
  throw new Error(`missing ${keys.join(" or ")}`);
}

function optionalStr(obj: JsonRecord, keys: readonly string[]): string {
  for (const key of keys) {
    const val = obj[key];
    if (typeof val === "string") return val;
  }
  return "";
}

export function parseWsFrame(raw: string): WsFrame {
  const parsed = JSON.parse(raw) as unknown;
  const value = asRecord(parsed);
  if (value.payloadJson !== undefined && typeof value.eventType === "string") {
    return envelopeIntoFrame(decodeBusinessEventEnvelope(value));
  }
  const eventType = asString(value.type) || asString(value.eventType);
  const cursor = asNumber(value.cursor);
  const sessionId = optionalStr(value, ["sessionId", "session_id"]);

  switch (eventType) {
    case "subscribed":
      return { kind: "subscribed", sessionId };
    case "message.delta": {
      const messageId = requiredStr(value, ["messageId", "message_id"]);
      if (!sessionId) throw new Error("missing sessionId");
      return {
        kind: "message.delta",
        sessionId,
        messageId,
        textDelta: optionalStr(value, ["textDelta", "text", "delta"]),
        thinkingDelta: optionalStr(value, ["thinkingDelta"]),
        toolCallId: optionalStr(value, ["toolCallId"]),
        toolArgsDelta: optionalStr(value, ["toolArgsDelta"]),
      };
    }
    case "message.created":
    case "message.completed":
    case "message.canceled":
    case "message.error": {
      const target = value.message && typeof value.message === "object" ? value.message : value;
      const message = decodeMessage(target);
      if (!message.sessionId) message.sessionId = sessionId;
      return {
        kind: "message",
        eventType,
        cursor,
        sessionId: sessionId || message.sessionId,
        message,
      };
    }
    case "approval.requested":
    case "approval.updated": {
      const target = value.approval && typeof value.approval === "object" ? value.approval : value;
      const approval = decodeApproval(target);
      if (!approval.sessionId) approval.sessionId = sessionId;
      return {
        kind: "approval",
        eventType,
        cursor,
        sessionId: sessionId || approval.sessionId,
        approval,
      };
    }
    case "hand_task.updated": {
      const target = value.handTask && typeof value.handTask === "object" ? value.handTask : value;
      const handTask = decodeHandTask(target);
      if (!handTask.sessionId) handTask.sessionId = sessionId;
      return {
        kind: "hand_task",
        cursor,
        sessionId: sessionId || handTask.sessionId,
        handTask,
      };
    }
    case "error": {
      const target = value.error && typeof value.error === "object" ? value.error : value;
      return { kind: "error", error: decodeStoredError(target) };
    }
    default:
      return { kind: "unknown", eventType, cursor, sessionId };
  }
}

export function wsFrameCursor(frame: WsFrame): number | null {
  switch (frame.kind) {
    case "message":
    case "approval":
    case "hand_task":
    case "unknown":
      return frame.cursor > 0 ? frame.cursor : null;
    default:
      return null;
  }
}

export function wsFrameSessionId(frame: WsFrame): string | null {
  if (frame.kind === "error") return null;
  return frame.sessionId ? frame.sessionId : null;
}

export function threadEntryKey(entry: ThreadEntry): string {
  return entry.kind === "message" ? `msg:${entry.message.id}` : `approval:${entry.approval.id}`;
}

export function buildThreadEntries(messages: readonly Message[], approvals: readonly Approval[]): ThreadEntry[] {
  const byMessage = new Map<string, Approval[]>();
  const unmatched: Approval[] = [];
  const visibleIds = new Set<string>();
  for (const msg of messages) {
    if (isVisibleInThread(msg) && msg.id) visibleIds.add(msg.id);
  }
  for (const approval of approvals) {
    if (approval.messageId && visibleIds.has(approval.messageId)) {
      const bucket = byMessage.get(approval.messageId);
      if (bucket) bucket.push(approval);
      else byMessage.set(approval.messageId, [approval]);
    } else {
      unmatched.push(approval);
    }
  }
  const entries: ThreadEntry[] = [];
  for (const msg of messages) {
    if (!isVisibleInThread(msg)) continue;
    entries.push({ kind: "message", message: msg });
    const attached = byMessage.get(msg.id);
    if (attached) {
      byMessage.delete(msg.id);
      for (const approval of attached) {
        entries.push({ kind: "approval", approval });
      }
    }
  }
  for (const approval of unmatched) {
    entries.push({ kind: "approval", approval });
  }
  return entries;
}

export function normalizeBase(raw: string): string {
  let base = raw.trim().replace(/\/+$/, "");
  if (!(base.startsWith("http://") || base.startsWith("https://"))) {
    throw new Error("Server URL must start with http:// or https://");
  }
  if (base.endsWith("/v1")) {
    base = base.slice(0, -3).replace(/\/+$/, "");
  }
  const afterScheme = base.startsWith("https://") ? base.slice(8) : base.slice(7);
  if (!afterScheme.trim()) {
    throw new Error("Server URL is missing a host");
  }
  return base;
}

export function tryNormalizeBase(raw: string): string | null {
  try {
    return normalizeBase(raw);
  } catch {
    return null;
  }
}

export function serverHostLabel(serverUrl: string): string {
  const base = tryNormalizeBase(serverUrl);
  if (!base) return serverUrl.trim();
  return base.replace(/^https?:\/\//, "");
}

function extractHost(authority: string): string {
  const trimmed = authority.trim().toLowerCase();
  if (trimmed.startsWith("[")) {
    const close = trimmed.indexOf("]");
    if (close > 0) return trimmed.slice(1, close);
  }
  return trimmed.split(":")[0] ?? "";
}

function isLocalOrLanHost(host: string): boolean {
  if (
    !host ||
    host === "localhost" ||
    host === "::1" ||
    host === "0.0.0.0" ||
    host.endsWith(".localhost") ||
    host.endsWith(".local") ||
    host.endsWith(".lan")
  ) {
    return true;
  }
  const parts = host.split(".");
  if (parts.length === 4 && parts.every((p) => /^\d+$/.test(p))) {
    const octets = parts.map((p) => Number(p));
    if (octets.every((n) => n >= 0 && n <= 255)) {
      const [a, b] = octets;
      return (
        a === 127 ||
        a === 10 ||
        (a === 192 && b === 168) ||
        (a === 172 && b >= 16 && b <= 31) ||
        (a === 169 && b === 254)
      );
    }
  }
  return false;
}

export function serverConnectionBadge(serverUrl: string, connected: boolean): ConnectionBadge {
  if (!connected) return "Disconnected";
  const base = tryNormalizeBase(serverUrl);
  if (!base) return "Disconnected";
  if (!base.startsWith("https://")) return "Local server";
  const authority = base.slice(8).split("/")[0] ?? "";
  return isLocalOrLanHost(extractHost(authority)) ? "Local server" : "Cloud";
}

export function endpoint(base: string, path: string): string {
  return `${normalizeBase(base)}${path}`;
}

export function endpointQuery(base: string, path: string, pairs: readonly [string, string][]): string {
  const root = endpoint(base, path);
  if (pairs.length === 0) return root;
  const query = pairs.map(([k, v]) => `${encodeURIComponent(k)}=${encodeURIComponent(v)}`).join("&");
  return `${root}?${query}`;
}

export function eventsUrl(base: string): string {
  const http = endpoint(base, "/v1/events");
  if (http.startsWith("https://")) return `wss://${http.slice(8)}`;
  if (http.startsWith("http://")) return `ws://${http.slice(7)}`;
  throw new Error("Server URL must start with http:// or https://");
}

export function explainHttp(status: number, body: string): string {
  try {
    const parsed = JSON.parse(body) as unknown;
    const rec = asRecord(parsed);
    if (rec.error && typeof rec.error === "object") {
      const text = formatErrorText(decodeStoredError(rec.error));
      if (text) return text;
    }
  } catch {
    // fall through to plain body
  }
  const trimmed = body.trim();
  return trimmed ? `HTTP ${status}: ${trimmed}` : `HTTP ${status}`;
}

export function parseJson(body: string): unknown {
  if (!body.trim()) return null;
  try {
    return JSON.parse(body);
  } catch (err) {
    throw new Error(`invalid JSON response: ${err instanceof Error ? err.message : String(err)}`);
  }
}

export function parseList<T>(value: unknown, key: string, decode: (item: unknown) => T): T[] {
  if (Array.isArray(value)) return value.map(decode);
  const rec = asRecord(value);
  if (Array.isArray(rec[key])) return (rec[key] as unknown[]).map(decode);
  if (Array.isArray(rec.items)) return (rec.items as unknown[]).map(decode);
  throw new Error(`expected list ${key}`);
}

export function parseNested<T>(value: unknown, key: string, decode: (item: unknown) => T): T {
  const rec = asRecord(value);
  const target = rec[key] && typeof rec[key] === "object" && !Array.isArray(rec[key]) ? rec[key] : value;
  return decode(target);
}

export function parseSnapshot(value: unknown): SessionSnapshot {
  const rec = asRecord(value);
  const session = decodeSession(rec.session);
  let highWater = asNumber(rec.highWater);
  if (highWater === 0 && session.highWater > 0) highWater = session.highWater;
  const messages = Array.isArray(rec.messages) ? rec.messages.map(decodeMessage) : [];
  sortMessages(messages);
  return {
    session,
    highWater,
    messages,
    approvals: Array.isArray(rec.approvals) ? rec.approvals.map(decodeApproval) : [],
    handTasks: Array.isArray(rec.handTasks) ? rec.handTasks.map(decodeHandTask) : [],
    timers: Array.isArray(rec.timers) ? rec.timers.map(decodeTimer) : [],
  };
}

export function sortMessages(messages: Message[]): Message[] {
  messages.sort((a, b) => {
    const aUnseq = a.seq > 0 ? 0 : 1;
    const bUnseq = b.seq > 0 ? 0 : 1;
    if (aUnseq !== bUnseq) return aUnseq - bUnseq;
    return aUnseq === 0 ? a.seq - b.seq : 0;
  });
  return messages;
}

export function replaceTranscript(snapshot: readonly Message[]): Message[] {
  const next = [...snapshot];
  sortMessages(next);
  return next;
}

export function eventInsideSnapshot(cursor: number, highWater: number): boolean {
  return cursor > 0 && cursor <= highWater;
}

export function coveredByHighWater(frame: WsFrame, highWater: number): boolean {
  const cursor = wsFrameCursor(frame);
  return cursor !== null && eventInsideSnapshot(cursor, highWater);
}

export function messageSummary(content: string): string {
  const lines = content.split("\n");
  let lastNonEmpty = "";
  for (let i = lines.length - 1; i >= 0; i--) {
    if (lines[i].trim()) {
      lastNonEmpty = lines[i];
      break;
    }
  }
  const flat = lastNonEmpty.trim().split(/\s+/).filter(Boolean).join(" ");
  if (!flat) return "No messages yet";
  const chars = Array.from(flat);
  if (chars.length > 72) return `${chars.slice(0, 72).join("")}…`;
  return flat;
}

export function transcriptSummary(messages: readonly Message[]): string {
  for (let i = messages.length - 1; i >= 0; i--) {
    const msg = messages[i];
    if (msg.role !== "user" && msg.role !== "assistant") continue;
    const text = displayText(msg);
    if (text.trim()) return messageSummary(text);
  }
  return "No messages yet";
}

export function slugifyIdentifier(raw: string, fallback: string): string {
  let slug = "";
  let lastDash = false;
  for (const ch of raw.trim()) {
    if (/[a-zA-Z0-9]/.test(ch)) {
      slug += ch.toLowerCase();
      lastDash = false;
    } else if (slug && !lastDash) {
      slug += "-";
      lastDash = true;
    }
  }
  const trimmed = slug.replace(/^-+|-+$/g, "");
  return trimmed || fallback;
}

const RFC3339_RE = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(?:\.(\d{1,9}))?(Z|z|[+-]\d{2}:\d{2})$/;

export function rfc3339Nanos(value: string): bigint | null {
  const match = RFC3339_RE.exec(value.trim());
  if (!match) return null;
  const year = Number(match[1]);
  const month = Number(match[2]);
  const day = Number(match[3]);
  const hour = Number(match[4]);
  const minute = Number(match[5]);
  const second = Number(match[6]);
  if (month < 1 || month > 12 || day < 1 || day > 31 || hour > 23 || minute > 59 || second > 60) {
    return null;
  }
  let nanos = 0n;
  if (match[7]) {
    nanos = BigInt(match[7].padEnd(9, "0"));
  }
  let offsetSecs = 0;
  const tz = match[8];
  if (tz !== "Z" && tz !== "z") {
    const sign = tz[0] === "-" ? -1 : 1;
    const tzH = Number(tz.slice(1, 3));
    const tzM = Number(tz.slice(4, 6));
    if (tzH > 23 || tzM > 59) return null;
    offsetSecs = sign * (tzH * 3600 + tzM * 60);
  }
  const days = daysFromCivil(year, month, day);
  const secs = BigInt(days) * 86400n + BigInt(hour * 3600 + minute * 60 + second - offsetSecs);
  return secs * 1_000_000_000n + nanos;
}

function daysFromCivil(year: number, month: number, day: number): number {
  const y = month <= 2 ? year - 1 : year;
  const era = Math.floor((y >= 0 ? y : y - 399) / 400);
  const yoe = y - era * 400;
  const doy = Math.floor((153 * (month > 2 ? month - 3 : month + 9) + 2) / 5) + day - 1;
  const doe = yoe * 365 + Math.floor(yoe / 4) - Math.floor(yoe / 100) + doy;
  return era * 146097 + doe - 719468;
}
