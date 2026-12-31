import { platform, Scroll, signal, Text, View, windowSize, type Signal } from "nsh";
import {
  Button as BaseButton,
  Collapsible,
  Dialog,
  Select,
  Tab,
  Tabs,
  type SelectEntry,
} from "nsh/base";
import { isAvailable as hasDesktop, titleBar } from "nsh/desktop";
import { dialectTitle, discoveredModelLabel, endpointDisplayName } from "../state/protocol";
import type { Store } from "../state/store";
import {
  SUPPORTED_DIALECTS,
  type AppearanceChoice,
  type DiscoveredModel,
  type ModelEndpoint,
  type SettingsTab,
} from "../state/types";
import {
  ActionButton,
  alpha,
  Badge,
  colors,
  confirmDestructive,
  duration,
  focusRing,
  font,
  GroupCard,
  GroupDivider,
  Icon,
  IconButton,
  isDark,
  Keycap,
  layout,
  QuietText,
  radius,
  SectionLabel,
  SelectTrigger,
  SettingRow,
  SettingsInput,
  SettingsPaneHeader,
  SettingsSectionHeading,
  StatusDot,
  ToggleSwitch,
  type IconName,
} from "../ui";

const SETTINGS_TABS: readonly { id: SettingsTab; label: string; icon: IconName }[] = [
  { id: "general", label: "General", icon: "sliders" },
  { id: "server", label: "Server", icon: "server" },
  { id: "models", label: "Models", icon: "cpu" },
];

const APPEARANCES: readonly { id: AppearanceChoice; label: string; icon: IconName }[] = [
  { id: "system", label: "System", icon: "monitor" },
  { id: "light", label: "Light", icon: "sun" },
  { id: "dark", label: "Dark", icon: "moon" },
];

function titleBarInset(): { left: number; right: number } {
  if (!hasDesktop) return { left: 0, right: 0 };
  const tb = titleBar();
  return { left: tb.left, right: tb.right };
}

export function SettingsShell(props: { store: Store }) {
  const isCompact = () => windowSize().width < layout.compactSettingsWidth;
  return (
    <View
      testID="settings-shell"
      style={{
        flex: 1,
        minHeight: 0,
        minWidth: 0,
        height: "100%",
        overflow: "hidden",
        backgroundColor: colors.background,
      }}
    >
      <If when={isCompact()} else={<SplitShell store={props.store} />}>
        <CompactShell store={props.store} />
      </If>
      <EndpointEditorDialog store={props.store} />
    </View>
  );
}

function SplitShell(props: { store: Store }) {
  return (
    <View style={{ flex: 1, minHeight: 0, flexDirection: "row", overflow: "hidden" }}>
      <SettingsSidebar store={props.store} />
      <ContentColumn store={props.store} />
    </View>
  );
}

function SettingsSidebar(props: { store: Store }) {
  return (
    <View
      style={{
        width: layout.settingsSidebarWidth,
        flexShrink: 0,
        height: "100%",
        overflow: "hidden",
        backgroundColor: colors.sidebar,
        borderRightWidth: 0.5,
        borderRightColor: colors.sidebarBorder,
      }}
    >
      <View desktop={{ windowDrag: true }} style={{ width: "100%", height: layout.barHeight, flexShrink: 0 }} />
      <View style={{ flex: 1, minHeight: 0, paddingHorizontal: 12, paddingBottom: 12, gap: 14 }}>
        <BaseButton
          testID="settings-back-btn"
          accessibilityLabel="Back to chat"
          onPress={() => props.store.openChat()}
          hoverStyle={{ backgroundColor: colors.sidebarAccent }}
          activeStyle={{ opacity: 0.84 }}
          focusVisibleStyle={focusRing(1)}
          style={{
            width: "100%",
            height: 32,
            paddingHorizontal: 10,
            borderRadius: radius.control,
            flexDirection: "row",
            alignItems: "center",
            gap: 7,
            cursor: "pointer",
            transitionProperty: "background-color, opacity",
            transitionDuration: duration.quick,
          }}
        >
          <Icon name="arrow-left" size={14} tint={colors.mutedForeground} />
          <Text style={{ fontSize: font.control, fontWeight: "500", color: colors.sidebarForeground }}>
            Back to app
          </Text>
        </BaseButton>

        <View style={{ flex: 1, gap: 6 }}>
          <Text
            style={{
              paddingHorizontal: 10,
              fontSize: font.xs,
              fontWeight: "600",
              color: colors.mutedForeground,
            }}
          >
            Settings
          </Text>
          <Tabs
            orientation="vertical"
            style={{ gap: 2 }}
            indicatorStyle={{
              left: 0,
              right: 0,
              borderRadius: 9,
              borderWidth: 0.5,
              borderColor: colors.sidebarBorder,
              backgroundColor: colors.sidebarAccent,
            }}
          >
            <Each of={SETTINGS_TABS} key={(entry) => entry.id}>
              {(entry) => {
                const selected = () => props.store.settingsTab() === entry().id;
                return (
                  <Tab
                    testID={`settings-tab-${entry().id}`}
                    selected={selected()}
                    onPress={() => props.store.settingsTab.set(entry().id)}
                    hoverStyle={{ backgroundColor: alpha(colors.sidebarAccent, 0.55) }}
                    focusVisibleStyle={focusRing(1)}
                    style={{
                      width: "100%",
                      height: 34,
                      flexDirection: "row",
                      alignItems: "center",
                      gap: 9,
                      paddingHorizontal: 10,
                      borderRadius: 9,
                      cursor: "pointer",
                    }}
                  >
                    <Icon
                      name={entry().icon}
                      size={15}
                      tint={selected() ? colors.sidebarForeground : colors.mutedForeground}
                    />
                    <Text
                      style={{
                        flex: 1,
                        fontSize: font.control,
                        fontWeight: "500",
                        color: selected() ? colors.sidebarForeground : colors.mutedForeground,
                      }}
                    >
                      {entry().label}
                    </Text>
                    <If when={entry().id === "models" && props.store.endpoints().length > 0}>
                      <Text style={{ fontSize: font.badge, fontWeight: "500", color: colors.mutedForeground }}>
                        {String(props.store.endpoints().length)}
                      </Text>
                    </If>
                  </Tab>
                );
              }}
            </Each>
          </Tabs>
        </View>
      </View>

      <View
        style={{
          width: "100%",
          padding: 10,
          borderTopWidth: 0.5,
          borderTopColor: colors.sidebarBorder,
        }}
      >
        <BaseButton
          accessibilityLabel="Open server settings"
          onPress={() => props.store.settingsTab.set("server")}
          hoverStyle={{ backgroundColor: colors.sidebarAccent }}
          focusVisibleStyle={focusRing(1)}
          style={{
            width: "100%",
            paddingHorizontal: 8,
            paddingVertical: 6,
            borderRadius: radius.control,
            flexDirection: "row",
            alignItems: "center",
            gap: 8,
            cursor: "pointer",
            transitionProperty: "background-color",
            transitionDuration: duration.quick,
          }}
        >
          <StatusDot badge={props.store.connectionBadge()} />
          <View style={{ flex: 1, minWidth: 0, gap: 1 }}>
            <Text
              style={{
                fontSize: font.sm,
                fontWeight: "500",
                color: colors.sidebarForeground,
                numberOfLines: 1,
              }}
            >
              {props.store.connectionBadge()}
            </Text>
            <Text style={{ fontSize: font.badge, color: colors.mutedForeground, numberOfLines: 1 }}>
              {props.store.hostLabel()}
            </Text>
          </View>
        </BaseButton>
      </View>
    </View>
  );
}

