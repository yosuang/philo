import { describe, expect, test } from "nsh/test";
import { displayText, textPart } from "../src/state/protocol";
import { createStore, LABEL_DISCONNECTED, readRetryDelayMs } from "../src/state/store";
import type { Agent, Approval, Message, ModelEndpoint, SessionSnapshot } from "../src/state/types";

function makeAgent(id: string, name: string): Agent {
  return {
    id,
    ownerId: "owner-1",
    name,
    instructions: "Be helpful",
    defaultModelId: "gpt-5.4",
    sandboxDriver: "local",
    codingDriver: "codex",
    createdAt: "2026-01-01T00:00:00Z",
    updatedAt: "2026-01-01T00:00:00Z",
  };
}

function makeMessage(overrides: Partial<Message> = {}): Message {
  return {
    id: "m1",
    sessionId: "s1",
    ownerId: "owner-1",
    turnId: "t1",
    role: "assistant",
    status: "completed",
    seq: 1,
    upstreamModel: "",
    error: null,
    metadata: {},
    createdAt: "2026-01-01T00:00:00Z",
    updatedAt: "2026-01-01T00:00:00Z",
    parts: [textPart("hello")],
    ...overrides,
  };
}

function makeApproval(overrides: Partial<Approval> = {}): Approval {
  return {
    id: "ap-1",
    ownerId: "owner-1",
    sessionId: "s1",
    runId: "r1",
    messageId: "m1",
    toolCallId: "c1",
    toolName: "shell.exec",
    actionSummary: "Run tests",
    argumentsJson: "{}",
    argumentsHash: "abc",
    requesterActor: "agent-1",
    status: "pending",
    replacedBy: null,
    decidedBy: "",
    decidedAt: null,
    createdAt: "2026-01-01T00:00:01Z",
    updatedAt: "2026-01-01T00:00:01Z",
    ...overrides,
  };
}

function makeTestStore(url = "http://127.0.0.1:8080", token = "tok-test") {
  return createStore(url, token, {
    persistStorage: false,
    useEnvironment: false,
    enableInterval: false,
  });
}

describe("store connection switching and stale frame guards", () => {
  test("switching Cloud <-> Local discards stale health, agent, and WS replies", () => {
    const store = makeTestStore("https://cloud.philo.sh", "tok-cloud");
    const cloudConn = store.connectionGeneration();
    expect(store.acceptHealthReply(cloudConn, { ok: true, value: { status: "ok", driver: "postgres" } })).toBe(true);
    expect(store.connectionBadge()).toBe("Cloud");

    const localConn = store.switchConnection("http://127.0.0.1:8080", "tok-local");
    expect(localConn).toBeGreaterThan(cloudConn);
    expect(store.health()).toBeNull();
    expect(store.connectionBadge()).toBe("Disconnected");

    // Stale Cloud replies are rejected
    expect(store.acceptHealthReply(cloudConn, { ok: true, value: { status: "ok", driver: "postgres" } })).toBe(false);
    expect(store.acceptAgentsReply(cloudConn, { ok: true, value: [makeAgent("a-cloud", "Cloud Bot")] })).toBe(false);
    expect(store.agents().length).toBe(0);

    // Current Local replies are accepted
    expect(store.acceptHealthReply(localConn, { ok: true, value: { status: "ok", driver: "sqlite" } })).toBe(true);
    expect(store.acceptAgentsReply(localConn, { ok: true, value: [makeAgent("a-local", "Local Bot")] })).toBe(true);
    expect(store.connectionBadge()).toBe("Local server");
    expect(store.agents().map((a) => a.name)).toEqual(["Local Bot"]);

    // Stale WS frames from old connection generation are discarded
    store.selectedSession.set("s-local");
    const applied = store.acceptWsFrame(cloudConn, store.wsGeneration(), {
      kind: "message.delta",
      sessionId: "s-local",
      messageId: "m-stale",
      textDelta: "should drop",
      thinkingDelta: "",
      toolCallId: "",
      toolArgsDelta: "",
    });
    expect(applied).toBe(false);
    expect(store.messages().length).toBe(0);
    store.dispose();
  });

  test("disconnectAndClearToken clears token, session state, and closes events", () => {
    const store = makeTestStore("https://cloud.philo.sh", "secret-token-123");
    const conn = store.connectionGeneration();
    store.acceptHealthReply(conn, { ok: true, value: { status: "ok", driver: "postgres" } });
    store.acceptAgentsReply(conn, { ok: true, value: [makeAgent("a1", "Philo")] });
    store.selectedSession.set("s1");
    store.messages.set([makeMessage()]);
    store.approvals.set([makeApproval()]);

    store.disconnectAndClearToken();

    expect(store.authToken()).toBe("");
    expect(store.tokenDraft()).toBe("");
    expect(store.health()).toBeNull();
    expect(store.agents()).toEqual([]);
    expect(store.selectedSession()).toBeNull();
    expect(store.messages()).toEqual([]);
    expect(store.approvals()).toEqual([]);
    expect(store.socketLabel()).toBe(LABEL_DISCONNECTED);
    expect(store.connectionBadge()).toBe("Disconnected");
    store.dispose();
  });
});

