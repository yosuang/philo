import { describe, expect, open, test } from "nsh/test";

describe("main window lifecycle", () => {
  test("on macOS closing hides the main window and Dock reopen restores it", async () => {
    const app = await open("../App.tsx", { platform: "macos", network: {}, width: 1200, height: 800 });
    await app.waitUntil(() => app.window("main").state()?.visible === true);
    await app.window("main").pressClose();
    await app.waitUntil(() => app.window("main").state()?.visible === false);
    expect(app.windowIds()).toEqual(["main"]);
    expect(app.quit()).toBe(false);
    await app.reopen();
    await app.waitUntil(() => app.window("main").state()?.visible === true);
    expect(app.windowIds()).toEqual(["main"]);
  });

  test("on Windows closing quits the application", async () => {
    const app = await open("../App.tsx", { platform: "windows", network: {}, width: 1200, height: 800 });
    await app.window("main").pressClose();
    await app.waitUntil(() => app.window("main").state() === null);
    expect(app.quit()).toBe(true);
  });
});