function ContentColumn(props: { store: Store }) {
  return (
    <View style={{ flex: 1, minWidth: 0, minHeight: 0, height: "100%", overflow: "hidden" }}>
      <View
        desktop={{ windowDrag: true }}
        style={{
          width: "100%",
          height: layout.barHeight,
          flexShrink: 0,
          flexDirection: "row",
          alignItems: "center",
          justifyContent: "flex-end",
          paddingRight: titleBarInset().right + 14,
        }}
      >
        <IconButton
          testID="settings-close-btn"
          label="Close settings (Esc)"
          icon="close"
          onPress={() => props.store.openChat()}
        />
      </View>
      <SettingsNoticeBanner store={props.store} />
      <PaneScroll store={props.store} />
    </View>
  );
}

function CompactShell(props: { store: Store }) {
  return (
    <View style={{ flex: 1, minHeight: 0, overflow: "hidden" }}>
      <View
        desktop={{ windowDrag: true }}
        style={{
          width: "100%",
          height: layout.barHeight,
          flexShrink: 0,
          flexDirection: "row",
          alignItems: "center",
          justifyContent: "space-between",
          paddingLeft: titleBarInset().left + 12,
          paddingRight: titleBarInset().right + 12,
          borderBottomWidth: 0.5,
          borderBottomColor: colors.border,
        }}
      >
        <ActionButton
          testID="settings-back-btn"
          label="Back"
          icon="arrow-left"
          variant="ghost"
          size="sm"
          onPress={() => props.store.openChat()}
        />
        <Text style={{ fontSize: font.row, fontWeight: "600", color: colors.foreground }}>
          Settings
        </Text>
        <IconButton
          testID="settings-close-btn"
          label="Close settings"
          icon="close"
          onPress={() => props.store.openChat()}
        />
      </View>

      <View
        style={{
          width: "100%",
          paddingHorizontal: 20,
          paddingVertical: 10,
          borderBottomWidth: 0.5,
          borderBottomColor: colors.border,
        }}
      >
        <Tabs
          orientation="horizontal"
          style={{
            flexDirection: "row",
            alignSelf: "flex-start",
            gap: 2,
            padding: 3,
            borderRadius: 9,
            borderWidth: 0.5,
            borderColor: colors.border,
            backgroundColor: colors.muted,
          }}
          indicatorStyle={{
            top: 3,
            bottom: 3,
            borderRadius: 6,
            backgroundColor: isDark(props.store.appearance()) ? colors.accent : colors.card,
            boxShadow: "0 1px 2px rgba(0,0,0,0.06)",
          }}
        >
          <Each of={SETTINGS_TABS} key={(entry) => entry.id}>
            {(entry) => {
              const selected = () => props.store.settingsTab() === entry().id;
              return (
                <Tab
                  testID={`settings-tab-${entry().id}`}
                  selected={selected()}
                  onPress={() => props.store.settingsTab.set(entry().id)}
                  focusVisibleStyle={focusRing(1)}
                  style={{
                    flexDirection: "row",
                    alignItems: "center",
                    gap: 6,
                    paddingHorizontal: 11,
                    paddingVertical: 5,
                    borderRadius: 6,
                    cursor: "pointer",
                  }}
                >
                  <Icon
                    name={entry().icon}
                    size={14}
                    tint={selected() ? colors.foreground : colors.mutedForeground}
                  />
                  <Text
                    style={{
                      fontSize: font.sm,
                      fontWeight: "500",
                      color: selected() ? colors.foreground : colors.mutedForeground,
                    }}
                  >
                    {entry().label}
                  </Text>
                </Tab>
              );
            }}
          </Each>
        </Tabs>
      </View>

      <SettingsNoticeBanner store={props.store} />
      <PaneScroll store={props.store} />
    </View>
  );
}

