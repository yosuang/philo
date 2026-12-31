import { List, Scroll, Text, View } from "nsh";
import { Button as BaseButton, Input as BaseInput, TextView } from "nsh/base";
import { isAvailable as hasDesktop, titleBar } from "nsh/desktop";
import {
  bubbleText,
  canDecideApproval,
  displayText,
  formatActivityDetail,
  formatActivityLabel,
  hasToolCalls,
  isActivityOnlyMessage,
  isStreamingMessage,
  isUserMessage,
  sourceBadge,
  thinkingSummary,
  threadEntryKey,
} from "../state/protocol";
import type { Store } from "../state/store";
import {
  STARTER_CARDS,
  STARTER_CHIPS,
  type Approval,
  type Message,
  type StarterPrompt,
  type ThreadEntry,
} from "../state/types";
import {
  BotAvatar,
  colors,
  duration,
  focusRing,
  font,
  grokMarkdownStyles,
  Icon,
  IconButton,
  isDark,
  layout,
  QuietText,
  radius,
  TextButton,
} from "../ui";
import { AgentForm } from "./AgentForm";

function titleBarInset(): { left: number; right: number } {
  if (!hasDesktop) return { left: 0, right: 0 };
  const tb = titleBar();
  return { left: tb.left, right: tb.right };
}

export function ChatColumn(props: {
  store: Store;
  sidebarHidden: boolean;
  onRevealSidebar: () => void;
}) {
  return (
    <View
      style={{
        flex: 1,
        minWidth: 0,
        height: "100%",
        position: "relative",
        overflow: "hidden",
        backgroundColor: colors.background,
      }}
    >
      <Header
        store={props.store}
        sidebarHidden={props.sidebarHidden}
        onRevealSidebar={props.onRevealSidebar}
      />
      <NoticeBanner store={props.store} />
      <If when={props.store.route() === "agentForm"}>
        <AgentForm store={props.store} />
      </If>
      <If when={props.store.route() === "chat"}>
        <View style={{ flex: 1, minHeight: 0 }}>
          <TranscriptArea store={props.store} />
          <Composer store={props.store} />
        </View>
      </If>
    </View>
  );
}

function Header(props: { store: Store; sidebarHidden: boolean; onRevealSidebar: () => void }) {
  return (
    <View
      desktop={{ windowDrag: true }}
      style={{
        height: layout.barHeight,
        flexShrink: 0,
        flexDirection: "row",
        alignItems: "center",
        gap: 6,
        paddingLeft: 14,
        paddingRight: titleBarInset().right + 14,
      }}
    >
      <View
        desktop={{ windowDrag: true }}
        style={{
          flex: 1,
          minWidth: 0,
          flexDirection: "row",
          alignItems: "center",
          gap: 4,
        }}
      >
        <If when={props.sidebarHidden}>
          <View
            style={{
              flexDirection: "row",
              alignItems: "center",
              gap: 4,
              paddingLeft: titleBarInset().left,
            }}
          >
            <IconButton
              testID="show-sidebar-btn"
              label="Show sidebar"
              icon="sidebar"
              onPress={props.onRevealSidebar}
            />
            <IconButton
              testID="header-new-bot-btn"
              label="New bot"
              icon="plus"
              onPress={() => props.store.openNewAgent()}
            />
          </View>
        </If>
      </View>

      <BotPill store={props.store} />

      <View
        desktop={{ windowDrag: true }}
        style={{
          flex: 1,
          minWidth: 0,
          flexDirection: "row",
          alignItems: "center",
          justifyContent: "flex-end",
          gap: 6,
        }}
      >
        <If when={props.store.route() === "chat" && props.store.selectedAgent() !== null}>
          <IconButton
            testID="header-edit-bot-btn"
            label="Edit bot"
            icon="edit"
            onPress={() => props.store.openEditAgent()}
          />
          <IconButton
            testID="header-details-btn"
            label="Bot details"
            icon="panel"
            onPress={() => props.store.toggleDetails()}
          />
        </If>
      </View>
    </View>
  );
}

