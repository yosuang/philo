import {
  Text,
  View,
  type InputRef,
  type InputStyle,
  type JSX,
  type ViewStyle,
} from "nsh";
import {
  AlertDialog,
  Button as BaseButton,
  Input as BaseInput,
  Switch as BaseSwitch,
} from "nsh/base";
import type { ConnectionBadge } from "../state/types";
import { Icon, type IconName } from "./icons";
import { alpha, colors, fieldFocus, focusRing } from "./theme";
import { duration, font, radius } from "./tokens";
import { Tooltip } from "./tooltip";

export type CircleKind = "surface" | "send" | "bare";
export type ButtonVariant = "primary" | "secondary" | "outline" | "ghost" | "destructive";
export type ButtonSize = "sm" | "md";
export type BadgeTone = "neutral" | "success" | "info";

export function StatusDot(props: { badge: ConnectionBadge }) {
  const bg = () => {
    if (props.badge === "Cloud") return "#2563eb";
    if (props.badge === "Local server") return "#16a34a";
    return colors.mutedForeground;
  };
  return (
    <View
      style={{
        width: 8,
        height: 8,
        borderRadius: 4,
        flexShrink: 0,
        backgroundColor: bg(),
      }}
    />
  );
}

export function IconButton(props: {
  label: string;
  icon: IconName;
  circle?: CircleKind;
  disabled?: boolean;
  onPress: () => void;
  testID?: string;
  destructive?: boolean;
}) {
  const kind = () => props.circle ?? "bare";
  const boxSize = () => (kind() === "send" ? 32 : kind() === "surface" ? 30 : 28);
  const bg = () => {
    if (kind() === "surface") return colors.card;
    if (kind() === "send") return colors.primary;
    return "transparent";
  };
  const hoverBg = () => {
    if (props.destructive) return alpha(colors.destructive, 0.12);
    if (kind() === "send") return colors.primary;
    return colors.accent;
  };
  const tint = () => {
    if (props.destructive) return colors.destructive;
    if (kind() === "send") return colors.primaryForeground;
    return colors.foreground;
  };
  return (
    <BaseButton
      testID={props.testID}
      accessibilityLabel={props.label}
      disabled={props.disabled}
      onPress={() => !props.disabled && props.onPress()}
      tooltip={<Tooltip label={props.label} />}
      hoverStyle={props.disabled ? undefined : { backgroundColor: hoverBg() }}
      activeStyle={props.disabled ? undefined : { opacity: 0.82 }}
      focusVisibleStyle={focusRing()}
      disabledStyle={{ opacity: 0.32 }}
      style={{
        width: boxSize(),
        height: boxSize(),
        borderRadius: boxSize() / 2,
        flexDirection: "row",
        alignItems: "center",
        justifyContent: "center",
        cursor: "pointer",
        borderWidth: kind() === "surface" ? 0.5 : 0,
        borderColor: colors.border,
        backgroundColor: bg(),
        transitionProperty: "background-color, opacity",
        transitionDuration: duration.quick,
      }}
    >
      <Icon name={props.icon} size={15} tint={tint()} />
    </BaseButton>
  );
}

export function TextButton(props: {
  label: string;
  filled?: boolean;
  disabled?: boolean;
  onPress: () => void;
  testID?: string;
}) {
  return (
    <BaseButton
      testID={props.testID}
      accessibilityLabel={props.label}
      disabled={props.disabled}
      onPress={() => !props.disabled && props.onPress()}
      hoverStyle={
        props.disabled
          ? undefined
          : props.filled
            ? { opacity: 0.88 }
            : { backgroundColor: colors.accent }
      }
      activeStyle={props.disabled ? undefined : { opacity: 0.82 }}
      focusVisibleStyle={focusRing()}
      disabledStyle={{ opacity: 0.4 }}
      style={{
        paddingHorizontal: 15,
        paddingVertical: 7,
        borderRadius: radius.pill,
        cursor: "pointer",
        borderWidth: 0.5,
        borderColor: props.filled ? colors.primary : colors.border,
        backgroundColor: props.filled ? colors.primary : colors.card,
        transitionProperty: "background-color, opacity",
        transitionDuration: duration.quick,
      }}
    >
      <Text
        style={{
          fontSize: font.control,
          fontWeight: "500",
          color: props.filled ? colors.primaryForeground : colors.foreground,
        }}
      >
        {props.label}
      </Text>
    </BaseButton>
  );
}

