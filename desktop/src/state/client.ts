import { connect, type WebSocketConnection } from "websocket";
import {
  decodeAgent,
  decodeApproval,
  decodeBusinessEventEnvelope,
  decodeDiscoveredModel,
  decodeHandsCatalog,
  decodeHealth,
  decodeMemoryFile,
  decodeModelEndpoint,
  decodePostMessageResponse,
  decodeRoleBinding,
  decodeScoredMemoryChunk,
  decodeSession,
  decodeTimer,
  endpoint,
  endpointQuery,
  eventsUrl,
  explainHttp,
  parseJson,
  parseList,
  parseNested,
  parseSnapshot,
  parseWsFrame,
} from "./protocol";
import type {
  Agent,
  AgentWriteRequest,
  Approval,
  CreateModelEndpointRequest,
  CreateTimerRequest,
  DiscoveredModel,
  EventsReplay,
  HandsCatalog,
  Health,
  MemoryFile,
  ModelEndpoint,
  PostMessageResponse,
  RoleBinding,
  ScoredMemoryChunk,
  Session,
  SessionSnapshot,
  Timer,
  WsFrame,
} from "./types";

export interface SocketLike {
  write(data: string | Uint8Array): Promise<void>;
  read(): Promise<string | Uint8Array | null>;
  close(code?: number | null, reason?: string | null): Promise<void>;
}

export type SocketConnector = (
  url: string,
  options?: { headers?: Record<string, string> },
) => Promise<SocketLike>;

export interface WsHandle {
  subscribe(sessionId: string): void;
  close(): void;
}

export interface WsCallbacks {
  onOpen(): void;
  onFrame(frame: WsFrame): void;
  onClosed(reason: string): void;
}

