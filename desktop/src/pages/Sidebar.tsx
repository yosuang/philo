import { Scroll, Text, View, type InputRef } from "nsh";
import { Button as BaseButton } from "nsh/base";
import { isAvailable as hasDesktop, titleBar } from "nsh/desktop";
import { agentShape } from "../state/protocol";
import type { Store } from "../state/store";
import type { Agent } from "../state/types";
import {
  BotAvatar,
  colors,
  duration,
  Field,
  focusRing,
  font,
  Icon,
  IconButton,
  layout,
  QuietText,
  radius,
  Tooltip,
} from "../ui";

function titleBarLeftInset(): number {
  return hasDesktop ? titleBar().left : 0;
}

export function Sidebar(props: { store: Store; visible: boolean }) {
  return (
    <If when={props.visible}>
      <View
        testID="sidebar"
        style={{
          width: layout.sidebarWidth,
          flexShrink: 0,
          height: "100%",
          overflow: "hidden",
          backgroundColor: colors.sidebar,
          borderRightWidth: 0.5,
          borderRightColor: colors.sidebarBorder,
        }}
      >
        <View style={{ flex: 1, minHeight: 0 }}>
          <SidebarHeader store={props.store} />
          <If when={props.store.searchOpen()}>
            <SearchField store={props.store} />
          </If>
          <AgentList store={props.store} />
          <ConnectionRow store={props.store} />
        </View>
      </View>
    </If>
  );
}

function SidebarHeader(props: { store: Store }) {
  return (
    <View
      desktop={{ windowDrag: true }}
      style={{
        height: layout.barHeight,
        flexDirection: "row",
        alignItems: "center",
        paddingLeft: titleBarLeftInset() + 12,
        paddingRight: 12,
        gap: 6,
      }}
    >
      <View desktop={{ windowDrag: true }} style={{ flex: 1 }} />
      <IconButton
        testID="sidebar-search-btn"
        label="Search"
        icon="search"
        circle="surface"
        onPress={() => props.store.openSearch()}
      />
      <IconButton
        testID="sidebar-new-bot-btn"
        label="New bot"
        icon="plus"
        circle="surface"
        onPress={() => props.store.openNewAgent()}
      />
    </View>
  );
}

function SearchField(props: { store: Store }) {
  let fieldRef: InputRef | null = null;
  return (
    <View
      onLayout={() => {
        if (props.store.takeSearchFocus()) {
          fieldRef?.focus();
        }
      }}
      style={{ paddingHorizontal: 10, paddingBottom: 8 }}
    >
      <Field
        testID="search"
        placeholder="Search bots…"
        value={props.store.searchQuery()}
        onChange={(v) => props.store.searchQuery.set(v)}
        inputRef={(r) => {
          fieldRef = r;
          props.store.setSearchFieldRef(r);
        }}
        style={{
          width: "100%",
          height: 32,
          borderRadius: radius.field,
          borderColor: colors.border,
          fontSize: font.control,
        }}
      />
    </View>
  );
}

function AgentList(props: { store: Store }) {
  const visible = () => props.store.visibleAgents();
  return (
    <Scroll style={{ flex: 1, minHeight: 0 }}>
      <View style={{ paddingHorizontal: 8, paddingTop: 2, paddingBottom: 12, gap: 2 }}>
        <If when={visible().length > 0}>
          <View style={{ paddingHorizontal: 10, paddingTop: 2, paddingBottom: 4 }}>
            <Text style={{ fontSize: font.xs, fontWeight: "500", color: colors.mutedForeground }}>
              Bots
            </Text>
          </View>
        </If>
        <Each of={visible()} key={(agent) => agent.id}>
          {(agent) => <AgentRow store={props.store} agent={agent()} />}
        </Each>
        <If when={props.store.agents().length === 0}>
          <View style={{ paddingHorizontal: 12, paddingVertical: 18, gap: 8 }}>
            <QuietText>
              {props.store.isConnected()
                ? "No bots yet. Press + to create your first bot."
                : "Connect to a Cloud or Local server in Settings to load bots."}
            </QuietText>
          </View>
        </If>
        <If when={props.store.agents().length > 0 && visible().length === 0}>
          <View style={{ paddingHorizontal: 12, paddingVertical: 16 }}>
            <QuietText>No bots match that search.</QuietText>
          </View>
        </If>
      </View>
    </Scroll>
  );
}

