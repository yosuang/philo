import { describe, expect, test } from "nsh/test";
import {
  agentMatchesQuery,
  agentShape,
  applyStreamDeltaToMessage,
  bubbleText,
  buildThreadEntries,
  canDecideApproval,
  decodeAgent,
  decodeApproval,
  decodeBusinessEventEnvelope,
  decodeDiscoveredModel,
  decodeHandsCatalog,
  decodeHealth,
  decodeMessage,
  decodeModelEndpoint,
  decodeRoleBinding,
  dialectTitle,
  displayText,
  endpointDisplayName,
  envelopeIntoFrame,
  eventsUrl,
  explainHttp,
  formatActivityDetail,
  formatActivityLabel,
  isActivityOnlyMessage,
  isApprovalNewerThan,
  isHealthOk,
  isVisibleInThread,
  messageToolActivities,
  normalizeBase,
  parseWsFrame,
  rfc3339Nanos,
  serverConnectionBadge,
  serverHostLabel,
  sessionActivities,
  slugifyIdentifier,
  sortMessages,
  sourceBadge,
  textPart,
  thinkingSummary,
  transcriptSummary,
  tryNormalizeBase,
} from "../src/state/protocol";
import type { Approval, Message } from "../src/state/types";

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

describe("protocol decoders and URL helpers", () => {
  test("health accepts ok status", () => {
    expect(isHealthOk(decodeHealth({ status: "ok", driver: "sqlite" }))).toBe(true);
    expect(isHealthOk(decodeHealth({ status: "degraded", driver: "sqlite" }))).toBe(false);
    expect(isHealthOk(null)).toBe(false);
  });

  test("serverConnectionBadge distinguishes Cloud, Local server, and Disconnected", () => {
    expect(serverConnectionBadge("http://127.0.0.1:8080", false)).toBe("Disconnected");
    expect(serverConnectionBadge("http://127.0.0.1:8080", true)).toBe("Local server");
    expect(serverConnectionBadge("http://localhost:8080", true)).toBe("Local server");
    expect(serverConnectionBadge("http://[::1]:8080", true)).toBe("Local server");
    expect(serverConnectionBadge("https://api.philo.sh", true)).toBe("Cloud");
    expect(serverHostLabel("https://api.philo.sh/v1")).toBe("api.philo.sh");
    expect(serverHostLabel("http://127.0.0.1:8080")).toBe("127.0.0.1:8080");
  });

  test("normalizeBase and eventsUrl build valid http/ws URLs without credentials in query", () => {
    expect(normalizeBase("https://api.philo.sh/")).toBe("https://api.philo.sh");
    expect(normalizeBase("http://127.0.0.1:8080///")).toBe("http://127.0.0.1:8080");
    expect(eventsUrl("https://api.philo.sh")).toBe("wss://api.philo.sh/v1/events");
    expect(eventsUrl("http://127.0.0.1:8080")).toBe("ws://127.0.0.1:8080/v1/events");
    expect(eventsUrl("http://127.0.0.1:8080").includes("token")).toBe(false);
    expect(tryNormalizeBase("")).toBeNull();
    expect(tryNormalizeBase("ftp://example.com")).toBeNull();
  });

  test("explainHttp surfaces structured server error or fallback status", () => {
    expect(explainHttp(401, JSON.stringify({ error: { message: "invalid bearer token" } }))).toBe(
      "invalid bearer token",
    );
    expect(explainHttp(500, "internal failure")).toContain("500");
    expect(explainHttp(404, "")).toContain("404");
  });

  test("agentShape is deterministic FNV-1a in [0, 3]", () => {
    const a = decodeAgent({ id: "agent-alpha", name: "Alpha" });
    const b = decodeAgent({ id: "agent-alpha", name: "Alpha" });
    expect(agentShape(a)).toBe(agentShape(b));
    expect(agentShape(a)).toBeGreaterThanOrEqual(0);
    expect(agentShape(a)).toBeLessThan(4);
    expect(agentMatchesQuery(a, "alp", "")).toBe(true);
    expect(agentMatchesQuery(a, "preview-text", "has preview-text here")).toBe(true);
    expect(agentMatchesQuery(a, "zzz", "no match")).toBe(false);
  });

  test("model endpoint, discovered model, hands catalog, and role binding decoders", () => {
    const ep = decodeModelEndpoint({
      id: "ep-openai",
      label: "OpenAI Prod",
      dialect: "openai-responses",
      baseUrl: "https://api.openai.com/v1",
      apiKeySecretId: "secret-ep-openai",
      allowPlainHttp: false,
    });
    expect(ep.id).toBe("ep-openai");
    expect(ep.apiKeySecretId).toBe("secret-ep-openai");
    expect(endpointDisplayName(ep)).toBe("OpenAI Prod (ep-openai)");
    expect(dialectTitle(ep.dialect)).toBe("OpenAI Responses");

    const model = decodeDiscoveredModel({
      id: "gpt-5.4",
      displayName: "GPT-5.4",
      capabilities: { supportsTools: true, reasoningLevels: ["medium", "high"] },
    });
    expect(model.id).toBe("gpt-5.4");
    expect(model.capabilities.supportsTools).toBe(true);
    expect(model.capabilities.reasoningLevels).toEqual(["medium", "high"]);

    const hands = decodeHandsCatalog({
      sandboxDrivers: ["local", "docker"],
      codingDrivers: ["codex", "claude-code"],
    });
    expect(hands.sandboxDrivers).toEqual(["local", "docker"]);
    expect(hands.codingDrivers).toEqual(["codex", "claude-code"]);

    const binding = decodeRoleBinding({
      role: "brain.primary",
      endpointId: "ep-openai",
      modelId: "gpt-5.4",
    });
    expect(binding.role).toBe("brain.primary");
    expect(binding.endpointId).toBe("ep-openai");
    expect(binding.modelId).toBe("gpt-5.4");
  });

  test("slugifyIdentifier produces clean safe identifiers", () => {
    expect(slugifyIdentifier("My OpenAI Endpoint!", "endpoint")).toBe("my-openai-endpoint");
    expect(slugifyIdentifier("   ", "fallback")).toBe("fallback");
    expect(slugifyIdentifier("Anthropic (Prod) #1", "ep")).toBe("anthropic-prod-1");
  });
});

