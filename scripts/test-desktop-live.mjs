#!/usr/bin/env node
import { spawn, spawnSync } from "node:child_process";
import fs from "node:fs";
import http from "node:http";
import net from "node:net";
import os from "node:os";
import path from "node:path";
import process from "node:process";
import { fileURLToPath } from "node:url";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(__dirname, "..");
const serverDir = path.join(repoRoot, "server");
const desktopDir = path.join(repoRoot, "desktop");

const TEST_TOKEN = "pr6-live-actor-token";
const TEST_CREDS = `${TEST_TOKEN}|desktop-actor|desktop-owner`;

function resolveBinary(name, fallbackPath) {
  const which = spawnSync("which", [name], { encoding: "utf8" });
  if (which.status === 0 && which.stdout.trim()) {
    return which.stdout.trim();
  }
  if (fallbackPath && fs.existsSync(fallbackPath)) {
    return fallbackPath;
  }
  throw new Error(`Required binary not found on PATH: ${name}`);
}

function pickEphemeralPort() {
  return new Promise((resolve, reject) => {
    const srv = net.createServer();
    srv.unref();
    srv.on("error", reject);
    srv.listen(0, "127.0.0.1", () => {
      const addr = srv.address();
      const port = typeof addr === "object" && addr ? addr.port : 0;
      srv.close((err) => (err ? reject(err) : resolve(port)));
    });
  });
}

function startMockLlmServer() {
  let turnCounter = 0;
  const server = http.createServer((req, res) => {
    const chunks = [];
    req.on("data", (c) => chunks.push(c));
    req.on("end", () => {
      const bodyStr = Buffer.concat(chunks).toString("utf8");
      const url = req.url ?? "";

      if (req.method === "GET" && url.includes("/models")) {
        const payload = JSON.stringify({
          object: "list",
          data: [{ id: "mock-standard-v1", object: "model", owned_by: "local" }],
        });
        res.writeHead(200, {
          "Content-Type": "application/json",
          "Content-Length": Buffer.byteLength(payload),
          Connection: "close",
        });
        res.end(payload);
        return;
      }

      turnCounter += 1;
      const n = turnCounter;
      const isTimer = bodyStr.includes("Scheduled timer");
      const isSeed = bodyStr.includes("seed-msg-");

      let sse;
      if (isSeed) {
        sse =
          `data: {"id":"cmpl-${n}","object":"chat.completion.chunk","model":"mock-standard-v1","choices":[{"index":0,"delta":{"content":"Seeded assistant reply number ${n} stored cleanly on philo-server."}}]}\n\n` +
          `data: {"id":"cmpl-${n}","object":"chat.completion.chunk","model":"mock-standard-v1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}\n\n` +
          `data: [DONE]\n\n`;
      } else if (isTimer) {
        sse =
          `data: {"id":"cmpl-${n}","object":"chat.completion.chunk","model":"mock-standard-v1","choices":[{"index":0,"delta":{"content":"Offline timer wake processed while desktop was closed."}}]}\n\n` +
          `data: {"id":"cmpl-${n}","object":"chat.completion.chunk","model":"mock-standard-v1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}\n\n` +
          `data: [DONE]\n\n`;
      } else {
        sse =
          `data: {"id":"cmpl-${n}","object":"chat.completion.chunk","model":"mock-standard-v1","choices":[{"index":0,"delta":{"reasoning_content":"Analyzing user request. "}}]}\n\n` +
          `data: {"id":"cmpl-${n}","object":"chat.completion.chunk","model":"mock-standard-v1","choices":[{"index":0,"delta":{"content":"Live streaming "}}]}\n\n` +
          `data: {"id":"cmpl-${n}","object":"chat.completion.chunk","model":"mock-standard-v1","choices":[{"index":0,"delta":{"content":"reply #${n} from philo-server."}}]}\n\n` +
          `data: {"id":"cmpl-${n}","object":"chat.completion.chunk","model":"mock-standard-v1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}\n\n` +
          `data: [DONE]\n\n`;
      }

      res.writeHead(200, {
        "Content-Type": "text/event-stream",
        "Cache-Control": "no-cache",
        "Content-Length": Buffer.byteLength(sse),
        Connection: "close",
      });
      res.end(sse);
    });
  });

  return new Promise((resolve, reject) => {
    server.on("error", reject);
    server.listen(0, "127.0.0.1", () => {
      const addr = server.address();
      const port = typeof addr === "object" && addr ? addr.port : 0;
      resolve({ server, url: `http://127.0.0.1:${port}/v1` });
    });
  });
}

