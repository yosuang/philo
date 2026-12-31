import { Scroll, Text, View, type JSX } from "nsh";
import { Button as BaseButton } from "nsh/base";
import { isAvailable as hasDesktop, titleBar } from "nsh/desktop";
import type { Store } from "../state/store";
import {
  MEMORY_LAYERS,
  type HandTask,
  type MemoryFile,
  type ScoredMemoryChunk,
  type Timer,
  type ToolActivitySummary,
} from "../state/types";
import {
  BotAvatar,
  colors,
  duration,
  Field,
  focusRing,
  font,
  Icon,
  IconButton,
  isDark,
  layout,
  PillChoice,
  QuietText,
  radius,
  SectionLabel,
  TextButton,
} from "../ui";

function titleBarRightInset(): number {
  return hasDesktop ? titleBar().right : 0;
}

function DrawerCard(props: { gap?: number; children: JSX.Element }) {
  return (
    <View
      style={{
        padding: 12,
        gap: props.gap ?? 2,
        borderRadius: radius.dialog,
        borderCurve: "continuous",
        borderWidth: 0.5,
        borderColor: colors.border,
        backgroundColor: colors.card,
      }}
    >
      {props.children}
    </View>
  );
}

export function DetailsDrawer(props: { store: Store }) {
  return (
    <If when={props.store.detailsOpen()}>
      <View
        testID="details-drawer"
        style={{
          width: layout.detailsWidth,
          flexShrink: 0,
          height: "100%",
          overflow: "hidden",
          backgroundColor: colors.sidebar,
          borderLeftWidth: 0.5,
          borderLeftColor: colors.border,
        }}
      >
        <DetailsBar store={props.store} />
        <Scroll style={{ flex: 1, minHeight: 0 }}>
          <View style={{ paddingHorizontal: 14, paddingBottom: 24, gap: 14 }}>
            <Identity store={props.store} />
            <DrawerTabs store={props.store} />
            <If when={props.store.memoryTab()} else={<ActivityTab store={props.store} />}>
              <MemoryAndTimersTab store={props.store} />
            </If>
          </View>
        </Scroll>
      </View>
    </If>
  );
}

function DetailsBar(props: { store: Store }) {
  return (
    <View
      desktop={{ windowDrag: true }}
      style={{
        height: layout.barHeight,
        flexDirection: "row",
        alignItems: "center",
        paddingLeft: 12,
        paddingRight: titleBarRightInset() + 12,
      }}
    >
      <If when={props.store.selectedAgent() !== null}>
        <BaseButton
          testID="details-manage-bot"
          accessibilityLabel="Manage bot"
          onPress={() => props.store.openEditAgent()}
          hoverStyle={{ backgroundColor: colors.accent }}
          style={{
            flexDirection: "row",
            alignItems: "center",
            gap: 5,
            paddingHorizontal: 9,
            paddingVertical: 5,
            borderRadius: radius.pill,
            cursor: "pointer",
            transitionProperty: "background-color",
            transitionDuration: duration.quick,
          }}
        >
          <Icon name="edit" size={13} tint={colors.mutedForeground} />
          <Text style={{ fontSize: font.sm, fontWeight: "500", color: colors.mutedForeground }}>
            Manage
          </Text>
        </BaseButton>
      </If>
      <View desktop={{ windowDrag: true }} style={{ flex: 1 }} />
      <IconButton
        testID="details-close-btn"
        label="Close details"
        icon="close"
        onPress={() => props.store.closeDetails()}
      />
    </View>
  );
}

