import { cleanup, ErrorBoundary, keymap, mount, Text, View } from "nsh";
import { currentWindow, isAvailable as hasDesktop } from "nsh/desktop";
import { keepMainWindow, setupAppMenu } from "./src/state/app-menu";
import { createStore } from "./src/state/store";
import { Shell } from "./src/pages/Shell";
import { colors, layout, TextButton } from "./src/ui";

export function App() {
  const store = createStore();
  void store.boot();
  cleanup(() => store.dispose());

  if (hasDesktop) {
    const win = currentWindow();
    win.set({
      title: "Philo",
      titleBar: { style: "hidden", height: layout.barHeight },
      minSize: { width: 720, height: 540 },
    });
    win.setBounds({ size: { width: 1120, height: 760 } });
    keepMainWindow();
  }

  setupAppMenu(store);

  keymap.bind("escape", () => store.dismissTop());
  keymap.bind("mod+f", () => store.openSearch());
  keymap.bind("mod+n", () => store.openNewAgent());
  keymap.bind("mod+,", () => store.openSettings());
  keymap.bind("mod+shift+b", () => store.toggleSidebar());
  keymap.bind("mod+shift+d", () => store.toggleDetails());

  return (
    <ErrorBoundary
      fallback={(_error, reset) => (
        <View
          style={{
            flex: 1,
            alignItems: "center",
            justifyContent: "center",
            padding: 24,
            gap: 12,
            backgroundColor: colors.background,
          }}
        >
          <Text style={{ fontSize: 16, fontWeight: "600", color: colors.foreground }}>
            Something went wrong in the Philo interface.
          </Text>
          <TextButton label="Reload view" filled onPress={reset} />
        </View>
      )}
    >
      <View style={{ flex: 1, backgroundColor: colors.background }}>
        <Shell store={store} />
      </View>
    </ErrorBoundary>
  );
}

mount(App);