async function waitForHealth(baseUrl, token, timeoutMs = 15000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    try {
      const resp = await fetch(`${baseUrl}/v1/health`, {
        headers: { Authorization: `Bearer ${token}` },
      });
      if (resp.ok) {
        const json = await resp.json();
        if (json?.status === "ok" || json?.status === "healthy") {
          return;
        }
      }
    } catch {
      // retry until deadline
    }
    await new Promise((r) => setTimeout(r, 50));
  }
  throw new Error(`Timed out waiting for philo-server /v1/health at ${baseUrl}`);
}

async function main() {
  const tempRoot = fs.mkdtempSync(path.join(os.tmpdir(), "philo-tsx-live-"));
  fs.chmodSync(tempRoot, 0o700);
  const serverDataDir = path.join(tempRoot, "server-data");
  const clientLocalDir = path.join(tempRoot, "client-local");
  fs.mkdirSync(serverDataDir, { mode: 0o700 });
  fs.mkdirSync(clientLocalDir, { mode: 0o700 });

  let mockServer = null;
  let serverProc = null;

  const cleanup = () => {
    if (serverProc && !serverProc.killed) {
      try {
        serverProc.kill("SIGTERM");
      } catch {
        // ignore
      }
    }
    if (mockServer) {
      try {
        mockServer.close();
      } catch {
        // ignore
      }
    }
    try {
      fs.rmSync(tempRoot, { recursive: true, force: true });
    } catch {
      // ignore
    }
  };

  process.on("SIGINT", () => {
    cleanup();
    process.exit(130);
  });
  process.on("SIGTERM", () => {
    cleanup();
    process.exit(143);
  });

  try {
    const home = os.homedir();
    const goBin = resolveBinary(
      "go",
      path.join(home, ".local/share/mise/installs/go/1.27.3/bin/go"),
    );
    const nshBin = resolveBinary(
      "nsh",
      path.join(home, ".local/share/mise/installs/nsh/0.12.0/bin/nsh"),
    );

    const mock = await startMockLlmServer();
    mockServer = mock.server;

    const binPath = path.join(tempRoot, "philo-server");
    const buildRes = spawnSync(goBin, ["build", "-o", binPath, "./cmd/philo-server"], {
      cwd: serverDir,
      stdio: "inherit",
      env: { ...process.env, CGO_ENABLED: "0" },
    });
    if (buildRes.status !== 0) {
      throw new Error(`go build philo-server failed with exit code ${buildRes.status}`);
    }

    const port = await pickEphemeralPort();
    const serverAddr = `127.0.0.1:${port}`;
    const serverUrl = `http://${serverAddr}`;

    const serverEnv = { ...process.env };
    delete serverEnv.PHILO_DATABASE_URL;
    serverEnv.PHILO_DATA_DIR = serverDataDir;
    serverEnv.PHILO_HTTP_ADDR = serverAddr;
    serverEnv.PHILO_AUTH_CREDENTIALS = TEST_CREDS;

    serverProc = spawn(binPath, [], {
      cwd: clientLocalDir,
      env: serverEnv,
      stdio: "ignore",
    });

    await waitForHealth(serverUrl, TEST_TOKEN);

    // Seed a temporary endpoint carrying the ephemeral loopback mock LLM URL so
    // the sandboxed NSH test runner discovers mock.url via philo-server without
    // adding test-only env vars to production desktop/nsh.json.
    const seedResp = await fetch(`${serverUrl}/v1/model-endpoints`, {
      method: "POST",
      headers: {
        Authorization: `Bearer ${TEST_TOKEN}`,
        "Content-Type": "application/json",
      },
      body: JSON.stringify({
        id: "live-harness-mock-seed",
        label: "Harness Mock LLM Seed",
        dialect: "openai-chat",
        baseUrl: mock.url,
        allowPlainHttp: true,
      }),
    });
    if (!seedResp.ok) {
      throw new Error(`Failed to seed mock LLM endpoint (${seedResp.status}): ${await seedResp.text()}`);
    }

    const testEnv = {
      ...process.env,
      PHILO_SERVER_URL: serverUrl,
      PHILO_ACTOR_TOKEN: TEST_TOKEN,
    };

    const testExitCode = await new Promise((resolve, reject) => {
      const child = spawn(nshBin, ["test", "tests/live_sync.test.ts"], {
        cwd: desktopDir,
        env: testEnv,
        stdio: "inherit",
      });
      child.on("error", reject);
      child.on("exit", (code) => resolve(code ?? 1));
    });

    const localFiles = fs.readdirSync(clientLocalDir);
    if (localFiles.length !== 0) {
      throw new Error(
        `Pure remote client wrote unexpected local files in ${clientLocalDir}: ${localFiles.join(", ")}`,
      );
    }

    if (testExitCode !== 0) {
      process.exitCode = testExitCode;
    }
  } finally {
    cleanup();
  }
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