function BotPill(props: { store: Store }) {
  const title = () => {
    const r = props.store.route();
    if (r === "agentForm") return props.store.editingAgent() ? "Edit bot" : "New bot";
    if (r === "settings") return "Settings";
    return props.store.activeAgentName();
  };
  return (
    <BaseButton
      testID="bot-pill"
      accessibilityLabel="Bot details"
      onPress={() => {
        if (props.store.route() === "chat") props.store.toggleDetails();
        else props.store.openChat();
      }}
      hoverStyle={{ backgroundColor: colors.accent }}
      focusVisibleStyle={focusRing()}
      style={{
        flexDirection: "row",
        alignItems: "center",
        gap: 7,
        height: 34,
        paddingLeft: props.store.route() === "chat" ? 7 : 12,
        paddingRight: 12,
        borderRadius: radius.pill,
        borderWidth: 0.5,
        borderColor: colors.border,
        backgroundColor: colors.card,
        boxShadow: "0 1px 2px rgba(0,0,0,0.06)",
        cursor: "pointer",
        maxWidth: 300,
        transitionProperty: "background-color",
        transitionDuration: duration.quick,
      }}
    >
      <If when={props.store.route() === "chat"}>
        <BotAvatar shape={props.store.activeAgentShape()} size={20} />
      </If>
      <Text style={{ numberOfLines: 1, fontSize: font.row, fontWeight: "500", color: colors.foreground }}>
        {title()}
      </Text>
      <If when={props.store.route() === "chat" && props.store.streaming()}>
        <View style={{ width: 7, height: 7, borderRadius: 3.5, backgroundColor: "#16a34a" }} />
      </If>
    </BaseButton>
  );
}

function NoticeBanner(props: { store: Store }) {
  return (
    <If when={props.store.bannerText()}>
      {(text) => (
        <View
          testID="notice-banner"
          style={{
            width: "100%",
            alignItems: "center",
            paddingHorizontal: 16,
            paddingBottom: 6,
          }}
        >
          <View
            style={{
              width: "100%",
              maxWidth: layout.contentMaxWidth,
              paddingHorizontal: 13,
              paddingVertical: 8,
              borderRadius: radius.group,
              borderCurve: "continuous",
              borderWidth: 0.5,
              borderColor: colors.border,
              backgroundColor: colors.card,
              flexDirection: "row",
              alignItems: "center",
              gap: 8,
            }}
          >
            <Text style={{ flex: 1, numberOfLines: 3, fontSize: 12.5, color: colors.foreground }}>
              {text()}
            </Text>
            <IconButton
              testID="dismiss-banner-btn"
              label="Dismiss notice"
              icon="close"
              onPress={() => props.store.dismissBanner()}
            />
          </View>
        </View>
      )}
    </If>
  );
}

function TranscriptArea(props: { store: Store }) {
  return (
    <View style={{ flex: 1, minHeight: 0, overflow: "hidden", position: "relative" }}>
      <List
        ref={(r) => props.store.setTranscriptRef(r)}
        testID="transcript"
        each={props.store.threadEntries()}
        keyExtractor={(entry) => threadEntryKey(entry)}
        inverted
        estimatedItemSize={88}
        contentStyle={{ padding: 16, gap: 10 }}
        style={{ flex: 1 }}
        onScroll={(event) => {
          props.store.noteScroll(
            event.offset.y,
            event.contentSize.height,
            event.size.height,
          );
        }}
      >
        {(entry) => <ThreadRow store={props.store} entry={entry()} />}
      </List>
      <NoAgentWelcome store={props.store} />
      <EmptySuggestions store={props.store} />
      <JumpToBottom store={props.store} />
    </View>
  );
}

function ThreadRow(props: { store: Store; entry: ThreadEntry }) {
  return (
    <View style={{ width: "100%", alignItems: "center", paddingHorizontal: 6 }}>
      <View style={{ width: "100%", maxWidth: layout.contentMaxWidth }}>
        <If
          when={props.entry.kind === "approval"}
          else={<MessageRow store={props.store} message={(props.entry as { kind: "message"; message: Message }).message} />}
        >
          <ApprovalCard
            store={props.store}
            approval={(props.entry as { kind: "approval"; approval: Approval }).approval}
          />
        </If>
      </View>
    </View>
  );
}

