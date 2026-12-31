import process from "process";
import { mount, signal, Text, View } from "nsh";
import * as client from "../src/state/client";
import { displayText } from "../src/state/protocol";
import { createStore } from "../src/state/store";
import { DIALECT_OPENAI_CHAT, ROLE_BRAIN_PRIMARY, type WsFrame } from "../src/state/types";

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

function assert(cond: unknown, msg: string): asserts cond {
  if (!cond) throw new Error(msg);
}

async function runLiveSuite(step: (msg: string) => void): Promise<string> {
  step("init");
  const serverUrl = process.env.PHILO_SERVER_URL ?? "";
  const token = process.env.PHILO_ACTOR_TOKEN ?? "";
  assert(serverUrl.startsWith("http://127.0.0.1:"), `unexpected serverUrl: ${serverUrl}`);
  assert(token.length > 0, "missing PHILO_ACTOR_TOKEN");

  step("listModelEndpoints");
  // Retrieve the ephemeral loopback mock LLM URL seeded by scripts/test-desktop-live.mjs
  const seededEndpoints = await client.listModelEndpoints(serverUrl, token);
  const seedEp = seededEndpoints.find((ep) => ep.id === "live-harness-mock-seed");
  assert(seedEp, "missing live-harness-mock-seed endpoint");
  const mockLlmUrl = seedEp.baseUrl;
  assert(mockLlmUrl.startsWith("http://127.0.0.1:"), `unexpected mockLlmUrl: ${mockLlmUrl}`);
  await client.deleteModelEndpoint(serverUrl, token, seedEp.id);

  step("setup-endpoint-and-agent");
  // 1. Secret + Model Endpoint + Discovery + Primary Role Binding + Hands
  await client.putSecret(serverUrl, token, "ep-local-key", "mock-secret-key");
  const endpoint = await client.createModelEndpoint(serverUrl, token, {
    id: "local-upstream",
    label: "Local Standard Endpoint",
    dialect: DIALECT_OPENAI_CHAT,
    baseUrl: mockLlmUrl,
    apiKeySecretId: "ep-local-key",
    sessionHeaderName: "X-Philo-Session",
    allowPlainHttp: true,
  });
  assert(endpoint.id === "local-upstream", `expected local-upstream, got ${endpoint.id}`);

  const discovered = await client.listEndpointModels(serverUrl, token, endpoint.id);
  assert(discovered.length > 0 && discovered[0].id === "mock-standard-v1", "expected mock-standard-v1");

  const binding = await client.putRoleBinding(
    serverUrl,
    token,
    ROLE_BRAIN_PRIMARY,
    endpoint.id,
    discovered[0].id,
  );
  assert(binding.role === ROLE_BRAIN_PRIMARY, "expected brain.primary binding");

  const hands = await client.getHands(serverUrl, token);
  assert(hands.sandboxDrivers.length > 0 && hands.codingDrivers.length > 0, "expected hands catalog");

  // 2. Agent + Conversation + Live WebSocket /v1/events with Authorization: Bearer
  const agent = await client.createAgent(serverUrl, token, {
    name: "Atlas",
    instructions: "Be concise and helpful.",
    defaultModelId: "",
    sandboxDriver: "none",
    codingDriver: "disabled",
  });
  const session = await client.openConversation(serverUrl, token, agent.id);

  const receivedFrames: WsFrame[] = [];
  let subscribed = false;
  const ws = client.driveSocket(serverUrl, token, {
    onOpen: () => {},
    onFrame: (frame) => {
      receivedFrames.push(frame);
      if (frame.kind === "subscribed" && frame.sessionId === session.id) {
        subscribed = true;
      }
    },
    onClosed: () => {},
  });
  ws.subscribe(session.id);

  step("ws-subscribe");
  const subDeadline = Date.now() + 5000;
  while (!subscribed && Date.now() < subDeadline) {
    await sleep(25);
  }
  assert(subscribed, "did not receive subscribed ack on /v1/events");

  step("store-refresh");
  // 3. Boot reactive store against real server and stream a live turn
  const store = createStore(serverUrl, token, {
    persistStorage: false,
    useEnvironment: false,
    enableInterval: false,
  });
  store.supervise();
  await store.refreshAllAsync();
  assert(store.connectionBadge() === "Local server", `expected Local server, got ${store.connectionBadge()}`);
  assert(store.selectedSession() === session.id, "expected store to select live session");

  step("post-and-stream");
  const posted = await client.postMessage(
    serverUrl,
    token,
    session.id,
    "Hello live server!",
    "idem-live-1",
  );
  assert(posted.message.role === "user", "expected user message");

  let sawTextDelta = false;
  let sawThinkingDelta = false;
  let sawCompleted = false;
  const streamDeadline = Date.now() + 8000;
  while (!sawCompleted && Date.now() < streamDeadline) {
    for (const frame of receivedFrames) {
      if (frame.kind === "message.delta") {
        if (frame.textDelta.length > 0) sawTextDelta = true;
        if (frame.thinkingDelta.length > 0) sawThinkingDelta = true;
      } else if (
        frame.kind === "message" &&
        frame.eventType === "message.completed" &&
        frame.message.role === "assistant"
      ) {
        assert(
          displayText(frame.message).includes("Live streaming reply #1 from philo-server."),
          `unexpected reply text: ${displayText(frame.message)}`,
        );
        sawCompleted = true;
      }
    }
    if (!sawCompleted) await sleep(30);
  }
  assert(sawTextDelta, "expected live textDelta frames over /v1/events");
  assert(sawThinkingDelta, "expected live thinkingDelta frames over /v1/events");
  assert(sawCompleted, "expected durable message.completed over /v1/events");
  ws.close();

  const syncDeadline = Date.now() + 5000;
  while (Date.now() < syncDeadline) {
    if (store.messages().length >= 2 && !store.streaming()) break;
    await sleep(25);
  }
  assert(store.messages().length === 2, `expected 2 messages, got ${store.messages().length}`);
  const cursorBeforeOffline = store.businessHighWater();
  assert(cursorBeforeOffline >= 2, `expected cursor >= 2, got ${cursorBeforeOffline}`);

  step("offline-timer");
  // 4. Offline timer wake while disconnected + reconnect catch-up
  store.disconnectEvents();
  assert(store.connectionBadge() === "Disconnected", "expected Disconnected after disconnectEvents");

  const createdTimer = await client.createTimer(serverUrl, token, session.id, {
    name: "offline-wake",
    delaySeconds: 1,
    prompt: "Summarize status while client is offline.",
  });
  assert(createdTimer.name === "offline-wake", "expected offline-wake timer");

  const timerDeadline = Date.now() + 8000;
  let serverSawTimerReply = false;
  while (Date.now() < timerDeadline) {
    const snap = await client.getSnapshot(serverUrl, token, session.id);
    if (
      snap.messages.some(
        (m) =>
          m.role === "assistant" &&
          displayText(m).includes("Offline timer wake processed while desktop was closed."),
      )
    ) {
      serverSawTimerReply = true;
      break;
    }
    await sleep(80);
  }
  assert(serverSawTimerReply, "timed out waiting for offline timer completion on server");
  assert(store.messages().length === 2, "disconnected store must not update before reconnect");

  store.reconnectEvents();
  const reconnectDeadline = Date.now() + 8000;
  let storeCaughtUp = false;
  while (Date.now() < reconnectDeadline) {
    const msgs = store.messages();
    const sawWake = msgs.some((m) => displayText(m).includes("Scheduled timer"));
    const sawReply = msgs.some(
      (m) =>
        m.role === "assistant" &&
        displayText(m).includes("Offline timer wake processed while desktop was closed."),
    );
    if (sawWake && sawReply) {
      storeCaughtUp = true;
      break;
    }
    await sleep(40);
  }
  assert(storeCaughtUp, "store did not catch up offline timer wake on reconnect");
  assert(store.businessHighWater() > cursorBeforeOffline, "highWater did not advance after catch-up");

  step("crud-and-memory");
  // 5. Agent patch, Memory put/list/search, Cron timer create/delete
  const patchedAgent = await client.patchAgent(serverUrl, token, agent.id, {
    name: "Atlas Prime",
    instructions: "Be concise, accurate, and direct.",
    defaultModelId: "",
    sandboxDriver: "none",
    codingDriver: "disabled",
  });
  assert(patchedAgent.name === "Atlas Prime", "expected patched agent name Atlas Prime");

  const savedMem = await client.putMemory(
    serverUrl,
    token,
    agent.id,
    "/memories/preferences.md",
    "semantic",
    "Operator prefers dark roast coffee and concise TSX diffs.",
  );
  assert(savedMem.path === "/memories/preferences.md", "expected saved memory path");

  const listedMems = await client.listMemories(serverUrl, token, agent.id);
  assert(listedMems.length === 1, `expected 1 memory file, got ${listedMems.length}`);

  const memHits = await client.searchMemories(serverUrl, token, agent.id, "coffee", 5);
  assert(memHits.length > 0, "expected memory search hits for coffee");

  const tempTimer = await client.createTimer(serverUrl, token, session.id, {
    name: "cleanup-check",
    cronExpr: "0 * * * *",
    prompt: "Hourly check",
  });
  await client.deleteTimer(serverUrl, token, tempTimer.id);
  store.dispose();

  step("seed-200-messages");
  // 6. 200-message snapshot sync performance benchmark (5 trials, median < 120ms)
  const perfAgent = await client.createAgent(serverUrl, token, {
    name: "PerfBot",
    instructions: "Benchmark assistant.",
    defaultModelId: "",
    sandboxDriver: "none",
    codingDriver: "disabled",
  });
  const perfSession = await client.openConversation(serverUrl, token, perfAgent.id);

  for (let turn = 0; turn < 100; turn += 1) {
    await client.postMessage(
      serverUrl,
      token,
      perfSession.id,
      `seed-msg-${turn}: benchmark message payload with realistic conversational length for turn ${turn}.`,
      `seed-idem-${turn}`,
    );
  }

  const seedDeadline = Date.now() + 30000;
  let seededCount = 0;
  while (Date.now() < seedDeadline) {
    const snap = await client.getSnapshot(serverUrl, token, perfSession.id);
    seededCount = snap.messages.filter((m) => m.status === "complete").length;
    if (seededCount >= 200) break;
    await sleep(50);
  }
  assert(seededCount >= 200, `timed out waiting for 200 seeded messages, got ${seededCount}`);

  step("bench-5-trials");
  const warm = await client.getSnapshot(serverUrl, token, perfSession.id);
  assert(warm.messages.length === 200, `expected 200 warm messages, got ${warm.messages.length}`);

  const samplesMs: number[] = [];
  const fetchParseSamplesMs: number[] = [];
  const materializeSamplesMs: number[] = [];
  let snapshotJsonBytes = 0;

  for (let trial = 0; trial < 5; trial += 1) {
    const benchStore = createStore(serverUrl, token, {
      persistStorage: false,
      useEnvironment: false,
      enableInterval: false,
    });
    benchStore.selectedAgent.set(perfAgent.id);
    benchStore.selectedSession.set(perfSession.id);

    const t0 = Date.now();
    const snap = await client.getSnapshot(serverUrl, token, perfSession.id);
    const t1 = Date.now();
    if (trial === 0) {
      snapshotJsonBytes = JSON.stringify(snap).length;
    }
    benchStore.installSnapshot(snap);
    const renderedEntries = benchStore.threadCount();
    const t2 = Date.now();

    assert(benchStore.messages().length === 200, `trial ${trial} expected 200 messages`);
    assert(renderedEntries === 200, `trial ${trial} expected 200 thread entries`);
    assert(displayText(benchStore.messages()[199]).length > 0, "last message text empty");

    fetchParseSamplesMs.push(t1 - t0);
    materializeSamplesMs.push(t2 - t1);
    samplesMs.push(t2 - t0);
    benchStore.dispose();
  }

  samplesMs.sort((a, b) => a - b);
  fetchParseSamplesMs.sort((a, b) => a - b);
  materializeSamplesMs.sort((a, b) => a - b);
  const medianMs = samplesMs[2];
  const minMs = samplesMs[0];
  const maxMs = samplesMs[4];
  const medianFetchMs = fetchParseSamplesMs[2];
  const medianMatMs = materializeSamplesMs[2];

  const summary = `BENCH_200_MSG_SNAPSHOT trials=5 errors=0 bytes=${snapshotJsonBytes} median_ms=${medianMs.toFixed(2)} min_ms=${minMs.toFixed(2)} max_ms=${maxMs.toFixed(2)} fetch_parse_median_ms=${medianFetchMs.toFixed(2)} materialize_median_ms=${medianMatMs.toFixed(2)}`;
  assert(medianMs < 120, `200-message snapshot sync median ${medianMs.toFixed(2)}ms exceeded 120ms bar (${summary})`);
  return `PASS: ${summary}`;
}

export default function LiveSyncDriver() {
  const status = signal("RUNNING");

  void runLiveSuite((s) => status.set(`RUNNING: ${s}`))
    .then((res) => status.set(res))
    .catch((err) => status.set(`FAIL: ${err instanceof Error ? err.message : String(err)}`));

  return (
    <View style={{ padding: 16 }}>
      <Text testID="live-status">{status()}</Text>
    </View>
  );
}

mount(LiveSyncDriver);