describe("store live streaming, non-blocking approvals, and 410 snapshot replay", () => {
  test("live deltas stream without advancing cursor and message.completed replaces message", () => {
    const store = makeTestStore();
    store.selectedSession.set("s1");
    const conn = store.connectionGeneration();
    const ws = store.wsGeneration();

    expect(store.acceptWsFrame(conn, ws, { kind: "subscribed", sessionId: "s1" })).toBe(true);

    // Deltas stream into an in-progress message without moving businessHighWater
    const beforeHw = store.businessHighWater();
    store.acceptWsFrame(conn, ws, {
      kind: "message.delta",
      sessionId: "s1",
      messageId: "m-live",
      textDelta: "Hello ",
      thinkingDelta: "Thinking...",
      toolCallId: "",
      toolArgsDelta: "",
    });
    store.acceptWsFrame(conn, ws, {
      kind: "message.delta",
      sessionId: "s1",
      messageId: "m-live",
      textDelta: "Philo",
      thinkingDelta: "",
      toolCallId: "",
      toolArgsDelta: "",
    });
    expect(store.businessHighWater()).toBe(beforeHw);
    expect(store.streaming()).toBe(true);
    expect(displayText(store.messages()[0])).toBe("Hello Philo");

    // Contiguous completed event (cursor = high + 1 = 1) replaces message and advances businessHighWater
    store.acceptWsFrame(conn, ws, {
      kind: "message",
      eventType: "message.completed",
      cursor: 1,
      sessionId: "s1",
      message: makeMessage({
        id: "m-live",
        sessionId: "s1",
        status: "completed",
        seq: 2,
        parts: [textPart("Hello Philo!")],
      }),
    });
    expect(store.businessHighWater()).toBe(1);
    expect(store.streaming()).toBe(false);
    expect(store.messages().length).toBe(1);
    expect(displayText(store.messages()[0])).toBe("Hello Philo!");
    store.dispose();
  });

  test("approval transitions keep composer unlocked and reject stale frames", () => {
    const store = makeTestStore();
    store.selectedSession.set("s1");
    const conn = store.connectionGeneration();
    const ws = store.wsGeneration();
    store.acceptWsFrame(conn, ws, { kind: "subscribed", sessionId: "s1" });

    const pending = makeApproval({
      id: "ap-1",
      status: "pending",
      updatedAt: "2026-01-01T00:00:01Z",
    });
    store.acceptWsFrame(conn, ws, {
      kind: "approval",
      eventType: "approval.requested",
      cursor: 1,
      sessionId: "s1",
      approval: pending,
    });
    expect(store.approvals().length).toBe(1);
    expect(store.approvals()[0].status).toBe("pending");
    // Pending approval never locks composer
    expect(store.sending()).toBe(false);

    const decided = makeApproval({
      id: "ap-1",
      status: "approved",
      updatedAt: "2026-01-01T00:00:03Z",
    });
    store.acceptWsFrame(conn, ws, {
      kind: "approval",
      eventType: "approval.decided",
      cursor: 2,
      sessionId: "s1",
      approval: decided,
    });
    expect(store.approvals()[0].status).toBe("approved");

    // Stale pending frame with older updatedAt is ignored
    const stale = makeApproval({
      id: "ap-1",
      status: "pending",
      updatedAt: "2026-01-01T00:00:02Z",
    });
    store.acceptWsFrame(conn, ws, {
      kind: "approval",
      eventType: "approval.requested",
      cursor: 3,
      sessionId: "s1",
      approval: stale,
    });
    expect(store.approvals()[0].status).toBe("approved");
    store.dispose();
  });

  test("410 expired replay replaces snapshot once and applies trailing events without duplication", () => {
    const store = makeTestStore();
    store.selectedSession.set("s1");

    const snap: SessionSnapshot = {
      session: {
        id: "s1",
        ownerId: "owner-1",
        agentId: "a1",
        isDefault: true,
        taints: [],
        activeCheckpointSeq: 0,
        highWater: 20,
        createdAt: "2026-01-01T00:00:00Z",
        updatedAt: "2026-01-01T00:00:02Z",
      },
      highWater: 20,
      messages: [
        makeMessage({ id: "m1", seq: 1, parts: [textPart("one")] }),
        makeMessage({ id: "m2", seq: 2, parts: [textPart("two")] }),
      ],
      approvals: [],
      handTasks: [],
      timers: [],
    };

    const step1 = store.installReplay({ kind: "expired", snapshot: snap }, 0, false);
    expect(step1.sawExpired).toBe(true);
    expect(store.rebuiltFromSnapshot()).toBe(true);
    expect(store.businessHighWater()).toBe(20);
    expect(store.messages().map((m) => m.id)).toEqual(["m1", "m2"]);

    // Trailing replay includes an already-covered cursor (20) and a new cursor (21)
    const step2 = store.installReplay(
      {
        kind: "events",
        highWater: 21,
        events: [
          {
            cursor: 20,
            eventType: "message.completed",
            sessionId: "s1",
            payloadJson: makeMessage({ id: "m2", seq: 2, parts: [textPart("two")] }),
            createdAt: "2026-01-01T00:00:02Z",
          },
          {
            cursor: 21,
            eventType: "message.completed",
            sessionId: "s1",
            payloadJson: makeMessage({ id: "m3", seq: 3, parts: [textPart("three")] }),
            createdAt: "2026-01-01T00:00:03Z",
          },
        ],
      },
      20,
      false,
    );
    expect(step2.sawExpired).toBe(false);
    expect(store.businessHighWater()).toBe(21);
    expect(store.messages().map((m) => m.id)).toEqual(["m1", "m2", "m3"]);
    store.dispose();
  });
});