function MessageRow(props: { store: Store; message: Message }) {
  return (
    <If
      when={isUserMessage(props.message)}
      else={
        <If
          when={isActivityOnlyMessage(props.message)}
          else={<AssistantBubble store={props.store} message={props.message} />}
        >
          <ActivityPillRow store={props.store} message={props.message} />
        </If>
      }
    >
      <UserBubble message={props.message} />
    </If>
  );
}

function UserBubble(props: { message: Message }) {
  const badge = () => sourceBadge(props.message);
  return (
    <View style={{ width: "100%", flexDirection: "row", justifyContent: "flex-end" }}>
      <View
        testID={`msg-user-${props.message.id}`}
        style={{
          minWidth: 0,
          maxWidth: "76%",
          gap: 4,
          paddingHorizontal: 14.5,
          paddingVertical: 9.5,
          borderRadius: radius.bubble,
          borderBottomRightRadius: radius.bubbleTail,
          borderCurve: "continuous",
          backgroundColor: colors.primary,
        }}
      >
        <If when={badge()}>
          {(b) => (
            <Text
              style={{
                fontSize: font.badge,
                fontWeight: "500",
                opacity: 0.78,
                color: colors.primaryForeground,
              }}
            >
              {b()}
            </Text>
          )}
        </If>
        <Text
          style={{
            userSelect: "text",
            fontSize: font.body,
            lineHeight: 21,
            color: colors.primaryForeground,
          }}
        >
          {displayText(props.message)}
        </Text>
      </View>
    </View>
  );
}

function ActivityPillRow(props: { store: Store; message: Message }) {
  const key = () => `inline:${props.message.id}`;
  const isOpen = () => props.store.isExpanded(key());
  const detail = () => formatActivityDetail(props.message);
  const isThinkingOnly = () => !hasToolCalls(props.message) && thinkingSummary(props.message).length > 0;

  return (
    <View style={{ width: "100%", flexDirection: "row", justifyContent: "flex-start" }}>
      <View style={{ minWidth: 0, maxWidth: "84%", gap: 6 }}>
        <BaseButton
          testID={`activity-pill-${props.message.id}`}
          accessibilityLabel="Toggle tool activity details"
          onPress={() => props.store.toggleExpanded(key())}
          hoverStyle={{ backgroundColor: colors.accent }}
          style={{
            flexDirection: "row",
            alignItems: "center",
            gap: 7,
            paddingHorizontal: 11,
            paddingVertical: 6,
            borderRadius: radius.pill,
            borderWidth: 0.5,
            borderColor: colors.border,
            backgroundColor: colors.card,
            cursor: "pointer",
            transitionProperty: "background-color",
            transitionDuration: duration.quick,
          }}
        >
          <Icon
            name={isThinkingOnly() ? "sparkle" : "terminal"}
            size={14}
            tint={isThinkingOnly() ? "#d97736" : "#2b8a6e"}
          />
          <Text
            style={{
              numberOfLines: 1,
              fontSize: 12.5,
              fontWeight: "500",
              color: colors.mutedForeground,
            }}
          >
            {formatActivityLabel(props.message)}
          </Text>
          <If when={detail().length > 0}>
            <Icon
              name={isOpen() ? "chevron-down" : "chevron-right"}
              size={12}
              tint={colors.mutedForeground}
            />
          </If>
        </BaseButton>
        <If when={isOpen() && detail().length > 0}>
          <View
            style={{
              padding: 10,
              borderRadius: radius.group,
              borderWidth: 0.5,
              borderColor: colors.border,
              backgroundColor: colors.card,
            }}
          >
            <Text
              style={{
                userSelect: "text",
                fontSize: font.xs,
                lineHeight: 17,
                color: colors.mutedForeground,
              }}
            >
              {detail()}
            </Text>
          </View>
        </If>
      </View>
    </View>
  );
}