function Identity(props: { store: Store }) {
  const subtitle = () => {
    const activeModel = props.store.activeAgent()?.defaultModelId.trim();
    const model = activeModel || props.store.primaryBinding()?.modelId || "";
    const sock = props.store.socketLabel();
    return model ? `${model} · ${sock}` : sock;
  };
  const taints = () => props.store.currentSession()?.taints ?? [];

  return (
    <View style={{ alignItems: "center", gap: 6, paddingTop: 2 }}>
      <BotAvatar shape={props.store.activeAgentShape()} size={62} />
      <Text style={{ fontSize: font.title, fontWeight: "600", numberOfLines: 1, color: colors.foreground }}>
        {props.store.activeAgentName()}
      </Text>
      <QuietText align="center" numberOfLines={2}>
        {subtitle()}
      </QuietText>
      <If when={taints().length > 0}>
        <View style={{ flexDirection: "row", flexWrap: "wrap", justifyContent: "center", gap: 4, paddingTop: 2 }}>
          <Each of={taints()} key={(t) => t}>
            {(taint) => (
              <View
                style={{
                  paddingHorizontal: 8,
                  paddingVertical: 2.5,
                  borderRadius: radius.pill,
                  backgroundColor: isDark(props.store.appearance()) ? "#3f1219" : "#fff1f2",
                  borderWidth: 0.5,
                  borderColor: isDark(props.store.appearance()) ? "#7f1d1d" : "#fecdd3",
                }}
              >
                <Text
                  style={{
                    fontSize: font.badge,
                    fontWeight: "500",
                    color: isDark(props.store.appearance()) ? "#fca5a5" : "#b91c1c",
                  }}
                >
                  {`taint: ${taint()}`}
                </Text>
              </View>
            )}
          </Each>
        </View>
      </If>
    </View>
  );
}

function DrawerTabs(props: { store: Store }) {
  const tab = (label: string, memoryOn: boolean, testID: string) => {
    const active = () => props.store.memoryTab() === memoryOn;
    return (
      <BaseButton
        testID={testID}
        accessibilityLabel={label}
        accessibilityState={{ selected: active() }}
        onPress={() => props.store.showMemoryTab(memoryOn)}
        focusVisibleStyle={focusRing(0)}
        style={{
          flex: 1,
          flexDirection: "row",
          alignItems: "center",
          justifyContent: "center",
          paddingVertical: 5.5,
          paddingHorizontal: 10,
          borderRadius: 8.5,
          cursor: "pointer",
          borderWidth: 0.5,
          borderColor: active() ? colors.border : "transparent",
          backgroundColor: active() ? colors.card : "transparent",
          boxShadow: active() ? "0 1px 2px rgba(0,0,0,0.06)" : "none",
          transitionProperty: "background-color, border-color",
          transitionDuration: duration.quick,
        }}
      >
        <Text
          style={{
            fontSize: font.sm,
            fontWeight: "500",
            color: active() ? colors.foreground : colors.mutedForeground,
          }}
        >
          {label}
        </Text>
      </BaseButton>
    );
  };
  return (
    <View
      style={{
        width: "100%",
        flexDirection: "row",
        padding: 2.5,
        gap: 2,
        borderRadius: 11,
        borderWidth: 0.5,
        borderColor: colors.border,
        backgroundColor: colors.muted,
      }}
    >
      {tab("Activity", false, "details-tab-activity")}
      {tab("Memory & Timers", true, "details-tab-memory")}
    </View>
  );
}

