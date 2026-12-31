import type { TextViewStyles } from "nsh/base";
import { colors } from "./theme";

export function grokMarkdownStyles(): TextViewStyles {
  return {
    root: {
      gap: 8,
      fontSize: 14.5,
      lineHeight: 22,
      color: colors.foreground,
    },
    heading1: {
      fontSize: 18,
      lineHeight: 25,
      fontWeight: "600",
    },
    heading2: {
      fontSize: 16,
      lineHeight: 23,
      fontWeight: "600",
    },
    heading3: {
      fontSize: 14.5,
      lineHeight: 21,
      fontWeight: "600",
    },
    code: {
      borderRadius: 5,
      paddingHorizontal: 5,
      paddingVertical: 1,
      backgroundColor: colors.accent,
      fontSize: 13,
    },
    codeBlock: {
      borderRadius: 12,
      borderWidth: 0.5,
      borderColor: colors.border,
      backgroundColor: colors.card,
      fontSize: 12.5,
      lineHeight: 20,
    },
    codeBlockCode: {
      paddingHorizontal: 13,
      paddingVertical: 11,
    },
    table: {
      borderRadius: 12,
      borderWidth: 0.5,
      borderColor: colors.border,
      backgroundColor: colors.card,
    },
    blockquote: {
      borderLeftWidth: 2,
      borderColor: colors.border,
      paddingLeft: 12,
      color: colors.mutedForeground,
    },
  };
}
