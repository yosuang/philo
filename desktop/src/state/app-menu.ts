import { effect, platform } from "nsh";
import { Application, currentWindow, isAvailable as hasWindow, Menu, type MenuItem } from "nsh/desktop";
import type { AppearanceChoice } from "./types";
import type { Store } from "./store";

export interface MenuHostState {
  appearance: AppearanceChoice;
  sidebarShown: boolean;
  detailsShown: boolean;
  openSettings: () => void;
  openNewAgent: () => void;
  openSearch: () => void;
  setAppearance: (choice: AppearanceChoice) => void;
  toggleSidebar: () => void;
  toggleDetails: () => void;
}

export function buildAppMenu(state: MenuHostState, os: string): MenuItem[] {
  const sep: MenuItem = { type: "separator" };
  const editMenu: MenuItem = {
    label: "Edit",
    submenu: [
      { role: "undo" },
      { role: "redo" },
      sep,
      { role: "cut" },
      { role: "copy" },
      { role: "paste" },
      { role: "selectAll" },
      sep,
      { label: "Find…", shortcut: "mod+f", onSelect: state.openSearch },
    ],
  };

  const viewMenu: MenuItem = {
    label: "View",
    submenu: [
      {
        label: "Light Appearance",
        checked: state.appearance === "light",
        onSelect: () => state.setAppearance("light"),
      },
      {
        label: "Dark Appearance",
        checked: state.appearance === "dark",
        onSelect: () => state.setAppearance("dark"),
      },
      {
        label: "System Appearance",
        checked: state.appearance === "system",
        onSelect: () => state.setAppearance("system"),
      },
      sep,
      {
        label: "Sidebar",
        shortcut: "mod+shift+b",
        checked: state.sidebarShown,
        onSelect: state.toggleSidebar,
      },
      {
        label: "Details",
        shortcut: "mod+shift+d",
        checked: state.detailsShown,
        onSelect: state.toggleDetails,
      },
      sep,
      { role: "toggleFullScreen" },
    ],
  };

  if (os === "macos") {
    return [
      {
        label: "Philo",
        submenu: [
          { role: "about" },
          sep,
          { label: "Settings…", shortcut: "mod+,", onSelect: state.openSettings },
          sep,
          { role: "hide" },
          { role: "hideOthers" },
          { role: "showAll" },
          sep,
          { role: "quit" },
        ],
      },
      {
        label: "File",
        submenu: [
          { label: "New Bot…", shortcut: "mod+n", onSelect: state.openNewAgent },
          sep,
          { role: "close" },
        ],
      },
      editMenu,
      viewMenu,
      {
        label: "Window",
        submenu: [{ role: "minimize" }, { role: "zoom" }],
      },
    ];
  }

  return [
    {
      label: "File",
      submenu: [
        { label: "New Bot…", shortcut: "mod+n", onSelect: state.openNewAgent },
        { label: "Settings…", shortcut: "mod+,", onSelect: state.openSettings },
        sep,
        { role: "quit" },
      ],
    },
    editMenu,
    viewMenu,
  ];
}

export function setupAppMenu(store: Store): void {
  if (!hasWindow) return;
  effect(() => {
    Menu.setApplicationMenu(
      buildAppMenu(
        {
          appearance: store.appearance(),
          sidebarShown: !store.sidebarCollapsed(),
          detailsShown: store.detailsOpen(),
          openSettings: () => store.openSettings(),
          openNewAgent: () => store.openNewAgent(),
          openSearch: () => store.openSearch(),
          setAppearance: (choice) => store.setAppearance(choice),
          toggleSidebar: () => store.toggleSidebar(),
          toggleDetails: () => store.toggleDetails(),
        },
        platform.os,
      ),
    );
  });
}

/**
 * Matches macOS desktop app ergonomics (as in huacnlee/noop): closing the main window hides it
 * so background sync stays alive and clicking the Dock icon restores it.
 */
export function keepMainWindow(): void {
  if (!hasWindow || platform.os !== "macos") return;
  const main = currentWindow();
  main.set({ closeOnPress: false });
  main.on("closePress", () => main.hide());
  Application.on("reopen", () => main.focus());
}