function ActivityTab(props: { store: Store }) {
  const sandbox = () => props.store.activeAgent()?.sandboxDriver || "none";
  const coding = () => props.store.activeAgent()?.codingDriver || "disabled";
  const activities = () => props.store.activities();

  return (
    <View style={{ gap: 12 }}>
      <View style={{ gap: 6 }}>
        <SectionLabel label="Bot's computer" />
        <DrawerCard gap={8}>
          <View style={{ flexDirection: "row", alignItems: "center" }}>
            <View style={{ flex: 1 }}>
              <QuietText>Sandbox</QuietText>
            </View>
            <Text style={{ fontSize: font.sm, fontWeight: "500", color: colors.foreground }}>
              {sandbox()}
            </Text>
          </View>
          <View
            style={{
              paddingTop: 8,
              borderTopWidth: 0.5,
              borderTopColor: colors.border,
              flexDirection: "row",
              alignItems: "center",
            }}
          >
            <View style={{ flex: 1 }}>
              <QuietText>Coding</QuietText>
            </View>
            <Text style={{ fontSize: font.sm, fontWeight: "500", color: colors.foreground }}>
              {coding()}
            </Text>
          </View>
        </DrawerCard>
      </View>

      <If when={props.store.handTasks().length > 0}>
        <View style={{ gap: 6 }}>
          <SectionLabel label="Hand tasks" />
          <DrawerCard gap={4}>
            <Each of={props.store.handTasks()} key={(t) => t.id}>
              {(task) => <HandTaskRow store={props.store} task={task()} />}
            </Each>
          </DrawerCard>
        </View>
      </If>

      <View style={{ gap: 6 }}>
        <SectionLabel label="Tool & thinking activity" />
        <If
          when={activities().length === 0}
          else={
            <DrawerCard gap={2}>
              <Each of={activities()} key={(item) => item.id}>
                {(item) => <TrajectoryRow store={props.store} row={item()} />}
              </Each>
            </DrawerCard>
          }
        >
          <DrawerCard>
            <QuietText>No tool calls or thinking blocks in this conversation yet.</QuietText>
          </DrawerCard>
        </If>
      </View>
    </View>
  );
}

function HandTaskRow(props: { store: Store; task: HandTask }) {
  const key = () => `hand:${props.task.id}`;
  return (
    <BaseButton
      onPress={() => props.store.toggleExpanded(key())}
      hoverStyle={{ backgroundColor: colors.accent }}
      style={{
        width: "100%",
        paddingVertical: 6,
        paddingHorizontal: 6,
        borderRadius: 9,
        cursor: "pointer",
        transitionProperty: "background-color",
        transitionDuration: duration.quick,
      }}
    >
      <View style={{ width: "100%", gap: 3 }}>
        <View style={{ flexDirection: "row", alignItems: "center", gap: 6 }}>
          <Icon name="clock" size={14} tint="#3b7bbf" />
          <Text style={{ flex: 1, fontSize: 12.5, fontWeight: "500", numberOfLines: 1, color: colors.foreground }}>
            {`${props.task.slot} (${props.task.driver})`}
          </Text>
          <QuietText>{props.task.status}</QuietText>
        </View>
        <Text style={{ fontSize: font.xs, color: colors.mutedForeground, numberOfLines: 2 }}>
          {props.task.summary}
        </Text>
        <If when={props.store.isExpanded(key()) && props.task.resultJson.trim().length > 0}>
          <View style={{ marginTop: 4, padding: 8, borderRadius: 8, backgroundColor: colors.muted }}>
            <Text style={{ userSelect: "text", fontSize: font.badge, color: colors.foreground }}>
              {props.task.resultJson}
            </Text>
          </View>
        </If>
      </View>
    </BaseButton>
  );
}

function TrajectoryRow(props: { store: Store; row: ToolActivitySummary }) {
  const key = () => `act:${props.row.id}`;
  const open = () => props.store.isExpanded(key());
  const tint = () =>
    props.row.isError ? "#dc2626" : props.row.kind === "thinking" ? "#d97736" : "#2b8a6e";

  return (
    <BaseButton
      accessibilityLabel={`${props.row.title} (${props.row.status})`}
      onPress={() => props.store.toggleExpanded(key())}
      hoverStyle={{ backgroundColor: colors.accent }}
      focusVisibleStyle={focusRing(0)}
      style={{
        width: "100%",
        paddingVertical: 6,
        paddingHorizontal: 6,
        borderRadius: 9,
        cursor: "pointer",
        transitionProperty: "background-color",
        transitionDuration: duration.quick,
      }}
    >
      <View style={{ width: "100%", gap: 4 }}>
        <View style={{ flexDirection: "row", alignItems: "center", gap: 8 }}>
          <Icon name={props.row.kind === "thinking" ? "sparkle" : "terminal"} size={14} tint={tint()} />
          <View style={{ flex: 1, minWidth: 0 }}>
            <Text style={{ numberOfLines: 1, fontSize: 12.5, fontWeight: "500", color: colors.foreground }}>
              {props.row.title}
            </Text>
            <Text style={{ numberOfLines: 1, fontSize: font.badge, color: colors.mutedForeground }}>
              {props.row.status}
            </Text>
          </View>
          <Icon name={open() ? "chevron-down" : "chevron-right"} size={13} tint={colors.mutedForeground} />
        </View>
        <If when={open()}>
          <View style={{ padding: 8, borderRadius: 8, backgroundColor: colors.muted }}>
            <Text style={{ userSelect: "text", fontSize: font.badge, color: colors.foreground }}>
              {props.row.detail}
            </Text>
          </View>
        </If>
      </View>
    </BaseButton>
  );
}

