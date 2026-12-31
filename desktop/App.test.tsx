import { describe, expect, open, test } from "nsh/test";

const BASE = "http://127.0.0.1:18080";
const CLOUD = "https://api.philo.test";

interface MockServerState {
  agents: Array<{
    id: string;
    ownerId: string;
    name: string;
    instructions: string;
    defaultModelId: string;
    sandboxDriver: string;
    codingDriver: string;
    createdAt: string;
    updatedAt: string;
  }>;
  messages: Record<string, Array<Record<string, unknown>>>;
  approvals: Record<string, Array<Record<string, unknown>>>;
  timers: Record<string, Array<Record<string, unknown>>>;
  memories: Record<string, Array<Record<string, unknown>>>;
  endpoints: Array<Record<string, unknown>>;
  bindings: Array<Record<string, unknown>>;
  secrets: Record<string, string>;
  postedMessages: Array<Record<string, unknown>>;
  approvalDecisions: Array<{ id: string; decision: string }>;
}

function makeMockState(overrides: Partial<MockServerState> = {}): MockServerState {
  return {
    agents: [
      {
        id: "agent-1",
        ownerId: "owner-1",
        name: "Philo Assistant",
        instructions: "Help the owner cleanly",
        defaultModelId: "gpt-5.4",
        sandboxDriver: "local",
        codingDriver: "codex",
        createdAt: "2026-01-01T00:00:00Z",
        updatedAt: "2026-01-01T00:00:00Z",
      },
      {
        id: "agent-2",
        ownerId: "owner-1",
        name: "Research Scout",
        instructions: "Investigate codebases",
        defaultModelId: "claude-sonnet-4",
        sandboxDriver: "docker",
        codingDriver: "claude-code",
        createdAt: "2026-01-01T00:01:00Z",
        updatedAt: "2026-01-01T00:01:00Z",
      },
    ],
    messages: {
      "sess-agent-1": [
        {
          id: "m1",
          sessionId: "sess-agent-1",
          ownerId: "owner-1",
          turnId: "t1",
          role: "user",
          status: "completed",
          seq: 1,
          createdAt: "2026-01-01T00:02:00Z",
          updatedAt: "2026-01-01T00:02:00Z",
          parts: [{ kind: "text", text: "Hello Philo" }],
        },
        {
          id: "m2",
          sessionId: "sess-agent-1",
          ownerId: "owner-1",
          turnId: "t1",
          role: "assistant",
          status: "completed",
          seq: 2,
          createdAt: "2026-01-01T00:02:01Z",
          updatedAt: "2026-01-01T00:02:01Z",
          parts: [{ kind: "text", text: "Hello! Ready to help." }],
        },
      ],
      "sess-agent-2": [],
    },
    approvals: {
      "sess-agent-1": [],
      "sess-agent-2": [],
    },
    timers: {
      "sess-agent-1": [],
      "sess-agent-2": [],
    },
    memories: {
      "agent-1": [
        {
          path: "/memories/notes.md",
          ownerId: "owner-1",
          agentId: "agent-1",
          layer: "working",
          content: "Remember to run tests.",
          version: 1,
          updatedAt: "2026-01-01T00:00:00Z",
        },
      ],
      "agent-2": [],
    },
    endpoints: [
      {
        id: "ep-main",
        ownerId: "owner-1",
        label: "OpenAI Main",
        dialect: "openai-responses",
        baseUrl: "https://api.openai.com/v1",
        apiKeySecretId: "secret-ep-main",
        staticHeaders: {},
        sessionHeaderName: "",
        allowPlainHttp: false,
        createdAt: "2026-01-01T00:00:00Z",
        updatedAt: "2026-01-01T00:00:00Z",
      },
    ],
    bindings: [
      {
        ownerId: "owner-1",
        role: "brain.primary",
        endpointId: "ep-main",
        modelId: "gpt-5.4",
        updatedAt: "2026-01-01T00:00:00Z",
      },
    ],
    secrets: {},
    postedMessages: [],
    approvalDecisions: [],
    ...overrides,
  };
}