function SettingsNoticeBanner(props: { store: Store }) {
  return (
    <If when={props.store.bannerText() && !props.store.endpointEditorOpen()}>
      <View style={{ width: "100%", alignItems: "center", paddingHorizontal: 32, paddingBottom: 6 }}>
        <View
          style={{
            width: "100%",
            maxWidth: layout.settingsContentMaxWidth,
            paddingHorizontal: 13,
            paddingVertical: 8,
            borderRadius: radius.field,
            borderWidth: 0.5,
            borderColor: colors.border,
            backgroundColor: colors.card,
            flexDirection: "row",
            alignItems: "center",
            gap: 8,
          }}
        >
          <Text style={{ flex: 1, numberOfLines: 2, fontSize: 12.5, color: colors.foreground }}>
            {props.store.bannerText() ?? ""}
          </Text>
          <IconButton
            label="Dismiss notice"
            icon="close"
            onPress={() => props.store.dismissBanner()}
          />
        </View>
      </View>
    </If>
  );
}

function PaneScroll(props: { store: Store }) {
  return (
    <Scroll style={{ flex: 1, minHeight: 0, minWidth: 0 }}>
      <View
        style={{
          width: "100%",
          maxWidth: layout.settingsContentMaxWidth,
          alignSelf: "center",
          paddingHorizontal: 32,
          paddingTop: 8,
          paddingBottom: 36,
          gap: 24,
        }}
      >
        <If when={props.store.settingsTab() === "general"}>
          <GeneralPane store={props.store} />
        </If>
        <If when={props.store.settingsTab() === "server"}>
          <ServerPane store={props.store} />
        </If>
        <If when={props.store.settingsTab() === "models"}>
          <ModelsPane store={props.store} />
        </If>
      </View>
    </Scroll>
  );
}

function GeneralPane(props: { store: Store }) {
  const modKey = platform.os === "macos" ? "⌘" : "Ctrl";
  const shortcuts: readonly [string, string][] = [
    ["New bot", `${modKey} N`],
    ["Search bots", `${modKey} F`],
    ["Open settings", `${modKey} ,`],
    ["Toggle sidebar", `${modKey} ⇧ B`],
    ["Toggle details", `${modKey} ⇧ D`],
    ["Dismiss or go back", "Esc"],
  ];

  return (
    <View style={{ width: "100%", gap: 24 }}>
      <SettingsPaneHeader title="General" subtitle="Appearance and desktop preferences." />
      <View style={{ width: "100%", gap: 8 }}>
        <SettingsSectionHeading title="Appearance" />
        <GroupCard>
          <SettingRow
            title="Theme"
            description="Follow the system setting or pick light or dark."
            trailing={<AppearanceSegmented store={props.store} />}
          />
        </GroupCard>
      </View>
      <View style={{ width: "100%", gap: 8 }}>
        <SettingsSectionHeading title="Keyboard shortcuts" />
        <GroupCard>
          <Each of={shortcuts} key={(s) => s[0]}>
            {(entry, idx) => (
              <View style={{ width: "100%" }}>
                <If when={idx() > 0}>
                  <GroupDivider />
                </If>
                <View
                  style={{
                    width: "100%",
                    flexDirection: "row",
                    alignItems: "center",
                    justifyContent: "space-between",
                    paddingHorizontal: 16,
                    paddingVertical: 10.5,
                  }}
                >
                  <Text style={{ fontSize: font.control, color: colors.foreground }}>
                    {entry()[0]}
                  </Text>
                  <Keycap label={entry()[1]} />
                </View>
              </View>
            )}
          </Each>
        </GroupCard>
      </View>
    </View>
  );
}

function AppearanceSegmented(props: { store: Store }) {
  return (
    <Tabs
      orientation="horizontal"
      style={{
        flexDirection: "row",
        flexShrink: 0,
        gap: 2,
        padding: 3,
        borderRadius: 9,
        borderWidth: 0.5,
        borderColor: colors.border,
        backgroundColor: colors.muted,
      }}
      indicatorStyle={{
        top: 3,
        bottom: 3,
        borderRadius: 6,
        backgroundColor: isDark(props.store.appearance()) ? colors.accent : colors.card,
        boxShadow: "0 1px 2px rgba(0,0,0,0.06)",
      }}
    >
      <Each of={APPEARANCES} key={(c) => c.id}>
        {(choice) => {
          const selected = () => props.store.appearance() === choice().id;
          return (
            <Tab
              testID={`appearance-${choice().id}`}
              selected={selected()}
              onPress={() => props.store.setAppearance(choice().id)}
              focusVisibleStyle={focusRing(1)}
              style={{
                flexDirection: "row",
                alignItems: "center",
                gap: 5,
                paddingHorizontal: 10,
                paddingVertical: 5,
                borderRadius: 6,
                cursor: "pointer",
              }}
            >
              <Icon
                name={choice().icon}
                size={13}
                tint={selected() ? colors.foreground : colors.mutedForeground}
              />
              <Text
                style={{
                  fontSize: font.sm,
                  fontWeight: "500",
                  color: selected() ? colors.foreground : colors.mutedForeground,
                }}
              >
                {choice().label}
              </Text>
            </Tab>
          );
        }}
      </Each>
    </Tabs>
  );
}