function AssistantBubble(props: { store: Store; message: Message }) {
  const isError = () => props.message.status === "error";
  const showStatusNote = () =>
    isStreamingMessage(props.message) ||
    props.message.status === "error" ||
    props.message.status === "canceled";
  const statusText = () => {
    if (props.message.status === "streaming") return "Streaming…";
    if (props.message.status === "error") return "Generation failed";
    if (props.message.status === "canceled") return "Canceled";
    return "";
  };
  const body = () => bubbleText(props.message);

  return (
    <View style={{ width: "100%", flexDirection: "row", justifyContent: "flex-start" }}>
      <View style={{ minWidth: 0, maxWidth: "88%", gap: 5 }}>
        <View
          testID={`msg-assistant-${props.message.id}`}
          style={{
            minWidth: 0,
            paddingHorizontal: 15,
            paddingVertical: 11,
            borderRadius: radius.bubble,
            borderBottomLeftRadius: radius.bubbleTail,
            borderCurve: "continuous",
            borderWidth: 0.5,
            borderColor: isError()
              ? isDark(props.store.appearance())
                ? "#7f1d1d"
                : "#fecdd3"
              : colors.border,
            backgroundColor: isError()
              ? isDark(props.store.appearance())
                ? "#2b1216"
                : "#fff1f2"
              : colors.muted,
          }}
        >
          <TextView
            markdown={body() || null}
            options={{ streaming: isStreamingMessage(props.message) }}
            styles={grokMarkdownStyles()}
            selectable
            links="open"
            codeBlockActions={[{ id: "copy" }]}
          />
        </View>
        <If when={showStatusNote()}>
          <View style={{ paddingLeft: 6 }}>
            <QuietText>{statusText()}</QuietText>
          </View>
        </If>
      </View>
    </View>
  );
}

function ApprovalCard(props: { store: Store; approval: Approval }) {
  return (
    <View style={{ width: "100%", flexDirection: "row", justifyContent: "flex-start" }}>
      <View
        testID={`approval-card-${props.approval.id}`}
        style={{
          width: "100%",
          maxWidth: 520,
          padding: 15,
          gap: 9,
          borderRadius: radius.bubble,
          borderCurve: "continuous",
          borderWidth: 0.5,
          borderColor: colors.border,
          backgroundColor: colors.card,
          boxShadow: "0 1px 2px rgba(0,0,0,0.06)",
        }}
      >
        <View style={{ flexDirection: "row", alignItems: "center", gap: 8 }}>
          <View style={{ width: 8, height: 8, borderRadius: 4, backgroundColor: "#d97706" }} />
          <Text style={{ flex: 1, fontSize: font.row, fontWeight: "600", color: colors.foreground }}>
            {props.approval.toolName ? `Approval · ${props.approval.toolName}` : "Approval needed"}
          </Text>
          <View
            style={{
              paddingHorizontal: 8,
              paddingVertical: 2.5,
              borderRadius: radius.pill,
              backgroundColor: colors.muted,
            }}
          >
            <Text style={{ fontSize: font.badge, fontWeight: "500", color: colors.mutedForeground }}>
              {props.approval.status}
            </Text>
          </View>
        </View>

        <Text
          style={{
            userSelect: "text",
            fontSize: font.row,
            lineHeight: 20,
            color: colors.foreground,
          }}
        >
          {props.approval.actionSummary}
        </Text>

        <If when={props.approval.argumentsJson.trim().length > 0}>
          <View
            style={{
              padding: 9,
              borderRadius: radius.field,
              borderWidth: 0.5,
              borderColor: colors.border,
              backgroundColor: colors.muted,
            }}
          >
            <Text
              style={{
                userSelect: "text",
                fontSize: font.xs,
                lineHeight: 17,
                numberOfLines: 4,
                color: colors.mutedForeground,
              }}
            >
              {props.approval.argumentsJson}
            </Text>
          </View>
        </If>

        <If when={canDecideApproval(props.approval)}>
          <View style={{ flexDirection: "row", gap: 8, paddingTop: 2 }}>
            <TextButton
              testID={`approve-${props.approval.id}`}
              label="Approve"
              filled
              onPress={() => props.store.decideApproval(props.approval.id, "approve")}
            />
            <TextButton
              testID={`reject-${props.approval.id}`}
              label="Reject"
              onPress={() => props.store.decideApproval(props.approval.id, "reject")}
            />
          </View>
        </If>
      </View>
    </View>
  );
}