function buildNetwork(base: string, state: MockServerState) {
  let idSeq = 100;
  return {
    [`GET ${base}/v1/health`]: () => ({ body: { status: "ok", driver: "sqlite" } }),
    [`GET ${base}/v1/hands`]: () => ({
      body: { sandboxDrivers: ["local", "docker"], codingDrivers: ["codex", "claude-code"] },
    }),
    [`GET ${base}/v1/model-endpoints`]: () => ({ body: { endpoints: state.endpoints } }),
    [`POST ${base}/v1/model-endpoints`]: (req: { body?: string | null }) => {
      const p = JSON.parse(req.body ?? "{}");
      const ep = {
        id: p.id || `ep-${++idSeq}`,
        ownerId: "owner-1",
        label: p.label ?? "",
        dialect: p.dialect ?? "openai-responses",
        baseUrl: p.baseUrl ?? "",
        apiKeySecretId: p.apiKeySecretId ?? "",
        staticHeaders: {},
        sessionHeaderName: p.sessionHeaderName ?? "",
        allowPlainHttp: Boolean(p.allowPlainHttp),
        createdAt: "2026-01-01T00:00:00Z",
        updatedAt: "2026-01-01T00:00:00Z",
      };
      const idx = state.endpoints.findIndex((x) => x.id === ep.id);
      if (idx >= 0) state.endpoints[idx] = ep;
      else state.endpoints.push(ep);
      return { body: { endpoint: ep } };
    },
    [`DELETE ${base}/v1/model-endpoints/*`]: (req: { url: string }) => {
      const epId = decodeURIComponent(req.url.split("/").pop() ?? "");
      state.endpoints = state.endpoints.filter((x) => x.id !== epId);
      return { status: 204, body: "" };
    },
    [`GET ${base}/v1/model-endpoints/*/models`]: () => ({
      body: {
        models: [
          {
            id: "gpt-5.4",
            displayName: "GPT-5.4",
            ownedBy: "openai",
            capabilities: { supportsTools: true, reasoningLevels: ["high"] },
          },
          {
            id: "gpt-5.4-mini",
            displayName: "GPT-5.4 Mini",
            ownedBy: "openai",
            capabilities: { supportsTools: true, reasoningLevels: [] },
          },
        ],
      },
    }),
    [`PUT ${base}/v1/secrets/*`]: (req: { url: string; body?: string | null }) => {
      const secretId = decodeURIComponent(req.url.split("/").pop() ?? "");
      const p = JSON.parse(req.body ?? "{}");
      state.secrets[secretId] = String(p.value ?? "");
      return { body: { ok: true } };
    },
    [`GET ${base}/v1/role-bindings`]: () => ({ body: { bindings: state.bindings } }),
    [`PUT ${base}/v1/role-bindings/*`]: (req: { url: string; body?: string | null }) => {
      const role = decodeURIComponent(req.url.split("/").pop() ?? "");
      const p = JSON.parse(req.body ?? "{}");
      const binding = {
        ownerId: "owner-1",
        role,
        endpointId: p.endpointId,
        modelId: p.modelId,
        updatedAt: "2026-01-01T00:05:00Z",
      };
      const idx = state.bindings.findIndex((b) => b.role === role);
      if (idx >= 0) state.bindings[idx] = binding;
      else state.bindings.push(binding);
      return { body: { binding } };
    },
    [`GET ${base}/v1/agents`]: () => ({ body: { agents: state.agents } }),
    [`POST ${base}/v1/agents`]: (req: { body?: string | null }) => {
      const p = JSON.parse(req.body ?? "{}");
      const agent = {
        id: `agent-${++idSeq}`,
        ownerId: "owner-1",
        name: p.name ?? "Unnamed",
        instructions: p.instructions ?? "",
        defaultModelId: p.defaultModelId ?? "",
        sandboxDriver: p.sandboxDriver ?? "",
        codingDriver: p.codingDriver ?? "",
        createdAt: "2026-01-01T00:03:00Z",
        updatedAt: "2026-01-01T00:03:00Z",
      };
      state.agents.push(agent);
      state.messages[`sess-${agent.id}`] = [];
      state.approvals[`sess-${agent.id}`] = [];
      state.timers[`sess-${agent.id}`] = [];
      state.memories[agent.id] = [];
      return { body: { agent } };
    },
    [`PATCH ${base}/v1/agents/*`]: (req: { url: string; body?: string | null }) => {
      const id = decodeURIComponent(req.url.split("/").pop() ?? "");
      const p = JSON.parse(req.body ?? "{}");
      const idx = state.agents.findIndex((a) => a.id === id);
      const updated = { ...state.agents[idx], ...p, updatedAt: "2026-01-01T00:04:00Z" };
      state.agents[idx] = updated;
      return { body: { agent: updated } };
    },
    [`POST ${base}/v1/agents/*/conversation`]: (req: { url: string }) => {
      const parts = req.url.split("/");
      const agentId = decodeURIComponent(parts[parts.length - 2] ?? "");
      return {
        body: {
          session: {
            id: `sess-${agentId}`,
            ownerId: "owner-1",
            agentId,
            isDefault: true,
            taints: [],
            activeCheckpointSeq: 0,
            highWater: 10,
            createdAt: "2026-01-01T00:00:00Z",
            updatedAt: "2026-01-01T00:02:01Z",
          },
        },
      };
    },
    [`GET ${base}/v1/sessions/*/snapshot`]: (req: { url: string }) => {
      const parts = req.url.split("/");
      const sessionId = decodeURIComponent(parts[parts.length - 2] ?? "");
      const agentId = sessionId.replace(/^sess-/, "");
      const msgs = state.messages[sessionId] ?? [];
      return {
        body: {
          session: {
            id: sessionId,
            ownerId: "owner-1",
            agentId,
            isDefault: true,
            taints: [],
            activeCheckpointSeq: 0,
            highWater: 10,
            createdAt: "2026-01-01T00:00:00Z",
            updatedAt: "2026-01-01T00:02:01Z",
          },
          highWater: 10,
          messages: msgs,
          approvals: state.approvals[sessionId] ?? [],
          handTasks: [],
          timers: state.timers[sessionId] ?? [],
        },
      };
    },
    [`GET ${base}/v1/sessions/*/events*`]: () => ({
      body: { events: [], highWater: 10 },
    }),
    [`POST ${base}/v1/sessions/*/messages`]: (req: { url: string; body?: string | null }) => {
      const parts = req.url.split("/");
      const sessionId = decodeURIComponent(parts[parts.length - 2] ?? "");
      const p = JSON.parse(req.body ?? "{}");
      state.postedMessages.push({ sessionId, ...p });
      const msgs = state.messages[sessionId] ?? [];
      const userMsg = {
        id: `m-${++idSeq}`,
        sessionId,
        ownerId: "owner-1",
        turnId: `turn-${idSeq}`,
        role: "user",
        status: "completed",
        seq: msgs.length + 1,
        createdAt: "2026-01-01T00:10:00Z",
        updatedAt: "2026-01-01T00:10:00Z",
        parts: [{ kind: "text", text: p.content ?? "" }],
      };
      msgs.push(userMsg);
      state.messages[sessionId] = msgs;
      return { body: { turnId: userMsg.turnId, replayed: false, message: userMsg, cursor: 11 } };
    },
    [`POST ${base}/v1/approvals/*/decision`]: (req: { url: string; body?: string | null }) => {
      const parts = req.url.split("/");
      const id = decodeURIComponent(parts[parts.length - 2] ?? "");
      const p = JSON.parse(req.body ?? "{}");
      state.approvalDecisions.push({ id, decision: p.decision });
      for (const sid of Object.keys(state.approvals)) {
        const found = state.approvals[sid].find((a) => a.id === id);
        if (found) {
          found.status = p.decision === "approve" ? "approved" : "rejected";
          found.updatedAt = "2026-01-01T00:12:00Z";
          return { body: { approval: found } };
        }
      }
      return { status: 404, body: { error: { message: "approval not found" } } };
    },
    [`GET ${base}/v1/sessions/*/timers`]: (req: { url: string }) => {
      const parts = req.url.split("/");
      const sid = decodeURIComponent(parts[parts.length - 2] ?? "");
      return { body: { timers: state.timers[sid] ?? [] } };
    },
    [`POST ${base}/v1/sessions/*/timers`]: (req: { url: string; body?: string | null }) => {
      const parts = req.url.split("/");
      const sid = decodeURIComponent(parts[parts.length - 2] ?? "");
      const p = JSON.parse(req.body ?? "{}");
      const timer = {
        id: `timer-${++idSeq}`,
        ownerId: "owner-1",
        sessionId: sid,
        name: p.name,
        cronExpr: p.cronExpr ?? "",
        nextFireAt: "2026-01-02T09:00:00Z",
        prompt: p.prompt ?? "",
        enabled: true,
        lastFiredAt: null,
        createdAt: "2026-01-01T00:10:00Z",
        updatedAt: "2026-01-01T00:10:00Z",
      };
      state.timers[sid] = [...(state.timers[sid] ?? []), timer];
      return { body: { timer } };
    },
    [`DELETE ${base}/v1/timers/*`]: (req: { url: string }) => {
      const tid = decodeURIComponent(req.url.split("/").pop() ?? "");
      for (const sid of Object.keys(state.timers)) {
        state.timers[sid] = state.timers[sid].filter((t) => t.id !== tid);
      }
      return { status: 204, body: "" };
    },
    [`GET ${base}/v1/agents/*/memories`]: (req: { url: string }) => {
      const parts = req.url.split("/");
      const agentId = decodeURIComponent(parts[parts.length - 2] ?? "");
      return { body: { files: state.memories[agentId] ?? [] } };
    },
    [`PUT ${base}/v1/agents/*/memories`]: (req: { url: string; body?: string | null }) => {
      const parts = req.url.split("/");
      const agentId = decodeURIComponent(parts[parts.length - 2] ?? "");
      const p = JSON.parse(req.body ?? "{}");
      const file = {
        path: p.path,
        ownerId: "owner-1",
        agentId,
        layer: p.layer ?? "working",
        content: p.content ?? "",
        version: 1,
        updatedAt: "2026-01-01T00:15:00Z",
      };
      const existing = state.memories[agentId] ?? [];
      const idx = existing.findIndex((f) => f.path === file.path);
      if (idx >= 0) existing[idx] = file;
      else existing.push(file);
      state.memories[agentId] = existing;
      return { body: file };
    },
    [`POST ${base}/v1/agents/*/memories/search`]: (req: { url: string; body?: string | null }) => {
      const parts = req.url.split("/");
      const agentId = decodeURIComponent(parts[parts.length - 3] ?? "");
      const p = JSON.parse(req.body ?? "{}");
      const query = String(p.query ?? "").toLowerCase();
      const files = state.memories[agentId] ?? [];
      const results = files
        .filter((f) => String(f.content ?? "").toLowerCase().includes(query))
        .map((f) => ({
          rrfScore: 0.95,
          lexicalRank: 1,
          vectorRank: 1,
          chunk: {
            id: `chunk-${f.path}`,
            filePath: f.path,
            layer: f.layer,
            chunkIndex: 0,
            contextPrefix: "",
            content: f.content,
            updatedAt: f.updatedAt,
          },
        }));
      return { body: { results } };
    },
  };
}