function VisibilityToggle(props: { visible: Signal<boolean>; target: string; testID?: string }) {
  return (
    <BaseButton
      testID={props.testID}
      accessibilityLabel={props.visible() ? `Hide ${props.target}` : `Show ${props.target}`}
      onPress={() => props.visible.update((v) => !v)}
      hoverStyle={{ backgroundColor: colors.accent }}
      activeStyle={{ opacity: 0.85 }}
      focusVisibleStyle={focusRing(1)}
      style={{
        width: 34,
        height: 34,
        borderRadius: radius.control,
        flexDirection: "row",
        alignItems: "center",
        justifyContent: "center",
        cursor: "pointer",
        borderWidth: 0.5,
        borderColor: colors.input,
        backgroundColor: colors.card,
        transitionProperty: "background-color, opacity",
        transitionDuration: duration.quick,
      }}
    >
      <Icon name={props.visible() ? "eye-off" : "eye"} size={15} tint={colors.mutedForeground} />
    </BaseButton>
  );
}

function ServerPane(props: { store: Store }) {
  const showToken = signal(false);

  return (
    <View style={{ width: "100%", gap: 24 }}>
      <SettingsPaneHeader title="Server" subtitle="Connect to a local or remote philo-server instance." />

      <View style={{ width: "100%", gap: 8 }}>
        <SettingsSectionHeading title="Status" />
        <GroupCard>
          <View
            style={{
              width: "100%",
              flexDirection: "row",
              alignItems: "center",
              justifyContent: "space-between",
              gap: 12,
              paddingHorizontal: 16,
              paddingVertical: 14,
            }}
          >
            <View style={{ flex: 1, minWidth: 0, gap: 4 }}>
              <View style={{ flexDirection: "row", alignItems: "center", gap: 8 }}>
                <StatusDot badge={props.store.connectionBadge()} />
                <Text style={{ fontSize: 14, fontWeight: "600", color: colors.foreground }}>
                  {props.store.connectionBadge()}
                </Text>
                <If when={props.store.health()?.driver}>
                  {(driver) => <Badge label={driver()} tone="neutral" />}
                </If>
              </View>
              <QuietText>{`${props.store.hostLabel()} · ${props.store.socketLabel()}`}</QuietText>
            </View>
            <If when={props.store.isConnected() || props.store.authToken().length > 0}>
              <ActionButton
                testID="disconnect-btn"
                label="Disconnect"
                variant="destructive"
                size="sm"
                onPress={() =>
                  confirmDestructive(
                    "Disconnect from server?",
                    "This clears the bearer token from memory and pauses live session sync.",
                    "Disconnect",
                    () => props.store.disconnectAndClearToken(),
                  )
                }
              />
            </If>
          </View>
        </GroupCard>
      </View>

      <View style={{ width: "100%", gap: 8 }}>
        <SettingsSectionHeading title="Connection" />
        <GroupCard>
          <View style={{ width: "100%", paddingHorizontal: 16, paddingVertical: 14, gap: 6 }}>
            <Text style={{ fontSize: font.control, fontWeight: "500", color: colors.foreground }}>
              Server URL
            </Text>
            <SettingsInput
              testID="server-url"
              placeholder="https://api.philo.sh or http://127.0.0.1:8080"
              value={props.store.serverDraft()}
              onChange={(v) => props.store.serverDraft.set(v)}
              onSubmit={() => props.store.saveConnection()}
            />
            <QuietText>Base HTTP(S) address of your philo-server instance.</QuietText>
          </View>
          <GroupDivider />
          <View style={{ width: "100%", paddingHorizontal: 16, paddingVertical: 14, gap: 6 }}>
            <Text style={{ fontSize: font.control, fontWeight: "500", color: colors.foreground }}>
              Bearer token
            </Text>
            <View style={{ flexDirection: "row", alignItems: "center", gap: 6 }}>
              <SettingsInput
                testID="bearer-token"
                placeholder="PHILO_ACTOR_TOKEN"
                masked={!showToken()}
                value={props.store.tokenDraft()}
                onChange={(v) => props.store.tokenDraft.set(v)}
                onSubmit={() => props.store.saveConnection()}
                style={{ flex: 1 }}
              />
              <VisibilityToggle visible={showToken} target="bearer token" testID="toggle-token-vis" />
            </View>
            <QuietText>Kept in memory only; never persisted to disk.</QuietText>
          </View>
          <GroupDivider />
          <View
            style={{
              width: "100%",
              flexDirection: "row",
              alignItems: "center",
              justifyContent: "space-between",
              gap: 12,
              paddingHorizontal: 16,
              paddingVertical: 11,
              backgroundColor: colors.muted,
            }}
          >
            <QuietText>Press Return in either field to reconnect.</QuietText>
            <ActionButton
              testID="connect-btn"
              label="Connect"
              variant="primary"
              size="md"
              disabled={!props.store.serverDraft().trim()}
              onPress={() => props.store.saveConnection()}
            />
          </View>
        </GroupCard>
      </View>
    </View>
  );
}

function ModelsPane(props: { store: Store }) {
  return (
    <View style={{ width: "100%", gap: 24 }}>
      <SettingsPaneHeader
        title="Models"
        subtitle="Configure providers and set the default brain model."
        trailing={
          <ActionButton
            testID="add-endpoint-btn"
            label="Add endpoint"
            icon="plus"
            variant="primary"
            size="md"
            onPress={() => props.store.openNewEndpoint()}
          />
        }
      />
      <PrimaryModelSection store={props.store} />
      <EndpointsSection store={props.store} />
    </View>
  );
}