function MemoryAndTimersTab(props: { store: Store }) {
  return (
    <View style={{ gap: 14 }}>
      <TimersSection store={props.store} />
      <MemoriesSection store={props.store} />
    </View>
  );
}

function TimersSection(props: { store: Store }) {
  return (
    <View style={{ gap: 6 }}>
      <SectionLabel label="Routines & timers" />
      <If
        when={props.store.timers().length === 0}
        else={
          <DrawerCard gap={6}>
            <Each of={props.store.timers()} key={(t) => t.id}>
              {(timer) => <TimerRow store={props.store} timer={timer()} />}
            </Each>
          </DrawerCard>
        }
      >
        <DrawerCard>
          <QuietText>No active timers on this session.</QuietText>
        </DrawerCard>
      </If>

      <DrawerCard gap={7}>
        <QuietText>Add reminder timer</QuietText>
        <Field
          testID="timer-name"
          placeholder="Timer name"
          value={props.store.timerName()}
          onChange={(v) => props.store.timerName.set(v)}
        />
        <Field
          testID="timer-schedule"
          placeholder="Delay seconds (60) or cron (*/5 * * * *)"
          value={props.store.timerSchedule()}
          onChange={(v) => props.store.timerSchedule.set(v)}
        />
        <Field
          testID="timer-prompt"
          placeholder="Wake prompt"
          value={props.store.timerPrompt()}
          onChange={(v) => props.store.timerPrompt.set(v)}
        />
        <View style={{ flexDirection: "row", paddingTop: 2 }}>
          <TextButton
            testID="add-timer-btn"
            label="Add timer"
            disabled={props.store.selectedSession() === null}
            onPress={() => props.store.addTimer()}
          />
        </View>
      </DrawerCard>
    </View>
  );
}

function TimerRow(props: { store: Store; timer: Timer }) {
  return (
    <View style={{ flexDirection: "row", alignItems: "center", gap: 8, paddingVertical: 4 }}>
      <Icon name="clock" size={14} tint="#3b7bbf" />
      <View style={{ flex: 1, minWidth: 0, gap: 2 }}>
        <Text style={{ fontSize: 12.5, fontWeight: "500", numberOfLines: 1, color: colors.foreground }}>
          {props.timer.name}
        </Text>
        <QuietText>
          {props.timer.cronExpr ? `Cron: ${props.timer.cronExpr}` : `Next: ${props.timer.nextFireAt}`}
        </QuietText>
        <Text style={{ fontSize: font.badge, color: colors.mutedForeground, numberOfLines: 2 }}>
          {props.timer.prompt}
        </Text>
      </View>
      <IconButton
        testID={`delete-timer-${props.timer.id}`}
        label="Delete timer"
        icon="trash"
        destructive
        onPress={() => props.store.removeTimer(props.timer.id)}
      />
    </View>
  );
}