describe("store backoff, idempotency, settings editor, and Esc hierarchy", () => {
  test("readRetryDelayMs uses bounded exponential backoff from 1s to 20s", () => {
    expect(readRetryDelayMs(0)).toBe(1000);
    expect(readRetryDelayMs(1)).toBe(2000);
    expect(readRetryDelayMs(2)).toBe(4000);
    expect(readRetryDelayMs(3)).toBe(8000);
    expect(readRetryDelayMs(4)).toBe(16000);
    expect(readRetryDelayMs(5)).toBe(20000);
    expect(readRetryDelayMs(12)).toBe(20000);
  });

  test("submitKey is stable across retries of the same payload and unique across stores", () => {
    const storeA = makeTestStore();
    const storeB = makeTestStore();

    const k1 = storeA.submitKey("s1", "hello");
    const k2 = storeA.submitKey("s1", "hello");
    expect(k1).toBe(k2);

    const kOtherStore = storeB.submitKey("s1", "hello");
    expect(kOtherStore).not.toBe(k1);

    storeA.clearSubmit("s1", "hello");
    const k3 = storeA.submitKey("s1", "hello");
    expect(k3).not.toBe(k1);

    storeA.dispose();
    storeB.dispose();
  });

  test("endpoint editor preserves existing apiKeySecretId and Esc dismisses in hierarchy", () => {
    const store = makeTestStore();
    const ep: ModelEndpoint = {
      id: "ep-1",
      ownerId: "owner-1",
      label: "Primary OpenAI",
      dialect: "openai-responses",
      baseUrl: "https://api.openai.com/v1",
      apiKeySecretId: "secret-ep-1",
      staticHeaders: {},
      sessionHeaderName: "X-Philo-Session",
      allowPlainHttp: false,
      createdAt: "2026-01-01T00:00:00Z",
      updatedAt: "2026-01-01T00:00:00Z",
    };
    store.endpoints.set([ep]);
    expect(store.existingEndpointSecretId("ep-1")).toBe("secret-ep-1");

    store.openSettingsTab("models");
    store.openEditEndpoint(ep);
    expect(store.route()).toBe("settings");
    expect(store.endpointEditorOpen()).toBe(true);
    expect(store.epId()).toBe("ep-1");
    expect(store.epLabel()).toBe("Primary OpenAI");
    expect(store.epApiKey()).toBe("");

    // First Esc closes the endpoint editor dialog, keeping Settings open
    store.dismissTop();
    expect(store.endpointEditorOpen()).toBe(false);
    expect(store.route()).toBe("settings");

    // Second Esc closes Settings and returns to Chat
    store.dismissTop();
    expect(store.route()).toBe("chat");

    // On Chat, Esc closes Details drawer if open
    store.detailsOpen.set(true);
    store.dismissTop();
    expect(store.detailsOpen()).toBe(false);

    store.dispose();
  });
});