function NoAgentWelcome(props: { store: Store }) {
  return (
    <If when={props.store.route() === "chat" && props.store.selectedAgent() === null}>
      <View
        testID="no-agent-welcome"
        style={{
          position: "absolute",
          top: 0,
          left: 0,
          right: 0,
          bottom: 0,
          paddingHorizontal: 24,
          alignItems: "center",
          justifyContent: "center",
          gap: 14,
        }}
      >
        <BotAvatar shape={3} size={56} />
        <Text style={{ fontSize: font.heading, fontWeight: "600", textAlign: "center", color: colors.foreground }}>
          Your agent, your teammate.
        </Text>
        <QuietText align="center">
          {props.store.isConnected()
            ? "Create a bot or configure model endpoints to begin."
            : "Connect to a Cloud or Local philo-server in Settings to sync your bots."}
        </QuietText>
        <View style={{ flexDirection: "row", gap: 8, paddingTop: 4 }}>
          <TextButton
            testID="welcome-new-bot"
            label="New bot"
            filled
            onPress={() => props.store.openNewAgent()}
          />
          <TextButton
            testID="welcome-settings"
            label="Server settings"
            onPress={() => props.store.openSettings()}
          />
        </View>
      </View>
    </If>
  );
}

function EmptySuggestions(props: { store: Store }) {
  return (
    <If when={props.store.showsSuggestions()}>
      <Scroll
        testID="empty-suggestions"
        style={{ position: "absolute", top: 0, left: 0, right: 0, bottom: 0 }}
      >
        <View
          style={{
            width: "100%",
            paddingHorizontal: 24,
            paddingTop: 36,
            paddingBottom: 16,
            alignItems: "center",
            gap: 14,
          }}
        >
          <BotAvatar shape={props.store.activeAgentShape()} size={56} />
          <Text style={{ fontSize: font.heading, fontWeight: "600", textAlign: "center", color: colors.foreground }}>
            {`Chat with ${props.store.activeAgentName()}`}
          </Text>
          <QuietText align="center">
            Pick a starter prompt or message your persistent bot below.
          </QuietText>
          <View style={{ width: "100%", maxWidth: 620, paddingTop: 6, gap: 10 }}>
            <View style={{ width: "100%", flexDirection: "row", gap: 10 }}>
              <SuggestionCard store={props.store} card={STARTER_CARDS[0]} />
              <SuggestionCard store={props.store} card={STARTER_CARDS[1]} />
            </View>
            <View style={{ width: "100%", flexDirection: "row", gap: 10 }}>
              <SuggestionCard store={props.store} card={STARTER_CARDS[2]} />
              <SuggestionCard store={props.store} card={STARTER_CARDS[3]} />
            </View>
          </View>
          <View
            style={{
              width: "100%",
              maxWidth: layout.contentMaxWidth,
              flexDirection: "row",
              flexWrap: "wrap",
              justifyContent: "center",
              gap: 6,
              paddingTop: 10,
            }}
          >
            <Each of={STARTER_CHIPS} key={(c) => c}>
              {(chip) => (
                <BaseButton
                  accessibilityLabel={chip()}
                  onPress={() => props.store.fillComposer(chip())}
                  hoverStyle={{ backgroundColor: colors.accent }}
                  focusVisibleStyle={focusRing()}
                  style={{
                    paddingHorizontal: 13,
                    paddingVertical: 6.5,
                    borderRadius: radius.pill,
                    backgroundColor: colors.card,
                    borderWidth: 0.5,
                    borderColor: colors.border,
                    cursor: "pointer",
                    transitionProperty: "background-color",
                    transitionDuration: duration.quick,
                  }}
                >
                  <Text style={{ fontSize: font.sm, color: colors.mutedForeground }}>{chip()}</Text>
                </BaseButton>
              )}
            </Each>
          </View>
        </View>
      </Scroll>
    </If>
  );
}

