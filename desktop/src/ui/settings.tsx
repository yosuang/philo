import { Text, View, type JSX } from "nsh";
import { colors } from "./theme";
import { font, radius } from "./tokens";

export function SettingsPaneHeader(props: {
  title: string;
  subtitle: string;
  trailing?: JSX.Element;
}) {
  return (
    <View
      style={{
        width: "100%",
        flexDirection: "row",
        alignItems: "flex-start",
        justifyContent: "space-between",
        gap: 16,
      }}
    >
      <View style={{ flex: 1, minWidth: 0, gap: 4 }}>
        <Text style={{ fontSize: font.heading, fontWeight: "600", color: colors.foreground }}>
          {props.title}
        </Text>
        <Text style={{ fontSize: font.control, color: colors.mutedForeground }}>
          {props.subtitle}
        </Text>
      </View>
      <If when={props.trailing}>{props.trailing}</If>
    </View>
  );
}

export function SettingsSectionHeading(props: { title: string }) {
  return (
    <Text style={{ fontSize: font.sm, fontWeight: "600", color: colors.mutedForeground }}>
      {props.title}
    </Text>
  );
}

export function Keycap(props: { label: string }) {
  return (
    <View
      style={{
        paddingHorizontal: 7,
        paddingVertical: 3,
        borderRadius: radius.badge,
        borderWidth: 0.5,
        borderColor: colors.border,
        backgroundColor: colors.muted,
      }}
    >
      <Text style={{ fontSize: font.badge, fontWeight: "500", color: colors.mutedForeground }}>
        {props.label}
      </Text>
    </View>
  );
}