function errorMessage(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

async function rawRequest(
  method: string,
  url: string,
  authToken: string,
  body?: unknown,
  extraHeaders?: Record<string, string>,
): Promise<{ status: number; text: string }> {
  const headers: Record<string, string> = {
    Accept: "application/json",
    "Content-Type": "application/json",
    ...extraHeaders,
  };
  const trimmed = authToken.trim();
  if (trimmed) {
    headers.Authorization = `Bearer ${trimmed}`;
  }
  const init: RequestInit = { method, headers };
  if (body !== undefined) {
    init.body = JSON.stringify(body);
  }
  const response = await fetch(url, init);
  const text = await response.text();
  return { status: response.status, text };
}

async function getJson(url: string, authToken: string): Promise<unknown> {
  const { status, text } = await rawRequest("GET", url, authToken);
  if (status < 200 || status >= 300) {
    throw new Error(explainHttp(status, text));
  }
  return parseJson(text);
}

async function sendJson(
  method: string,
  url: string,
  authToken: string,
  body: unknown,
  extraHeaders?: Record<string, string>,
): Promise<unknown> {
  const { status, text } = await rawRequest(method, url, authToken, body, extraHeaders);
  if (status < 200 || status >= 300) {
    throw new Error(explainHttp(status, text));
  }
  return parseJson(text);
}

export async function health(base: string, authToken: string): Promise<Health> {
  const value = await getJson(endpoint(base, "/v1/health"), authToken);
  return decodeHealth(value);
}

export async function getHands(base: string, authToken: string): Promise<HandsCatalog> {
  const value = await getJson(endpoint(base, "/v1/hands"), authToken);
  return decodeHandsCatalog(value);
}

export async function putSecret(
  base: string,
  authToken: string,
  secretId: string,
  secretValue: string,
): Promise<void> {
  await sendJson("PUT", endpoint(base, `/v1/secrets/${encodeURIComponent(secretId)}`), authToken, {
    value: secretValue,
  });
}

export async function listModelEndpoints(base: string, authToken: string): Promise<ModelEndpoint[]> {
  const value = await getJson(endpoint(base, "/v1/model-endpoints"), authToken);
  return parseList(value, "endpoints", decodeModelEndpoint);
}

export async function createModelEndpoint(
  base: string,
  authToken: string,
  req: CreateModelEndpointRequest,
): Promise<ModelEndpoint> {
  const payload: Record<string, unknown> = {
    label: req.label,
    dialect: req.dialect,
    baseUrl: req.baseUrl,
    allowPlainHttp: req.allowPlainHttp,
  };
  if (req.id) payload.id = req.id;
  if (req.apiKeySecretId) payload.apiKeySecretId = req.apiKeySecretId;
  if (req.sessionHeaderName) payload.sessionHeaderName = req.sessionHeaderName;
  const value = await sendJson("POST", endpoint(base, "/v1/model-endpoints"), authToken, payload);
  return parseNested(value, "endpoint", decodeModelEndpoint);
}

export async function deleteModelEndpoint(
  base: string,
  authToken: string,
  endpointId: string,
): Promise<void> {
  const { status, text } = await rawRequest(
    "DELETE",
    endpoint(base, `/v1/model-endpoints/${encodeURIComponent(endpointId)}`),
    authToken,
  );
  if (status < 200 || status >= 300) {
    throw new Error(explainHttp(status, text));
  }
}

export async function listEndpointModels(
  base: string,
  authToken: string,
  endpointId: string,
): Promise<DiscoveredModel[]> {
  const value = await getJson(
    endpoint(base, `/v1/model-endpoints/${encodeURIComponent(endpointId)}/models`),
    authToken,
  );
  return parseList(value, "models", decodeDiscoveredModel);
}

export async function getRoleBindings(base: string, authToken: string): Promise<RoleBinding[]> {
  const value = await getJson(endpoint(base, "/v1/role-bindings"), authToken);
  return parseList(value, "bindings", decodeRoleBinding);
}

export async function putRoleBinding(
  base: string,
  authToken: string,
  role: string,
  endpointId: string,
  modelId: string,
): Promise<RoleBinding> {
  const value = await sendJson(
    "PUT",
    endpoint(base, `/v1/role-bindings/${encodeURIComponent(role)}`),
    authToken,
    { endpointId, modelId },
  );
  return parseNested(value, "binding", decodeRoleBinding);
}

export async function listAgents(base: string, authToken: string): Promise<Agent[]> {
  const value = await getJson(endpoint(base, "/v1/agents"), authToken);
  return parseList(value, "agents", decodeAgent);
}

export async function createAgent(
  base: string,
  authToken: string,
  req: AgentWriteRequest,
): Promise<Agent> {
  const value = await sendJson("POST", endpoint(base, "/v1/agents"), authToken, req);
  const agent = parseNested(value, "agent", decodeAgent);
  if (!agent.id) throw new Error("server returned agent without id");
  return agent;
}

export async function patchAgent(
  base: string,
  authToken: string,
  id: string,
  req: AgentWriteRequest,
): Promise<Agent> {
  const value = await sendJson(
    "PATCH",
    endpoint(base, `/v1/agents/${encodeURIComponent(id)}`),
    authToken,
    req,
  );
  const agent = parseNested(value, "agent", decodeAgent);
  if (!agent.id) throw new Error("server returned agent without id");
  return agent;
}

export async function openConversation(
  base: string,
  authToken: string,
  agentId: string,
): Promise<Session> {
  const value = await sendJson(
    "POST",
    endpoint(base, `/v1/agents/${encodeURIComponent(agentId)}/conversation`),
    authToken,
    {},
  );
  const session = parseNested(value, "session", decodeSession);
  if (!session.id) throw new Error("server returned session without id");
  return session;
}

export async function getSession(
  base: string,
  authToken: string,
  sessionId: string,
): Promise<Session> {
  const value = await getJson(endpoint(base, `/v1/sessions/${encodeURIComponent(sessionId)}`), authToken);
  return parseNested(value, "session", decodeSession);
}

export async function postMessage(
  base: string,
  authToken: string,
  sessionId: string,
  content: string,
  idempotencyKey: string,
): Promise<PostMessageResponse> {
  const value = await sendJson(
    "POST",
    endpoint(base, `/v1/sessions/${encodeURIComponent(sessionId)}/messages`),
    authToken,
    { content },
    { "Idempotency-Key": idempotencyKey },
  );
  return decodePostMessageResponse(value);
}

export async function cancelSession(
  base: string,
  authToken: string,
  sessionId: string,
): Promise<boolean> {
  const value = await sendJson(
    "POST",
    endpoint(base, `/v1/sessions/${encodeURIComponent(sessionId)}/cancel`),
    authToken,
    {},
  );
  return Boolean(value && typeof value === "object" && (value as { canceled?: unknown }).canceled);
}

export async function getSnapshot(
  base: string,
  authToken: string,
  sessionId: string,
): Promise<SessionSnapshot> {
  const value = await getJson(
    endpoint(base, `/v1/sessions/${encodeURIComponent(sessionId)}/snapshot`),
    authToken,
  );
  return parseSnapshot(value);
}

export async function listSessionEvents(
  base: string,
  authToken: string,
  sessionId: string,
  after: number,
): Promise<EventsReplay> {
  const url = endpointQuery(base, `/v1/sessions/${encodeURIComponent(sessionId)}/events`, [
    ["after", String(after)],
  ]);
  const { status, text } = await rawRequest("GET", url, authToken);
  const value = parseJson(text);
  if (status === 410 || status === 400) {
    if (value && typeof value === "object" && "snapshot" in value && (value as { snapshot?: unknown }).snapshot) {
      return {
        kind: "expired",
        snapshot: parseSnapshot((value as { snapshot: unknown }).snapshot),
      };
    }
    throw new Error(explainHttp(status, text));
  }
  if (status < 200 || status >= 300) {
    throw new Error(explainHttp(status, text));
  }
  const events = parseList(value, "events", decodeBusinessEventEnvelope);
  const rawHigh =
    value && typeof value === "object" && typeof (value as { highWater?: unknown }).highWater === "number"
      ? (value as { highWater: number }).highWater
      : events.length > 0
        ? events[events.length - 1].cursor
        : after;
  return { kind: "events", events, highWater: rawHigh };
}

export async function listApprovals(
  base: string,
  authToken: string,
  sessionId: string,
): Promise<Approval[]> {
  const value = await getJson(
    endpoint(base, `/v1/sessions/${encodeURIComponent(sessionId)}/approvals`),
    authToken,
  );
  return parseList(value, "approvals", decodeApproval);
}

export async function decideApproval(
  base: string,
  authToken: string,
  approvalId: string,
  decision: string,
): Promise<Approval> {
  const value = await sendJson(
    "POST",
    endpoint(base, `/v1/approvals/${encodeURIComponent(approvalId)}/decision`),
    authToken,
    { decision },
  );
  const approval = parseNested(value, "approval", decodeApproval);
  if (!approval.id) throw new Error("server returned approval without id");
  return approval;
}

export async function listTimers(
  base: string,
  authToken: string,
  sessionId: string,
): Promise<Timer[]> {
  const value = await getJson(
    endpoint(base, `/v1/sessions/${encodeURIComponent(sessionId)}/timers`),
    authToken,
  );
  return parseList(value, "timers", decodeTimer);
}

export async function createTimer(
  base: string,
  authToken: string,
  sessionId: string,
  req: CreateTimerRequest,
): Promise<Timer> {
  const payload: Record<string, unknown> = {
    name: req.name,
    prompt: req.prompt,
  };
  if (req.cronExpr) payload.cronExpr = req.cronExpr;
  if (req.delaySeconds && req.delaySeconds > 0) payload.delaySeconds = req.delaySeconds;
  const value = await sendJson(
    "POST",
    endpoint(base, `/v1/sessions/${encodeURIComponent(sessionId)}/timers`),
    authToken,
    payload,
  );
  return parseNested(value, "timer", decodeTimer);
}

export async function deleteTimer(base: string, authToken: string, timerId: string): Promise<void> {
  const { status, text } = await rawRequest(
    "DELETE",
    endpoint(base, `/v1/timers/${encodeURIComponent(timerId)}`),
    authToken,
  );
  if (status < 200 || status >= 300) {
    throw new Error(explainHttp(status, text));
  }
}

export async function listMemories(
  base: string,
  authToken: string,
  agentId: string,
  layer?: string,
): Promise<MemoryFile[]> {
  const trimmedLayer = layer?.trim();
  const path = `/v1/agents/${encodeURIComponent(agentId)}/memories`;
  const url = trimmedLayer ? endpointQuery(base, path, [["layer", trimmedLayer]]) : endpoint(base, path);
  const value = await getJson(url, authToken);
  return parseList(value, "files", decodeMemoryFile);
}

export async function putMemory(
  base: string,
  authToken: string,
  agentId: string,
  path: string,
  layer: string,
  content: string,
): Promise<MemoryFile> {
  const value = await sendJson(
    "PUT",
    endpoint(base, `/v1/agents/${encodeURIComponent(agentId)}/memories`),
    authToken,
    { path, layer, content },
  );
  return decodeMemoryFile(value);
}

export async function searchMemories(
  base: string,
  authToken: string,
  agentId: string,
  query: string,
  limit: number,
): Promise<ScoredMemoryChunk[]> {
  const value = await sendJson(
    "POST",
    endpoint(base, `/v1/agents/${encodeURIComponent(agentId)}/memories/search`),
    authToken,
    { query, limit },
  );
  return parseList(value, "results", decodeScoredMemoryChunk);
}

const defaultConnector: SocketConnector = (url, options): Promise<WebSocketConnection> =>
  connect(url, options);

/**
 * Connects to `/v1/events` using NSH's explicit `websocket` module so native hosts send
 * `Authorization: Bearer <token>` on the upgrade request without placing credentials in the URL.
 */
export function driveSocket(
  base: string,
  authToken: string,
  callbacks: WsCallbacks,
  connector: SocketConnector = defaultConnector,
): WsHandle {
  let closed = false;
  let pendingSession: string | null = null;
  let socket: SocketLike | null = null;
  let writeChain = Promise.resolve();
  const decoder = new TextDecoder();

  const finish = (reason: string) => {
    if (closed) return;
    closed = true;
    const active = socket;
    socket = null;
    if (active) {
      void active.close(1000, "client closed").catch(() => {});
    }
    callbacks.onClosed(reason);
  };

  const enqueueSubscribe = (sessionId: string) => {
    if (closed) return;
    if (!socket) {
      pendingSession = sessionId;
      return;
    }
    const body = JSON.stringify({ type: "subscribe", sessionId });
    const active = socket;
    writeChain = writeChain.then(async () => {
      if (closed || socket !== active) return;
      try {
        await active.write(body);
      } catch {
        finish("socket write failed");
      }
    });
  };

  void (async () => {
    let url: string;
    try {
      url = eventsUrl(base);
    } catch (err) {
      finish(errorMessage(err));
      return;
    }
    const headers: Record<string, string> = {};
    const trimmed = authToken.trim();
    if (trimmed) {
      headers.Authorization = `Bearer ${trimmed}`;
    }

    let conn: SocketLike;
    try {
      conn = await connector(url, Object.keys(headers).length > 0 ? { headers } : undefined);
    } catch (err) {
      finish(errorMessage(err));
      return;
    }
    if (closed) {
      void conn.close(1000, "stopped").catch(() => {});
      return;
    }
    socket = conn;
    callbacks.onOpen();
    if (pendingSession) {
      const next = pendingSession;
      pendingSession = null;
      enqueueSubscribe(next);
    }

    try {
      while (!closed) {
        const chunk = await conn.read();
        if (closed) break;
        if (chunk === null) {
          finish("connection closed");
          return;
        }
        const text = typeof chunk === "string" ? chunk : decoder.decode(chunk);
        try {
          const frame = parseWsFrame(text);
          callbacks.onFrame(frame);
        } catch {
          // Ignore malformed non-protocol frames without dropping the stream.
        }
      }
    } catch (err) {
      finish(errorMessage(err));
    }
  })();

  return {
    subscribe(sessionId: string) {
      enqueueSubscribe(sessionId);
    },
    close() {
      finish("stopped");
    },
  };
}