export function PillChoice(props: {
  label: string;
  active: boolean;
  onPress: () => void;
  testID?: string;
}) {
  return (
    <BaseButton
      testID={props.testID}
      accessibilityLabel={props.label}
      accessibilityState={{ selected: props.active }}
      onPress={props.onPress}
      hoverStyle={{ opacity: 0.9 }}
      focusVisibleStyle={focusRing()}
      style={{
        paddingHorizontal: 11,
        paddingVertical: 5.5,
        borderRadius: radius.pill,
        cursor: "pointer",
        borderWidth: 0.5,
        borderColor: props.active ? colors.primary : colors.border,
        backgroundColor: props.active ? colors.primary : colors.card,
        transitionProperty: "background-color, opacity",
        transitionDuration: duration.quick,
      }}
    >
      <Text
        style={{
          fontSize: font.sm,
          fontWeight: "500",
          color: props.active ? colors.primaryForeground : colors.foreground,
        }}
      >
        {props.label}
      </Text>
    </BaseButton>
  );
}

export function ActionButton(props: {
  label: string;
  variant?: ButtonVariant;
  size?: ButtonSize;
  icon?: IconName;
  disabled?: boolean;
  onPress: () => void;
  testID?: string;
}) {
  const variant = () => props.variant ?? "secondary";
  const sm = () => props.size === "sm";
  const height = () => (sm() ? 28 : 32);
  const padX = () => (sm() ? 10 : props.icon ? 12 : 14);
  const corner = () => (sm() ? radius.controlSm : radius.control);
  const textSize = () => (sm() ? font.sm : font.control);

  const bg = () => {
    switch (variant()) {
      case "primary":
        return colors.primary;
      case "secondary":
        return colors.secondary;
      case "outline":
        return colors.card;
      case "ghost":
        return "transparent";
      case "destructive":
        return alpha(colors.destructive, 0.09);
    }
  };
  const border = () => {
    switch (variant()) {
      case "primary":
        return colors.primary;
      case "secondary":
        return colors.border;
      case "outline":
        return colors.input;
      case "ghost":
        return "transparent";
      case "destructive":
        return alpha(colors.destructive, 0.35);
    }
  };
  const fg = () => {
    switch (variant()) {
      case "primary":
        return colors.primaryForeground;
      case "secondary":
        return colors.secondaryForeground;
      case "outline":
      case "ghost":
        return colors.foreground;
      case "destructive":
        return colors.destructive;
    }
  };
  const hover = (): ViewStyle | undefined => {
    if (props.disabled) return undefined;
    if (variant() === "primary") return { opacity: 0.88 };
    if (variant() === "destructive") return { backgroundColor: alpha(colors.destructive, 0.16) };
    return { backgroundColor: colors.accent };
  };

  return (
    <BaseButton
      testID={props.testID}
      accessibilityLabel={props.label}
      disabled={props.disabled}
      onPress={() => !props.disabled && props.onPress()}
      hoverStyle={hover()}
      activeStyle={props.disabled ? undefined : { opacity: 0.82 }}
      focusVisibleStyle={focusRing()}
      disabledStyle={{ opacity: 0.4 }}
      style={{
        height: height(),
        paddingHorizontal: padX(),
        borderRadius: corner(),
        borderCurve: "continuous",
        flexDirection: "row",
        alignItems: "center",
        justifyContent: "center",
        gap: 6,
        cursor: "pointer",
        borderWidth: 0.5,
        borderColor: border(),
        backgroundColor: bg(),
        transitionProperty: "background-color, opacity",
        transitionDuration: duration.quick,
      }}
    >
      <If when={props.icon}>
        <Icon name={props.icon!} size={14} tint={fg()} />
      </If>
      <Text style={{ fontSize: textSize(), fontWeight: "500", color: fg() }}>{props.label}</Text>
    </BaseButton>
  );
}