function AgentRow(props: { store: Store; agent: Agent }) {
  const active = () => props.store.selectedAgent() === props.agent.id;
  const streamingHere = () => props.store.streaming() && active();
  return (
    <BaseButton
      testID={`agent-row-${props.agent.id}`}
      accessibilityLabel={props.agent.name}
      accessibilityState={{ selected: active() }}
      onPress={() => props.store.selectAgent(props.agent.id)}
      hoverStyle={{ backgroundColor: colors.sidebarAccent }}
      focusVisibleStyle={focusRing(0)}
      style={{
        width: "100%",
        flexDirection: "row",
        alignItems: "center",
        gap: 10,
        paddingHorizontal: 9,
        paddingVertical: 7.5,
        borderRadius: radius.group,
        borderCurve: "continuous",
        cursor: "pointer",
        borderWidth: 0.5,
        borderColor: active() ? colors.sidebarBorder : "transparent",
        backgroundColor: active() ? colors.sidebarAccent : "transparent",
        transitionProperty: "background-color, border-color",
        transitionDuration: duration.quick,
      }}
    >
      <View style={{ position: "relative", width: 34, height: 34, flexShrink: 0 }}>
        <BotAvatar shape={agentShape(props.agent)} size={34} />
        <If when={streamingHere()}>
          <View
            style={{
              position: "absolute",
              right: -1,
              bottom: -1,
              width: 10,
              height: 10,
              borderRadius: 5,
              backgroundColor: "#16a34a",
              borderWidth: 2,
              borderColor: colors.sidebar,
            }}
          />
        </If>
      </View>
      <View style={{ flex: 1, minWidth: 0, gap: 1.5 }}>
        <Text
          style={{
            numberOfLines: 1,
            fontSize: font.row,
            fontWeight: "500",
            color: colors.sidebarForeground,
          }}
        >
          {props.agent.name}
        </Text>
        <Text
          style={{
            numberOfLines: 1,
            fontSize: font.sm,
            color: colors.mutedForeground,
          }}
        >
          {props.store.preview(props.agent.id)}
        </Text>
      </View>
    </BaseButton>
  );
}

function ConnectionRow(props: { store: Store }) {
  const toggleSettings = () => {
    if (props.store.route() === "settings") props.store.openChat();
    else props.store.openSettings();
  };
  const tipLabel = () =>
    props.store.isConnected()
      ? `Settings · ${props.store.connectionBadge()} (${props.store.hostLabel()})`
      : "Settings · Offline";

  return (
    <View
      style={{
        height: 48,
        flexDirection: "row",
        alignItems: "center",
        paddingHorizontal: 10,
        borderTopWidth: 0.5,
        borderTopColor: colors.sidebarBorder,
      }}
    >
      <If
        when={!props.store.isConnected()}
        else={
          <BaseButton
            testID="settings-trigger"
            accessibilityLabel="Settings"
            tooltip={<Tooltip label={tipLabel()} />}
            onPress={toggleSettings}
            hoverStyle={{ backgroundColor: colors.sidebarAccent }}
            focusVisibleStyle={focusRing()}
            style={{
              width: 30,
              height: 30,
              borderRadius: 15,
              flexDirection: "row",
              alignItems: "center",
              justifyContent: "center",
              cursor: "pointer",
              backgroundColor: props.store.route() === "settings" ? colors.sidebarAccent : "transparent",
              transitionProperty: "background-color",
              transitionDuration: duration.quick,
            }}
          >
            <Icon name="gear" size={16} tint={colors.mutedForeground} />
          </BaseButton>
        }
      >
        <BaseButton
          testID="settings-trigger"
          accessibilityLabel="Settings (Offline)"
          tooltip={<Tooltip label={tipLabel()} />}
          onPress={toggleSettings}
          hoverStyle={{ backgroundColor: colors.sidebarAccent }}
          focusVisibleStyle={focusRing()}
          style={{
            flexDirection: "row",
            alignItems: "center",
            gap: 6,
            paddingHorizontal: 9,
            paddingVertical: 5,
            borderRadius: radius.pill,
            cursor: "pointer",
            borderWidth: 0.5,
            borderColor: colors.border,
            backgroundColor: colors.card,
            transitionProperty: "background-color",
            transitionDuration: duration.quick,
          }}
        >
          <Icon name="gear" size={15} tint={colors.mutedForeground} />
          <View style={{ width: 6.5, height: 6.5, borderRadius: 3.25, backgroundColor: "#d97706" }} />
          <Text style={{ fontSize: font.sm, fontWeight: "500", color: colors.foreground }}>
            Offline
          </Text>
        </BaseButton>
      </If>
    </View>
  );
}
