import { describe, expect, test } from "nsh/test";
import type { MenuItem } from "nsh/desktop";
import { buildAppMenu, type MenuHostState } from "../src/state/app-menu";
import type { AppearanceChoice } from "../src/state/types";

type ActionItem = Exclude<MenuItem, { type: "separator" }>;
type MenuEntry = MenuItem | false | null | undefined;

function isAction(item: MenuEntry): item is ActionItem {
  return item !== null && item !== undefined && item !== false && !("type" in item && item.type === "separator");
}

function findByLabel(items: readonly MenuEntry[], label: string): ActionItem {
  const found = items.find((m): m is ActionItem => isAction(m) && m.label === label);
  if (!found) throw new Error(`Menu item not found: ${label}`);
  return found;
}

function makeState(overrides: Partial<MenuHostState> = {}): MenuHostState {
  return {
    appearance: "system",
    sidebarShown: true,
    detailsShown: false,
    openSettings: () => {},
    openNewAgent: () => {},
    openSearch: () => {},
    setAppearance: (_choice: AppearanceChoice) => {},
    toggleSidebar: () => {},
    toggleDetails: () => {},
    ...overrides,
  };
}

describe("application menu", () => {
  test("macOS menu includes app menu with Settings, File, Edit, View, and Window", () => {
    const items = buildAppMenu(makeState({ appearance: "dark", detailsShown: true }), "macos");
    const labels = items.filter(isAction).map((m) => m.label);
    expect(labels).toEqual(["Philo", "File", "Edit", "View", "Window"]);

    const viewMenu = findByLabel(items, "View");
    const darkItem = findByLabel(viewMenu.submenu!, "Dark Appearance");
    const lightItem = findByLabel(viewMenu.submenu!, "Light Appearance");
    const detailsItem = findByLabel(viewMenu.submenu!, "Details");
    expect(darkItem.checked).toBe(true);
    expect(lightItem.checked).toBe(false);
    expect(detailsItem.checked).toBe(true);
  });

  test("Linux/Windows menu omits macOS app menu and puts Settings/Quit under File", () => {
    const items = buildAppMenu(makeState(), "linux");
    const labels = items.filter(isAction).map((m) => m.label);
    expect(labels).toEqual(["File", "Edit", "View"]);

    const fileMenu = findByLabel(items, "File");
    const sub = fileMenu.submenu!.filter(isAction);
    expect(sub.some((m) => m.label === "Settings…")).toBe(true);
    expect(sub.some((m) => m.role === "quit")).toBe(true);
  });

  test("menu item callbacks wire through cleanly", () => {
    const events: string[] = [];
    const items = buildAppMenu(
      makeState({
        openNewAgent: () => events.push("newBot"),
        setAppearance: (c: AppearanceChoice) => events.push(`theme:${c}`),
      }),
      "macos",
    );
    const fileMenu = findByLabel(items, "File");
    findByLabel(fileMenu.submenu!, "New Bot…").onSelect!();

    const viewMenu = findByLabel(items, "View");
    findByLabel(viewMenu.submenu!, "Light Appearance").onSelect!();

    expect(events).toEqual(["newBot", "theme:light"]);
  });
});
