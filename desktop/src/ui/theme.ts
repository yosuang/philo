import { colorScheme, token, type Tokens, type ViewStyle } from "nsh";
import type { AppearanceChoice } from "../state/types";

export const isDark = (choice?: AppearanceChoice): boolean => {
  if (choice === "dark") return true;
  if (choice === "light") return false;
  return colorScheme() === "dark";
};

export function alpha(color: string, opacity: number): string {
  return `color-mix(in srgb, ${color} ${Math.round(opacity * 100)}%, transparent)`;
}

export interface Palette {
  background: string;
  foreground: string;
  card: string;
  cardForeground: string;
  popover: string;
  popoverForeground: string;
  primary: string;
  primaryForeground: string;
  secondary: string;
  secondaryForeground: string;
  muted: string;
  mutedForeground: string;
  accent: string;
  accentForeground: string;
  destructive: string;
  success: string;
  info: string;
  border: string;
  input: string;
  ring: string;
  sidebar: string;
  sidebarForeground: string;
  sidebarAccent: string;
  sidebarAccentForeground: string;
  sidebarBorder: string;
  sidebarPrimary: string;
  sidebarPrimaryForeground: string;
}

const TOKEN_MAP: Record<keyof Palette, keyof Tokens> = {
  background: "background",
  foreground: "foreground",
  card: "card",
  cardForeground: "card-foreground",
  popover: "popover",
  popoverForeground: "popover-foreground",
  primary: "primary",
  primaryForeground: "primary-foreground",
  secondary: "secondary",
  secondaryForeground: "secondary-foreground",
  muted: "muted",
  mutedForeground: "muted-foreground",
  accent: "accent",
  accentForeground: "accent-foreground",
  destructive: "destructive",
  success: "success",
  info: "info",
  border: "border",
  input: "input",
  ring: "ring",
  sidebar: "sidebar",
  sidebarForeground: "sidebar-foreground",
  sidebarAccent: "sidebar-accent",
  sidebarAccentForeground: "sidebar-accent-foreground",
  sidebarBorder: "sidebar-border",
  sidebarPrimary: "sidebar-primary",
  sidebarPrimaryForeground: "sidebar-primary-foreground",
};

function createPalette(): Palette {
  const out = {} as Palette;
  for (const key of Object.keys(TOKEN_MAP) as (keyof Palette)[]) {
    Object.defineProperty(out, key, {
      enumerable: true,
      get: () => token(TOKEN_MAP[key]) as string,
    });
  }
  return out;
}

/** Reactive palette reading `desktop/theme.json` tokens for the active appearance. */
export const colors: Palette = createPalette();

export const focusRing = (offset = 1.5): ViewStyle => ({
  outlineStyle: "solid",
  outlineWidth: 1.5,
  outlineOffset: offset,
  outlineColor: colors.ring,
});

export const fieldFocus = (): ViewStyle => ({
  borderColor: colors.ring,
  outlineStyle: "solid",
  outlineWidth: 1.5,
  outlineOffset: 1,
  outlineColor: alpha(colors.ring, 0.3),
});
