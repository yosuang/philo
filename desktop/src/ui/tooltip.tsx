import { Text } from "nsh";
import { Tooltip as BaseTooltip } from "nsh/base";
import { colors } from "./theme";
import { font } from "./tokens";

export function Tooltip(props: { label: string; placement?: "top" | "bottom" | "left" | "right" }) {
  return (
    <BaseTooltip
      placement={props.placement ?? "top"}
      style={{
        paddingHorizontal: 8,
        paddingVertical: 4,
        borderRadius: 8,
        borderCurve: "continuous",
        borderWidth: 0.5,
        borderColor: colors.border,
        backgroundColor: colors.popover,
        boxShadow: "0 4px 12px rgba(0,0,0,0.12)",
        transitionProperty: "opacity, transform",
        transitionDuration: 140,
        transitionTimingFunction: "ease-out",
      }}
      startingStyle={{ opacity: 0, transform: [{ scale: 0.96 }] }}
    >
      <Text style={{ fontSize: font.xs, fontWeight: "500", color: colors.popoverForeground }}>
        {props.label}
      </Text>
    </BaseTooltip>
  );
}
