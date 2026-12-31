import { View, windowSize } from "nsh";
import type { Store } from "../state/store";
import { colors, layout } from "../ui";
import { ChatColumn } from "./ChatColumn";
import { DetailsDrawer } from "./DetailsDrawer";
import { SettingsShell } from "./SettingsShell";
import { Sidebar } from "./Sidebar";

export function isSidebarHidden(store: Store): boolean {
  if (store.sidebarCollapsed()) return true;
  return store.detailsOpen() && windowSize().width < layout.narrowWithDetails;
}

export function revealSidebar(store: Store): void {
  if (store.sidebarCollapsed()) {
    store.sidebarCollapsed.set(false);
  } else if (store.detailsOpen()) {
    store.closeDetails();
  }
}

export function Shell(props: { store: Store }) {
  return (
    <View
      style={{
        flex: 1,
        overflow: "hidden",
        backgroundColor: colors.background,
      }}
    >
      <If
        when={props.store.route() === "settings"}
        else={
          <View style={{ flex: 1, flexDirection: "row", overflow: "hidden" }}>
            <Sidebar store={props.store} visible={!isSidebarHidden(props.store)} />
            <ChatColumn
              store={props.store}
              sidebarHidden={isSidebarHidden(props.store)}
              onRevealSidebar={() => revealSidebar(props.store)}
            />
            <DetailsDrawer store={props.store} />
          </View>
        }
      >
        <SettingsShell store={props.store} />
      </If>
    </View>
  );
}