function PrimaryModelSection(props: { store: Store }) {
  const manualModel = signal(false);
  const hasDiscovered = () => {
    const epId = props.store.bindingEndpointId();
    const list = props.store.discoveredModels()[epId];
    return Array.isArray(list) && list.length > 0;
  };
  const isDirty = () => {
    const ep = props.store.bindingEndpointId().trim();
    const model = props.store.bindingModelId().trim();
    if (!ep || !model) return false;
    const active = props.store.primaryBinding();
    return !active || active.endpointId !== ep || active.modelId !== model;
  };

  return (
    <View style={{ width: "100%", gap: 8 }}>
      <SettingsSectionHeading title="Default model" />
      <GroupCard>
        <View
          style={{
            width: "100%",
            flexDirection: "row",
            alignItems: "center",
            justifyContent: "space-between",
            gap: 12,
            paddingHorizontal: 16,
            paddingVertical: 12,
          }}
        >
          <View style={{ flexDirection: "row", alignItems: "center", gap: 8 }}>
            <Text style={{ fontSize: font.row, fontWeight: "600", color: colors.foreground }}>
              Primary brain
            </Text>
            <Badge label="brain.primary" tone="neutral" />
          </View>
          <If
            when={props.store.primaryBinding()}
            else={<Badge label="Not configured" tone="neutral" />}
          >
            {(binding) => (
              <Badge label={`${binding().endpointId} / ${binding().modelId}`} tone="success" />
            )}
          </If>
        </View>
        <GroupDivider />
        <View style={{ width: "100%", flexDirection: "row", gap: 12, paddingHorizontal: 16, paddingVertical: 14 }}>
          <View style={{ flex: 1, minWidth: 0, gap: 6 }}>
            <SectionLabel label="Endpoint" />
            <If
              when={props.store.endpoints().length > 0}
              else={
                <SettingsInput
                  testID="binding-endpoint-input"
                  placeholder="Endpoint ID"
                  value={props.store.bindingEndpointId()}
                  onChange={(v) => props.store.bindingEndpointId.set(v)}
                />
              }
            >
              <EndpointSelect store={props.store} />
            </If>
          </View>
          <View style={{ flex: 1, minWidth: 0, gap: 6 }}>
            <View style={{ flexDirection: "row", alignItems: "center", justifyContent: "space-between" }}>
              <SectionLabel label="Model" />
              <If when={hasDiscovered()}>
                <BaseButton
                  onPress={() => manualModel.update((v) => !v)}
                  hoverStyle={{ backgroundColor: colors.accent }}
                  style={{ paddingHorizontal: 5, paddingVertical: 1, borderRadius: 5, cursor: "pointer" }}
                >
                  <Text style={{ fontSize: font.badge, fontWeight: "500", color: colors.foreground }}>
                    {manualModel() ? "Pick from list" : "Type custom ID"}
                  </Text>
                </BaseButton>
              </If>
            </View>
            <If
              when={hasDiscovered() && !manualModel()}
              else={
                <SettingsInput
                  testID="binding-model-input"
                  placeholder="e.g. deepseek/deepseek-flash"
                  value={props.store.bindingModelId()}
                  onChange={(v) => props.store.bindingModelId.set(v)}
                  onSubmit={() => props.store.savePrimaryBinding()}
                />
              }
            >
              <DiscoveredModelSelect store={props.store} />
            </If>
          </View>
        </View>
        <GroupDivider />
        <View
          style={{
            width: "100%",
            flexDirection: "row",
            alignItems: "center",
            justifyContent: "space-between",
            gap: 12,
            paddingHorizontal: 16,
            paddingVertical: 11,
            backgroundColor: colors.muted,
          }}
        >
          <QuietText>Used by all bots unless overridden per bot.</QuietText>
          <ActionButton
            testID="save-primary-binding-btn"
            label="Save default"
            variant={isDirty() ? "primary" : "secondary"}
            size="sm"
            disabled={
              !props.store.bindingEndpointId().trim() || !props.store.bindingModelId().trim()
            }
            onPress={() => props.store.savePrimaryBinding()}
          />
        </View>
      </GroupCard>
    </View>
  );
}

function EndpointSelect(props: { store: Store }) {
  const title = () => {
    const cur = props.store.bindingEndpointId();
    const found = props.store.endpoints().find((ep) => ep.id === cur);
    if (found) return endpointDisplayName(found);
    return cur.trim() || "Select an endpoint";
  };

  return (
    <Select
      items={props.store.endpoints().map((ep) => ({
        value: ep.id,
        title: endpointDisplayName(ep),
      }))}
      value={props.store.bindingEndpointId() || null}
      onChange={({ value }) => {
        if (value) props.store.bindingEndpointId.set(value);
      }}
      accessibilityLabel="Default model endpoint"
      offset={4}
      popupStyle={{
        padding: 4,
        borderRadius: radius.field,
        borderWidth: 0.5,
        borderColor: colors.border,
        backgroundColor: colors.popover,
        boxShadow: "0 8px 24px rgba(0,0,0,0.14)",
      }}
      itemClass="rounded-md focus:bg-accent selected:font-medium disabled:opacity-50"
      trigger={
        <SelectTrigger
          label={title()}
          placeholder={!props.store.bindingEndpointId().trim()}
        />
      }
      renderItem={(item: SelectEntry) => (
        <View style={{ flexDirection: "row", alignItems: "center", paddingHorizontal: 8, paddingVertical: 6 }}>
          <Text style={{ fontSize: font.control, color: colors.popoverForeground, numberOfLines: 1 }}>
            {item.title}
          </Text>
        </View>
      )}
    />
  );
}