function MemoriesSection(props: { store: Store }) {
  return (
    <View style={{ gap: 6 }}>
      <SectionLabel label="Memory (/memories/)" />
      <View style={{ flexDirection: "row", alignItems: "center", gap: 6 }}>
        <Field
          testID="memory-search-input"
          placeholder="Search memories…"
          value={props.store.memoryQuery()}
          onChange={(v) => props.store.memoryQuery.set(v)}
          onSubmit={() => props.store.runMemorySearch()}
          style={{ flex: 1 }}
        />
        <IconButton
          testID="memory-search-btn"
          label="Run memory search"
          icon="search"
          circle="surface"
          onPress={() => props.store.runMemorySearch()}
        />
      </View>

      <If when={props.store.memoryHits().length > 0}>
        <DrawerCard gap={6}>
          <Each of={props.store.memoryHits()} key={(hit) => hit.chunk.id}>
            {(hit) => <MemoryHitRow hit={hit()} />}
          </Each>
        </DrawerCard>
      </If>

      <If
        when={props.store.memories().length === 0}
        else={
          <DrawerCard gap={2}>
            <Each of={props.store.memories()} key={(f) => f.path}>
              {(file) => <MemoryFileRow store={props.store} file={file()} />}
            </Each>
          </DrawerCard>
        }
      >
        <DrawerCard>
          <QuietText>No memory files saved for this bot yet.</QuietText>
        </DrawerCard>
      </If>

      <DrawerCard gap={7}>
        <QuietText>Write memory file</QuietText>
        <Field
          testID="memory-path-input"
          placeholder="/memories/notes.md"
          value={props.store.memoryPath()}
          onChange={(v) => props.store.memoryPath.set(v)}
        />
        <View style={{ flexDirection: "row", flexWrap: "wrap", gap: 4 }}>
          <Each of={MEMORY_LAYERS} key={(l) => l}>
            {(layer) => (
              <PillChoice
                label={layer()}
                active={props.store.memoryLayer() === layer()}
                onPress={() => props.store.memoryLayer.set(layer())}
              />
            )}
          </Each>
        </View>
        <Field
          testID="memory-content-input"
          placeholder="Markdown memory content"
          multiline
          value={props.store.memoryContent()}
          onChange={(v) => props.store.memoryContent.set(v)}
          style={{ minHeight: 64, fontSize: font.sm }}
        />
        <View style={{ flexDirection: "row", paddingTop: 2 }}>
          <TextButton
            testID="save-memory-btn"
            label="Save memory"
            disabled={props.store.selectedAgent() === null}
            onPress={() => props.store.saveMemoryFile()}
          />
        </View>
      </DrawerCard>
    </View>
  );
}

function MemoryHitRow(props: { hit: ScoredMemoryChunk }) {
  return (
    <View style={{ paddingVertical: 4, gap: 2 }}>
      <Text style={{ fontSize: font.sm, fontWeight: "500", numberOfLines: 1, color: colors.foreground }}>
        {`${props.hit.chunk.filePath} (${props.hit.rrfScore.toFixed(3)})`}
      </Text>
      <Text style={{ fontSize: font.badge, color: colors.mutedForeground, numberOfLines: 3 }}>
        {props.hit.chunk.content}
      </Text>
    </View>
  );
}

function MemoryFileRow(props: { store: Store; file: MemoryFile }) {
  const key = () => `mem:${props.file.path}`;
  return (
    <BaseButton
      onPress={() => props.store.toggleExpanded(key())}
      hoverStyle={{ backgroundColor: colors.accent }}
      style={{
        width: "100%",
        paddingVertical: 6,
        paddingHorizontal: 6,
        borderRadius: 9,
        cursor: "pointer",
        transitionProperty: "background-color",
        transitionDuration: duration.quick,
      }}
    >
      <View style={{ width: "100%", gap: 4 }}>
        <View style={{ flexDirection: "row", alignItems: "center", gap: 6 }}>
          <Text style={{ flex: 1, fontSize: font.sm, fontWeight: "500", numberOfLines: 1, color: colors.foreground }}>
            {props.file.path}
          </Text>
          <QuietText>{`${props.file.layer} v${props.file.version}`}</QuietText>
        </View>
        <If when={props.store.isExpanded(key())}>
          <View style={{ padding: 8, borderRadius: 8, backgroundColor: colors.muted }}>
            <Text style={{ userSelect: "text", fontSize: font.badge, color: colors.foreground }}>
              {props.file.content}
            </Text>
          </View>
        </If>
      </View>
    </BaseButton>
  );
}