export function Field(props: {
  value: string;
  onChange: (value: string) => void;
  onSubmit?: () => void;
  placeholder?: string;
  multiline?: boolean;
  masked?: boolean;
  disabled?: boolean;
  testID?: string;
  accessibilityLabel?: string;
  inputRef?: (ref: InputRef) => void;
  style?: InputStyle;
}) {
  return (
    <BaseInput
      ref={props.inputRef}
      testID={props.testID}
      value={props.value}
      placeholder={props.placeholder}
      multiline={props.multiline}
      masked={props.masked}
      disabled={props.disabled}
      accessibilityLabel={props.accessibilityLabel ?? props.placeholder}
      onChange={({ value }) => props.onChange(value)}
      onSubmit={() => props.onSubmit?.()}
      focusStyle={{ borderColor: colors.ring }}
      disabledStyle={{ backgroundColor: colors.muted, opacity: 0.75 }}
      style={{
        fontSize: font.row,
        color: colors.foreground,
        paddingHorizontal: 12,
        paddingVertical: 8,
        borderRadius: radius.field,
        borderCurve: "continuous",
        borderWidth: 0.5,
        borderColor: colors.input,
        backgroundColor: colors.card,
        ...props.style,
      }}
    />
  );
}

export function SettingsInput(props: {
  value: string;
  onChange: (value: string) => void;
  onSubmit?: () => void;
  placeholder?: string;
  masked?: boolean;
  disabled?: boolean;
  testID?: string;
  accessibilityLabel?: string;
  style?: InputStyle;
}) {
  return (
    <BaseInput
      testID={props.testID}
      value={props.value}
      placeholder={props.placeholder}
      masked={props.masked}
      disabled={props.disabled}
      accessibilityLabel={props.accessibilityLabel ?? props.placeholder}
      onChange={({ value }) => props.onChange(value)}
      onSubmit={() => props.onSubmit?.()}
      focusStyle={fieldFocus()}
      disabledStyle={{ backgroundColor: colors.muted, opacity: 0.75 }}
      style={{
        height: 34,
        fontSize: font.control,
        color: colors.foreground,
        paddingHorizontal: 10,
        borderRadius: radius.control,
        borderCurve: "continuous",
        borderWidth: 0.5,
        borderColor: colors.input,
        backgroundColor: colors.background,
        ...props.style,
      }}
    />
  );
}

export function ToggleSwitch(props: {
  checked: boolean;
  onChange: (next: boolean) => void;
  accessibilityLabel: string;
  testID?: string;
}) {
  return (
    <BaseSwitch
      testID={props.testID}
      checked={props.checked}
      accessibilityLabel={props.accessibilityLabel}
      onChange={({ checked }) => props.onChange(checked)}
      focusVisibleStyle={focusRing()}
      style={{ flexShrink: 0 }}
      trackStyle={{
        width: 38,
        height: 22,
        padding: 2,
        borderRadius: 11,
        backgroundColor: props.checked ? colors.primary : colors.input,
        transitionProperty: "background-color",
        transitionDuration: duration.quick,
      }}
      thumbStyle={{
        width: 18,
        height: 18,
        borderRadius: 9,
        backgroundColor: props.checked ? colors.primaryForeground : "#ffffff",
        boxShadow: "0 1px 2px rgba(0,0,0,0.22)",
        transform: [{ translateX: props.checked ? 16 : 0 }],
        transitionProperty: "transform",
        transitionDuration: duration.settle,
      }}
    />
  );
}