function DiscoveredModelSelect(props: { store: Store }) {
  const models = () => props.store.discoveredModels()[props.store.bindingEndpointId()] ?? [];
  const title = () => {
    const cur = props.store.bindingModelId();
    const found = models().find((m) => m.id === cur);
    if (found) return discoveredModelLabel(found);
    return cur.trim() || "Pick a discovered model";
  };

  return (
    <Select
      items={models().map((m) => ({ value: m.id, title: discoveredModelLabel(m) }))}
      value={props.store.bindingModelId() || null}
      onChange={({ value }) => {
        if (value) props.store.bindingModelId.set(value);
      }}
      searchable
      searchPlaceholder="Filter models…"
      searchAccessibilityLabel="Filter discovered models"
      searchStyle={{
        margin: 4,
        height: 30,
        paddingHorizontal: 8,
        borderRadius: 6,
        borderWidth: 0.5,
        borderColor: colors.input,
        backgroundColor: colors.background,
        fontSize: font.sm,
        color: colors.foreground,
      }}
      empty={
        <View style={{ paddingHorizontal: 8, paddingVertical: 14, alignItems: "center" }}>
          <QuietText>No matching models</QuietText>
        </View>
      }
      accessibilityLabel="Default model ID"
      offset={4}
      popupStyle={{
        padding: 4,
        borderRadius: radius.field,
        borderWidth: 0.5,
        borderColor: colors.border,
        backgroundColor: colors.popover,
        boxShadow: "0 8px 24px rgba(0,0,0,0.14)",
      }}
      itemClass="rounded-md focus:bg-accent selected:font-medium disabled:opacity-50"
      trigger={
        <SelectTrigger
          label={title()}
          placeholder={!props.store.bindingModelId().trim()}
        />
      }
      renderItem={(item: SelectEntry) => (
        <View style={{ flexDirection: "row", alignItems: "center", paddingHorizontal: 8, paddingVertical: 6 }}>
          <Text style={{ fontSize: font.control, color: colors.popoverForeground, numberOfLines: 1 }}>
            {item.title}
          </Text>
        </View>
      )}
    />
  );
}

function EndpointsSection(props: { store: Store }) {
  return (
    <View style={{ width: "100%", gap: 8 }}>
      <View style={{ width: "100%", flexDirection: "row", alignItems: "center", gap: 8 }}>
        <SettingsSectionHeading title="Model endpoints" />
        <If when={props.store.endpoints().length > 0}>
          <Badge label={String(props.store.endpoints().length)} tone="neutral" />
        </If>
      </View>

      <If
        when={props.store.endpoints().length === 0}
        else={
          <GroupCard>
            <Each of={props.store.endpoints()} key={(ep) => ep.id}>
              {(ep, idx) => <EndpointRow store={props.store} ep={ep()} idx={idx()} />}
            </Each>
          </GroupCard>
        }
      >
        <GroupCard>
          <View
            style={{
              width: "100%",
              paddingHorizontal: 24,
              paddingVertical: 28,
              alignItems: "center",
              gap: 10,
            }}
          >
            <View
              style={{
                width: 40,
                height: 40,
                borderRadius: radius.field,
                backgroundColor: colors.muted,
                alignItems: "center",
                justifyContent: "center",
              }}
            >
              <Icon name="cpu" size={18} tint={colors.mutedForeground} />
            </View>
            <Text style={{ fontSize: 14, fontWeight: "600", color: colors.foreground }}>
              No model endpoints yet
            </Text>
            <Text style={{ fontSize: font.sm, textAlign: "center", maxWidth: 360, color: colors.mutedForeground }}>
              Add an Anthropic Messages, OpenAI Responses, or OpenAI Chat endpoint to connect models.
            </Text>
            <View style={{ paddingTop: 4 }}>
              <ActionButton
                label="Add endpoint"
                icon="plus"
                variant="secondary"
                size="sm"
                onPress={() => props.store.openNewEndpoint()}
              />
            </View>
          </View>
        </GroupCard>
      </If>
    </View>
  );
}

function EndpointRow(props: { store: Store; ep: ModelEndpoint; idx: number }) {
  const discovering = () => props.store.discoveringEndpoint() === props.ep.id;
  const models = () => props.store.discoveredModels()[props.ep.id] ?? [];
  const isDefault = () => props.store.primaryBinding()?.endpointId === props.ep.id;

  return (
    <View style={{ width: "100%" }}>
      <If when={props.idx > 0}>
        <GroupDivider />
      </If>
      <Collapsible
        open={models().length > 0}
        reveal
        content={
          <View style={{ width: "100%", paddingHorizontal: 16, paddingBottom: 14 }}>
            <View
              style={{
                width: "100%",
                padding: 10,
                borderRadius: radius.control,
                borderWidth: 0.5,
                borderColor: colors.border,
                backgroundColor: colors.muted,
                gap: 8,
              }}
            >
              <View style={{ flexDirection: "row", alignItems: "center", justifyContent: "space-between" }}>
                <QuietText>{`${models().length} discovered models`}</QuietText>
                <QuietText>Click to set as default</QuietText>
              </View>
              <View style={{ flexDirection: "row", flexWrap: "wrap", gap: 6 }}>
                <Each of={models()} key={(m) => m.id}>
                  {(m) => <ModelChip store={props.store} epId={props.ep.id} model={m()} />}
                </Each>
              </View>
            </View>
          </View>
        }
      >
        <View
          style={{
            width: "100%",
            flexDirection: "row",
            alignItems: "center",
            justifyContent: "space-between",
            gap: 12,
            paddingHorizontal: 16,
            paddingVertical: 13,
          }}
        >
          <View style={{ flex: 1, minWidth: 0, gap: 4 }}>
            <View style={{ flexDirection: "row", flexWrap: "wrap", alignItems: "center", gap: 6 }}>
              <Text style={{ fontSize: 14, fontWeight: "600", color: colors.foreground, numberOfLines: 1 }}>
                {props.ep.label}
              </Text>
              <Badge label={dialectTitle(props.ep.dialect)} tone="neutral" />
              <If when={isDefault()}>
                <Badge label="Default" tone="success" />
              </If>
              <If when={props.ep.allowPlainHttp}>
                <Badge label="HTTP" tone="info" />
              </If>
            </View>
            <Text style={{ fontSize: font.sm, color: colors.mutedForeground, numberOfLines: 1 }}>
              {props.ep.label.toLowerCase() === props.ep.id.toLowerCase()
                ? props.ep.baseUrl
                : `${props.ep.id} · ${props.ep.baseUrl}`}
            </Text>
          </View>

          <View style={{ flexDirection: "row", alignItems: "center", flexShrink: 0, gap: 4 }}>
            <ActionButton
              testID={`discover-ep-${props.ep.id}`}
              label={discovering() ? "Discovering…" : "Discover"}
              icon="refresh"
              variant="outline"
              size="sm"
              disabled={discovering()}
              onPress={() => props.store.discoverEndpointModels(props.ep.id)}
            />
            <IconButton
              testID={`edit-ep-${props.ep.id}`}
              label="Edit endpoint"
              icon="edit"
              onPress={() => props.store.openEditEndpoint(props.ep)}
            />
            <IconButton
              testID={`delete-ep-${props.ep.id}`}
              label="Delete endpoint"
              icon="trash"
              destructive
              onPress={() =>
                confirmDestructive(
                  `Delete "${props.ep.label}"?`,
                  "Bots bound to this model endpoint will need another endpoint before replying.",
                  "Delete",
                  () => props.store.removeModelEndpoint(props.ep.id),
                )
              }
            />
          </View>
        </View>
      </Collapsible>
    </View>
  );
}

