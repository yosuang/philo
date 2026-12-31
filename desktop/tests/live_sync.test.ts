import process from "process";
import { describe, expect, open, test } from "nsh/test";

const LIVE_TOKEN = "pr6-live-actor-token";

describe("live philo-server integration and snapshot performance", () => {
  const isLive =
    (process.env.PHILO_SERVER_URL ?? "").startsWith("http://127.0.0.1:") &&
    process.env.PHILO_ACTOR_TOKEN === LIVE_TOKEN;
  const liveTest = isLive ? test : test.skip;

  liveTest("streaming, offline timer wake, reconnect catch-up, CRUD, 200-message snapshot perf, and real App.tsx UI", async () => {
    // 1. Run full live protocol + WS streaming + offline timer + 200-msg snapshot benchmark inside live network VM
    const driver = await open("./live_sync_driver.tsx", {
      platform: "macos",
      width: 600,
      height: 400,
      network: "live",
    });

    await driver.waitUntil(
      () => {
        const texts = driver.texts();
        return texts.some((t) => t.startsWith("PASS:") || t.startsWith("FAIL:"));
      },
      { timeout: 45000 },
    );

    const outcome = driver.texts().find((t) => t.startsWith("PASS:") || t.startsWith("FAIL:")) ?? "";
    console.log(outcome);
    expect(outcome.startsWith("PASS:")).toBe(true);

    // 2. Boot the actual Philo desktop App.tsx against the live philo-server and verify live UI streaming
    const app = await open("../App.tsx", {
      platform: "macos",
      width: 1200,
      height: 800,
      network: "live",
    });

    await app.waitFor("text:Atlas Prime", { timeout: 10000 });
    await app.waitFor("text:/Live streaming reply #1 from philo-server/", { timeout: 10000 });
    await app.waitFor("text:/Offline timer wake processed while desktop was closed/", { timeout: 10000 });

    // Send a live message directly from the desktop UI composer and verify live WS reply renders
    await app.type("id:composer", "Live UI roundtrip check");
    await app.press("id:send-btn");
    await app.waitFor("text:Live UI roundtrip check", { timeout: 10000 });
    await app.waitFor("text:/Live streaming reply #/", { timeout: 10000 });
  }, 60000);
});