export function Badge(props: { label: string; tone?: BadgeTone; testID?: string }) {
  const tone = () => props.tone ?? "neutral";
  const border = () => {
    if (tone() === "success") return alpha(colors.success, 0.3);
    if (tone() === "info") return alpha(colors.info, 0.3);
    return colors.border;
  };
  const bg = () => {
    if (tone() === "success") return alpha(colors.success, 0.11);
    if (tone() === "info") return alpha(colors.info, 0.11);
    return colors.muted;
  };
  const fg = () => {
    if (tone() === "success") return colors.success;
    if (tone() === "info") return colors.info;
    return colors.mutedForeground;
  };
  return (
    <View
      testID={props.testID}
      style={{
        paddingHorizontal: 7,
        paddingVertical: 2,
        borderRadius: radius.badge,
        borderWidth: 0.5,
        borderColor: border(),
        backgroundColor: bg(),
      }}
    >
      <Text style={{ fontSize: font.badge, fontWeight: "500", color: fg() }}>{props.label}</Text>
    </View>
  );
}

export function GroupCard(props: { style?: ViewStyle; children: JSX.Element }) {
  return (
    <View
      style={{
        width: "100%",
        borderRadius: radius.group,
        borderCurve: "continuous",
        borderWidth: 0.5,
        borderColor: colors.border,
        backgroundColor: colors.card,
        overflow: "hidden",
        ...props.style,
      }}
    >
      {props.children}
    </View>
  );
}

export function GroupDivider() {
  return <View style={{ width: "100%", height: 0.5, backgroundColor: colors.border }} />;
}

export function SettingRow(props: { title: string; description: string; trailing: JSX.Element }) {
  return (
    <View
      style={{
        width: "100%",
        flexDirection: "row",
        alignItems: "center",
        justifyContent: "space-between",
        gap: 16,
        paddingHorizontal: 16,
        paddingVertical: 13,
      }}
    >
      <View style={{ flex: 1, minWidth: 0, gap: 2 }}>
        <Text style={{ fontSize: font.row, fontWeight: "500", color: colors.foreground }}>
          {props.title}
        </Text>
        <Text style={{ fontSize: font.sm, color: colors.mutedForeground }}>
          {props.description}
        </Text>
      </View>
      {props.trailing}
    </View>
  );
}

export function SectionLabel(props: { label: string }) {
  return (
    <Text style={{ fontSize: font.sm, fontWeight: "500", color: colors.mutedForeground }}>
      {props.label}
    </Text>
  );
}

export function QuietText(props: {
  children: string;
  align?: "left" | "center";
  numberOfLines?: number;
  style?: ViewStyle;
}) {
  return (
    <Text
      style={{
        fontSize: font.sm,
        color: colors.mutedForeground,
        textAlign: props.align,
        numberOfLines: props.numberOfLines,
        ...props.style,
      }}
    >
      {props.children}
    </Text>
  );
}

export function SelectTrigger(props: { label: string; placeholder?: boolean; testID?: string }) {
  return (
    <View
      testID={props.testID}
      hoverStyle={{ backgroundColor: alpha(colors.accent, 0.6) }}
      focusStyle={fieldFocus()}
      style={{
        width: "100%",
        height: 34,
        flexDirection: "row",
        alignItems: "center",
        justifyContent: "space-between",
        gap: 8,
        paddingHorizontal: 10,
        borderRadius: radius.control,
        borderCurve: "continuous",
        borderWidth: 0.5,
        borderColor: colors.input,
        backgroundColor: colors.background,
      }}
    >
      <Text
        style={{
          flex: 1,
          numberOfLines: 1,
          fontSize: font.control,
          color: props.placeholder ? colors.mutedForeground : colors.foreground,
        }}
      >
        {props.label}
      </Text>
      <Icon name="chevron-down" size={14} tint={colors.mutedForeground} />
    </View>
  );
}

export function confirmDestructive(
  title: string,
  description: string,
  confirmLabel: string,
  onConfirm: () => void,
): void {
  void AlertDialog.show({
    title,
    description,
    actions: [
      { id: "cancel", label: "Cancel", role: "cancel" },
      { id: "confirm", label: confirmLabel, role: "destructive" },
    ],
  })
    .then((res) => {
      if (res.action === "confirm") onConfirm();
    })
    .catch(() => {});
}