function ModelChip(props: { store: Store; epId: string; model: DiscoveredModel }) {
  const active = () => {
    const b = props.store.primaryBinding();
    return b !== null && b.endpointId === props.epId && b.modelId === props.model.id;
  };
  return (
    <BaseButton
      testID={`model-chip-${props.model.id}`}
      accessibilityLabel={discoveredModelLabel(props.model)}
      onPress={() => props.store.bindPrimaryRole(props.epId, props.model.id)}
      hoverStyle={{ backgroundColor: active() ? alpha(colors.primary, 0.9) : colors.accent }}
      activeStyle={{ opacity: 0.85 }}
      focusVisibleStyle={focusRing(1)}
      style={{
        flexDirection: "row",
        alignItems: "center",
        gap: 5,
        paddingHorizontal: 9,
        paddingVertical: 5,
        borderRadius: radius.controlSm,
        cursor: "pointer",
        borderWidth: 0.5,
        borderColor: active() ? colors.primary : colors.border,
        backgroundColor: active() ? colors.primary : colors.card,
        transitionProperty: "background-color, border-color",
        transitionDuration: duration.quick,
      }}
    >
      <If when={active()}>
        <Icon name="check-plain" size={12} tint={colors.primaryForeground} />
      </If>
      <Text
        style={{
          fontSize: font.sm,
          fontWeight: "500",
          color: active() ? colors.primaryForeground : colors.foreground,
        }}
      >
        {discoveredModelLabel(props.model)}
      </Text>
    </BaseButton>
  );
}