describe("multipart messages, streaming deltas, and tool activities", () => {
  test("decodeMessage decodes thinking, tool_call, tool_result, text, and timer metadata", () => {
    const msg = decodeMessage({
      id: "m-multi",
      sessionId: "s1",
      role: "assistant",
      status: "completed",
      seq: 4,
      metadata: { source: "timer_fired" },
      parts: [
        { kind: "thinking", thinking: { summary: "Plan step 1" } },
        {
          kind: "tool_call",
          toolCall: { callId: "c1", name: "memory_write", argumentsJson: '{"path":"/memories/a.md"}' },
        },
        {
          kind: "tool_result",
          toolResult: { callId: "c1", name: "memory_write", output: "saved", isError: false },
        },
        { kind: "text", text: "All done!" },
      ],
    });
    expect(thinkingSummary(msg)).toBe("Plan step 1");
    expect(displayText(msg)).toBe("All done!");
    expect(bubbleText(msg)).toBe("All done!");
    expect(sourceBadge(msg)).toBe("Timer");
    expect(isVisibleInThread(msg)).toBe(true);
    expect(isActivityOnlyMessage(msg)).toBe(false);

    const acts = messageToolActivities(msg);
    expect(acts.length).toBe(3);
    expect(acts[0].kind).toBe("thinking");
    expect(acts[1].title).toBe("memory_write");
  });

  test("sessionActivities pairs tool_call with subsequent tool_result across messages", () => {
    const m1 = makeMessage({
      id: "m1",
      seq: 1,
      parts: [
        { kind: "tool_call", toolCall: { callId: "call-42", name: "bash", argumentsJson: '{"cmd":"ls"}' } },
      ],
    });
    const m2 = makeMessage({
      id: "m2",
      role: "tool",
      seq: 2,
      parts: [
        {
          kind: "tool_result",
          toolResult: {
            callId: "call-42",
            name: "bash",
            output: "README.md",
            isError: false,
            exemptFromClearing: false,
            byteSize: 9,
          },
        },
      ],
    });
    expect(isActivityOnlyMessage(m1)).toBe(true);
    expect(formatActivityLabel(m1)).toContain("bash");
    expect(formatActivityDetail(m1)).toContain("ls");

    const paired = sessionActivities([m1, m2]);
    expect(paired.length).toBe(1);
    expect(paired[0].title).toBe("bash");
    expect(paired[0].detail).toContain("README.md");
    expect(paired[0].isError).toBe(false);
  });

  test("applyStreamDeltaToMessage appends text, thinking, and tool args incrementally", () => {
    let msg = makeMessage({ id: "m-stream", status: "streaming", seq: 0, parts: [] });
    msg = applyStreamDeltaToMessage(msg, "", "Step 1. ", "", "");
    msg = applyStreamDeltaToMessage(msg, "", "Step 2.", "", "");
    msg = applyStreamDeltaToMessage(msg, "Hello ", "", "", "");
    msg = applyStreamDeltaToMessage(msg, "world!", "", "", "");
    msg = applyStreamDeltaToMessage(msg, "", "", "call-9", '{"a":');
    msg = applyStreamDeltaToMessage(msg, "", "", "call-9", "1}");

    expect(thinkingSummary(msg)).toBe("Step 1. Step 2.");
    expect(displayText(msg)).toBe("Hello world!");
    expect(msg.parts.find((p) => p.kind === "tool_call")?.toolCall?.argumentsJson).toBe('{"a":1}');
  });

  test("sortMessages keeps unsequenced streaming messages after sequenced ones", () => {
    const mSeq1 = makeMessage({ id: "m1", seq: 1, createdAt: "2026-01-01T00:00:01Z" });
    const mSeq2 = makeMessage({ id: "m2", seq: 2, createdAt: "2026-01-01T00:00:02Z" });
    const mStream = makeMessage({ id: "m-live", seq: 0, status: "streaming", createdAt: "2026-01-01T00:00:00Z" });
    const sorted = sortMessages([mStream, mSeq2, mSeq1]);
    expect(sorted.map((m) => m.id)).toEqual(["m1", "m2", "m-live"]);
  });

  test("transcriptSummary picks the latest visible message snippet", () => {
    const msgs = [
      makeMessage({ id: "m1", seq: 1, role: "user", parts: [textPart("First question")] }),
      makeMessage({ id: "m2", seq: 2, role: "assistant", parts: [textPart("Latest reply text")] }),
    ];
    expect(transcriptSummary(msgs)).toBe("Latest reply text");
  });
});