describe("Philo desktop UI", () => {
  test("loads bots, searches sidebar, switches bots, and sends a message", async () => {
    const state = makeMockState();
    const app = await open("./App.tsx", {
      platform: "macos",
      width: 1200,
      height: 800,
      storage: { serverUrl: BASE },
      network: buildNetwork(BASE, state),
    });

    await app.waitFor("text:Philo Assistant");
    await app.waitFor("text:Hello! Ready to help.");

    // Search filters the sidebar
    await app.press("id:sidebar-search-btn");
    await app.waitFor("id:search");
    await app.type("id:search", "Scout");
    await app.waitUntil(() => !app.shows("id:agent-row-agent-1"));
    expect(app.shows("id:agent-row-agent-2")).toBe(true);

    // Switch to Research Scout (empty conversation -> shows starter suggestions)
    await app.press("id:agent-row-agent-2");
    await app.waitFor("id:empty-suggestions");

    // Type in composer and send
    await app.type("id:composer", "Audit the storage layer");
    await app.press("id:send-btn");
    await app.waitUntil(() => state.postedMessages.length === 1);
    expect(state.postedMessages[0]).toMatchObject({
      sessionId: "sess-agent-2",
      content: "Audit the storage layer",
    });
    await app.waitFor("text:Audit the storage layer");
  });

  test("inline pending approval card can be approved without locking the composer", async () => {
    const state = makeMockState({
      approvals: {
        "sess-agent-1": [
          {
            id: "ap-99",
            ownerId: "owner-1",
            sessionId: "sess-agent-1",
            runId: "r1",
            messageId: "m2",
            toolCallId: "c99",
            toolName: "shell.exec",
            actionSummary: "Run integration tests",
            argumentsJson: "{}",
            argumentsHash: "abc",
            requesterActor: "agent-1",
            status: "pending",
            replacedBy: null,
            decidedBy: "",
            decidedAt: null,
            createdAt: "2026-01-01T00:02:05Z",
            updatedAt: "2026-01-01T00:02:05Z",
          },
        ],
        "sess-agent-2": [],
      },
    });
    const app = await open("./App.tsx", {
      platform: "macos",
      width: 1200,
      height: 800,
      storage: { serverUrl: BASE },
      network: buildNetwork(BASE, state),
    });

    await app.waitFor("id:approval-card-ap-99");
    expect(app.shows("id:approve-ap-99")).toBe(true);
    // Composer stays unlocked while approval is pending
    await app.type("id:composer", "Still unlocked");
    expect(app.value("id:composer")).toBe("Still unlocked");

    await app.press("id:approve-ap-99");
    await app.waitUntil(() => state.approvalDecisions.length === 1);
    expect(state.approvalDecisions[0]).toEqual({ id: "ap-99", decision: "approve" });
    await app.waitUntil(() => !app.shows("id:approve-ap-99"));
  });

  test("creates a new bot via AgentForm", async () => {
    const state = makeMockState();
    const app = await open("./App.tsx", {
      platform: "macos",
      width: 1200,
      height: 800,
      storage: { serverUrl: BASE },
      network: buildNetwork(BASE, state),
    });

    await app.waitFor("text:Philo Assistant");
    await app.press("id:sidebar-new-bot-btn");
    await app.waitFor("id:bot-name");
    await app.type("id:bot-name", "Release Bot");
    await app.type("id:bot-instructions", "Check release notes");
    await app.press("id:sandbox-driver-docker");
    await app.press("id:coding-driver-claude-code");
    await app.press("id:save-bot-btn");

    await app.waitUntil(() => state.agents.some((a) => a.name === "Release Bot"));
    const created = state.agents.find((a) => a.name === "Release Bot")!;
    expect(created.sandboxDriver).toBe("docker");
    expect(created.codingDriver).toBe("claude-code");
  });

  test("details drawer switches tabs, creates/deletes timers, and saves/searches memory", async () => {
    const state = makeMockState();
    const app = await open("./App.tsx", {
      platform: "macos",
      width: 1200,
      height: 800,
      storage: { serverUrl: BASE },
      network: buildNetwork(BASE, state),
    });

    await app.waitFor("text:Philo Assistant");
    await app.press("id:header-details-btn");
    await app.waitFor("id:details-drawer");

    // Switch to Memory & Timers tab
    await app.press("text:Memory & Timers");
    await app.waitFor("id:timer-name");

    // Add timer
    await app.type("id:timer-name", "Morning check");
    await app.type("id:timer-schedule", "0 9 * * *");
    await app.type("id:timer-prompt", "Summarize open PRs");
    await app.press("id:add-timer-btn");
    await app.waitUntil(() => (state.timers["sess-agent-1"] ?? []).length === 1);
    const tid = String(state.timers["sess-agent-1"][0].id);
    await app.waitFor(`id:delete-timer-${tid}`);
    await app.press(`id:delete-timer-${tid}`);
    await app.waitUntil(() => (state.timers["sess-agent-1"] ?? []).length === 0);

    // Save memory and search
    await app.clear("id:memory-path-input");
    await app.type("id:memory-path-input", "/memories/plan.md");
    await app.type("id:memory-content-input", "Use TSX NSH cleanly");
    await app.press("id:save-memory-btn");
    await app.waitUntil(() =>
      (state.memories["agent-1"] ?? []).some((f) => f.path === "/memories/plan.md"),
    );

    await app.type("id:memory-search-input", "TSX NSH");
    await app.press("id:memory-search-btn");
    await app.waitFor("text:/TSX NSH/");
  });

  test("settings persists appearance and serverUrl without persisting bearer token", async () => {
    const state = makeMockState();
    const app = await open("./App.tsx", {
      platform: "macos",
      width: 1200,
      height: 800,
      storage: { serverUrl: BASE },
      network: {
        ...buildNetwork(BASE, state),
        ...buildNetwork(CLOUD, state),
      },
    });

    await app.waitFor("text:Philo Assistant");
    await app.press("id:settings-trigger");
    await app.waitFor("id:settings-shell");

    // Appearance switch persists to storage
    await app.press("id:appearance-dark");
    await app.waitUntil(() => app.storage()["appearance"] === "dark");

    // Server tab: connect to Cloud URL with bearer token, verify token is NOT in Storage
    await app.press("id:settings-tab-server");
    await app.waitFor("id:server-url");
    await app.clear("id:server-url");
    await app.type("id:server-url", CLOUD);
    await app.type("id:bearer-token", "ephemeral-secret-token");
    await app.press("id:connect-btn");

    await app.waitUntil(() => app.storage()["serverUrl"] === CLOUD);
    expect(JSON.stringify(app.storage())).not.toContain("ephemeral-secret-token");

    // Models tab: discover models and open/dismiss endpoint editor dialog
    await app.press("id:settings-tab-models");
    await app.waitFor("id:discover-ep-ep-main");
    await app.press("id:discover-ep-ep-main");
    await app.waitFor("id:model-chip-gpt-5.4-mini");

    await app.press("id:add-endpoint-btn");
    await app.waitFor("id:endpoint-editor-dialog");
    await app.press("id:endpoint-dialog-close");
    await app.waitUntil(() => !app.shows("id:endpoint-editor-dialog"));
    expect(app.shows("id:settings-shell")).toBe(true);
  });

  test("narrow viewport uses compact settings header and closes cleanly", async () => {
    const state = makeMockState();
    const app = await open("./App.tsx", {
      platform: "macos",
      width: 680,
      height: 760,
      storage: { serverUrl: BASE },
      network: buildNetwork(BASE, state),
    });

    await app.waitFor("text:Philo Assistant");
    await app.press("id:settings-trigger");
    await app.waitFor("id:settings-shell");
    await app.press("id:settings-close-btn");
    await app.waitUntil(() => !app.shows("id:settings-shell"));
  });
});