function EndpointEditorDialog(props: { store: Store }) {
  const showApiKey = signal(false);
  const isEditing = () => props.store.endpointEditingId() !== null;

  return (
    <Dialog
      testID="endpoint-editor-dialog"
      open={props.store.endpointEditorOpen()}
      animation="fade"
      accessibilityLabel={isEditing() ? "Edit model endpoint" : "Add model endpoint"}
      onOpenChange={({ open }) => {
        if (!open) props.store.closeEndpointEditor();
      }}
      backdropStyle={{ backgroundColor: "rgba(0,0,0,0.36)" }}
      style={{
        margin: "auto",
        width: 520,
        maxWidth: "92%",
        borderRadius: radius.dialog,
        borderCurve: "continuous",
        borderWidth: 0.5,
        borderColor: colors.border,
        backgroundColor: colors.card,
        boxShadow: "0 16px 40px rgba(0,0,0,0.24)",
        overflow: "hidden",
      }}
    >
      <View
        style={{
          width: "100%",
          flexDirection: "row",
          alignItems: "center",
          justifyContent: "space-between",
          gap: 12,
          paddingHorizontal: 20,
          paddingVertical: 15,
          borderBottomWidth: 0.5,
          borderBottomColor: colors.border,
        }}
      >
        <View style={{ flex: 1, minWidth: 0, gap: 2 }}>
          <Text style={{ fontSize: font.dialogTitle, fontWeight: "600", color: colors.foreground }}>
            {isEditing() ? "Edit model endpoint" : "Add model endpoint"}
          </Text>
          <QuietText>
            Connect Anthropic Messages, OpenAI Responses, or OpenAI Chat APIs.
          </QuietText>
        </View>
        <IconButton
          testID="endpoint-dialog-close"
          label="Close"
          icon="close"
          onPress={() => props.store.closeEndpointEditor()}
        />
      </View>

      <If when={props.store.actionError()}>
        {(err) => (
          <View
            style={{
              marginHorizontal: 20,
              marginTop: 14,
              paddingHorizontal: 12,
              paddingVertical: 9,
              borderRadius: radius.control,
              borderWidth: 0.5,
              borderColor: alpha(colors.destructive, 0.35),
              backgroundColor: alpha(colors.destructive, 0.08),
            }}
          >
            <Text style={{ fontSize: font.sm, color: colors.destructive }}>{err()}</Text>
          </View>
        )}
      </If>

      <View style={{ width: "100%", paddingHorizontal: 20, paddingVertical: 16, gap: 14 }}>
        <View style={{ flexDirection: "row", gap: 10 }}>
          <View style={{ flex: 1, minWidth: 0, gap: 5 }}>
            <SectionLabel label="Label" />
            <SettingsInput
              testID="ep-label"
              placeholder="OpenAI, Anthropic, Local Ollama"
              value={props.store.epLabel()}
              onChange={(v) => props.store.epLabel.set(v)}
            />
          </View>
          <View style={{ width: 172, gap: 5 }}>
            <SectionLabel label="Endpoint ID (optional)" />
            <SettingsInput
              testID="ep-id"
              placeholder="auto-generated"
              disabled={isEditing()}
              value={props.store.epId()}
              onChange={(v) => props.store.epId.set(v)}
            />
          </View>
        </View>

        <View style={{ gap: 5 }}>
          <SectionLabel label="API dialect" />
          <Select
            items={SUPPORTED_DIALECTS.map((d) => ({ value: d, title: dialectTitle(d) }))}
            value={props.store.epDialect()}
            onChange={({ value }) => {
              if (value) props.store.epDialect.set(value);
            }}
            accessibilityLabel="API dialect"
            offset={4}
            popupStyle={{
              padding: 4,
              borderRadius: radius.field,
              borderWidth: 0.5,
              borderColor: colors.border,
              backgroundColor: colors.popover,
              boxShadow: "0 8px 24px rgba(0,0,0,0.14)",
            }}
            itemClass="rounded-md focus:bg-accent selected:font-medium disabled:opacity-50"
            trigger={<SelectTrigger label={dialectTitle(props.store.epDialect())} />}
            renderItem={(item: SelectEntry) => (
              <View
                style={{
                  flexDirection: "row",
                  alignItems: "center",
                  justifyContent: "space-between",
                  gap: 8,
                  paddingHorizontal: 8,
                  paddingVertical: 6,
                }}
              >
                <Text style={{ fontSize: font.control, color: colors.popoverForeground }}>
                  {item.title}
                </Text>
                <Text style={{ fontSize: font.badge, color: colors.mutedForeground }}>
                  {item.value}
                </Text>
              </View>
            )}
          />
        </View>

        <View style={{ gap: 5 }}>
          <SectionLabel label="Base URL" />
          <SettingsInput
            testID="ep-base-url"
            placeholder="https://api.openai.com/v1"
            value={props.store.epBaseUrl()}
            onChange={(v) => props.store.epBaseUrl.set(v)}
          />
        </View>

        <View style={{ flexDirection: "row", gap: 10 }}>
          <View style={{ flex: 1, minWidth: 0, gap: 5 }}>
            <SectionLabel label="API key" />
            <View style={{ flexDirection: "row", alignItems: "center", gap: 6 }}>
              <SettingsInput
                testID="ep-api-key"
                placeholder="sk-… (blank keeps existing)"
                masked={!showApiKey()}
                value={props.store.epApiKey()}
                onChange={(v) => props.store.epApiKey.set(v)}
                style={{ flex: 1 }}
              />
              <VisibilityToggle visible={showApiKey} target="API key" />
            </View>
          </View>
          <View style={{ width: 164, gap: 5 }}>
            <SectionLabel label="Session header" />
            <SettingsInput
              testID="ep-session-header"
              placeholder="X-Session-Id"
              value={props.store.epSessionHeader()}
              onChange={(v) => props.store.epSessionHeader.set(v)}
            />
          </View>
        </View>

        <View
          style={{
            width: "100%",
            flexDirection: "row",
            alignItems: "center",
            justifyContent: "space-between",
            gap: 12,
            paddingHorizontal: 12,
            paddingVertical: 10,
            borderRadius: radius.control,
            borderWidth: 0.5,
            borderColor: colors.border,
            backgroundColor: colors.muted,
          }}
        >
          <View style={{ flex: 1, minWidth: 0, gap: 2 }}>
            <Text style={{ fontSize: font.control, fontWeight: "500", color: colors.foreground }}>
              Allow plain HTTP
            </Text>
            <QuietText>Allow unencrypted HTTP for local or LAN model servers.</QuietText>
          </View>
          <ToggleSwitch
            testID="ep-allow-http"
            checked={props.store.epAllowHttp()}
            accessibilityLabel="Allow plain HTTP"
            onChange={(next) => props.store.epAllowHttp.set(next)}
          />
        </View>
      </View>

      <View
        style={{
          width: "100%",
          flexDirection: "row",
          alignItems: "center",
          justifyContent: "flex-end",
          gap: 8,
          paddingHorizontal: 20,
          paddingVertical: 12,
          borderTopWidth: 0.5,
          borderTopColor: colors.border,
          backgroundColor: colors.muted,
        }}
      >
        <ActionButton
          testID="ep-cancel-btn"
          label="Cancel"
          variant="outline"
          size="md"
          onPress={() => props.store.closeEndpointEditor()}
        />
        <ActionButton
          testID="ep-save-btn"
          label={
            props.store.savingEndpoint()
              ? "Saving…"
              : isEditing()
                ? "Save changes"
                : "Add endpoint"
          }
          variant="primary"
          size="md"
          disabled={
            props.store.savingEndpoint() ||
            !props.store.epLabel().trim() ||
            !props.store.epBaseUrl().trim()
          }
          onPress={() => props.store.saveModelEndpoint()}
        />
      </View>
    </Dialog>
  );
}