function SuggestionCard(props: { store: Store; card: StarterPrompt }) {
  return (
    <BaseButton
      accessibilityLabel={props.card.title}
      onPress={() => props.store.fillComposer(props.card.prompt)}
      hoverStyle={{ backgroundColor: colors.accent }}
      focusVisibleStyle={focusRing()}
      style={{
        flex: 1,
        minWidth: 0,
        minHeight: 96,
        padding: 14,
        borderRadius: radius.card,
        borderCurve: "continuous",
        backgroundColor: colors.card,
        borderWidth: 0.5,
        borderColor: colors.border,
        cursor: "pointer",
        transitionProperty: "background-color",
        transitionDuration: duration.quick,
      }}
    >
      <View style={{ width: "100%", gap: 6 }}>
        <Icon name={props.card.icon} size={15} tint={props.card.color} />
        <Text style={{ fontSize: font.row, fontWeight: "500", numberOfLines: 1, color: colors.foreground }}>
          {props.card.title}
        </Text>
        <Text
          style={{
            fontSize: font.sm,
            lineHeight: 17,
            color: colors.mutedForeground,
            numberOfLines: 2,
          }}
        >
          {props.card.detail}
        </Text>
      </View>
    </BaseButton>
  );
}

function JumpToBottom(props: { store: Store }) {
  return (
    <If
      when={
        props.store.awayFromBottom() &&
        props.store.route() === "chat" &&
        props.store.threadCount() > 0
      }
    >
      <View
        style={{
          position: "absolute",
          left: 0,
          right: 0,
          bottom: 14,
          alignItems: "center",
          pointerEvents: "box-none",
        }}
      >
        <IconButton
          testID="jump-bottom-btn"
          label="Jump to latest"
          icon="down"
          circle="surface"
          onPress={() => props.store.jumpBottom()}
        />
      </View>
    </If>
  );
}

function Composer(props: { store: Store }) {
  const canSend = () => props.store.draft().trim().length > 0 && !props.store.sending();
  const placeholder = () =>
    props.store.selectedAgent() !== null ? `Message ${props.store.activeAgentName()}…` : "Message…";

  return (
    <View
      style={{
        width: "100%",
        alignItems: "center",
        paddingHorizontal: 20,
        paddingBottom: 14,
        paddingTop: 4,
      }}
    >
      <View
        focusWithinStyle={{ borderColor: colors.ring }}
        style={{
          width: "100%",
          maxWidth: layout.contentMaxWidth,
          gap: 6,
          paddingHorizontal: 14,
          paddingTop: 10,
          paddingBottom: 8,
          borderRadius: radius.composer,
          borderCurve: "continuous",
          borderWidth: 0.5,
          borderColor: colors.border,
          backgroundColor: colors.card,
          boxShadow: "0 4px 14px rgba(0,0,0,0.08)",
        }}
      >
        <BaseInput
          ref={(r) => props.store.setComposerRef(r)}
          testID="composer"
          placeholder={placeholder()}
          accessibilityLabel={placeholder()}
          value={props.store.draft()}
          onChange={({ value }) => props.store.draft.set(value)}
          onSubmit={() => props.store.send()}
          multiline
          submitBehavior="submit"
          returnKeyType="send"
          style={{
            flex: 1,
            maxHeight: 140,
            borderWidth: 0,
            backgroundColor: colors.card,
            fontSize: font.body,
            color: colors.foreground,
          }}
        />
        <View style={{ flexDirection: "row", alignItems: "center", gap: 8 }}>
          <If when={props.store.rebuiltFromSnapshot()}>
            <QuietText>Synced</QuietText>
          </If>
          <View style={{ flex: 1 }} />
          <If
            when={props.store.streaming()}
            else={
              <IconButton
                testID="send-btn"
                label="Send message"
                icon="up"
                circle="send"
                disabled={!canSend()}
                onPress={() => props.store.send()}
              />
            }
          >
            <IconButton
              testID="cancel-btn"
              label="Cancel generation"
              icon="stop"
              circle="send"
              onPress={() => props.store.cancelReply()}
            />
          </If>
        </View>
      </View>
    </View>
  );
}