describe("WebSocket frames, business envelopes, and approval ordering", () => {
  test("parseWsFrame decodes subscribed, message.delta, message.completed, and approval envelope", () => {
    const ack = parseWsFrame(JSON.stringify({ type: "subscribed", sessionId: "s1" }));
    expect(ack.kind).toBe("subscribed");

    const delta = parseWsFrame(
      JSON.stringify({
        type: "message.delta",
        sessionId: "s1",
        messageId: "m-live",
        textDelta: "Hi",
        thinkingDelta: "Hmm",
      }),
    );
    expect(delta.kind).toBe("message.delta");
    if (delta.kind === "message.delta") {
      expect(delta.textDelta).toBe("Hi");
      expect(delta.thinkingDelta).toBe("Hmm");
    }

    const completed = parseWsFrame(
      JSON.stringify({
        type: "message.completed",
        cursor: 12,
        sessionId: "s1",
        message: {
          id: "m-live",
          sessionId: "s1",
          role: "assistant",
          status: "completed",
          seq: 3,
          parts: [{ kind: "text", text: "Hi there" }],
        },
      }),
    );
    expect(completed.kind).toBe("message");
    if (completed.kind === "message") {
      expect(completed.cursor).toBe(12);
      expect(displayText(completed.message)).toBe("Hi there");
    }

    const env = decodeBusinessEventEnvelope({
      cursor: 15,
      eventType: "approval.requested",
      sessionId: "s1",
      payloadJson: {
        id: "ap-9",
        sessionId: "s1",
        toolName: "fs.write",
        actionSummary: "Save config",
        status: "pending",
      },
    });
    const frame = envelopeIntoFrame(env);
    expect(frame.kind).toBe("approval");
  });

  test("rfc3339Nanos and isApprovalNewerThan compare sub-second timestamps and statuses", () => {
    const t1 = rfc3339Nanos("2026-01-01T00:00:01.100Z");
    const t2 = rfc3339Nanos("2026-01-01T00:00:01.100000001Z");
    expect(t1 !== null && t2 !== null && t2 > t1).toBe(true);

    const pending = makeApproval({ status: "pending", updatedAt: "2026-01-01T00:00:01.100Z" });
    const approved = makeApproval({ status: "approved", updatedAt: "2026-01-01T00:00:01.200Z" });
    const stalePending = makeApproval({ status: "pending", updatedAt: "2026-01-01T00:00:01.050Z" });

    expect(canDecideApproval(pending)).toBe(true);
    expect(canDecideApproval(approved)).toBe(false);
    expect(isApprovalNewerThan(approved, pending)).toBe(true);
    expect(isApprovalNewerThan(stalePending, approved)).toBe(false);
  });

  test("buildThreadEntries interleaves visible messages and approvals", () => {
    const msgs = [makeMessage({ id: "m1", seq: 1, createdAt: "2026-01-01T00:00:01Z" })];
    const aps = [decodeApproval(makeApproval({ id: "ap-1", createdAt: "2026-01-01T00:00:02Z" }))];
    const entries = buildThreadEntries(msgs, aps);
    expect(entries.length).toBe(2);
    expect(entries.some((e) => e.kind === "message")).toBe(true);
    expect(entries.some((e) => e.kind === "approval")).toBe(true);
  });
});
