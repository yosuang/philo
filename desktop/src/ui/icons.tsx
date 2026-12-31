import { Image, type TextStyle } from "nsh";
import { Icon as SetIcon } from "nsh-icon";
import {
  ArrowDown,
  ArrowLeft,
  ArrowUp,
  Check,
  ChevronDown,
  ChevronRight,
  CircleCheck,
  Clock,
  Cpu,
  Eye,
  EyeOff,
  LayoutGrid,
  Monitor,
  Moon,
  PanelLeft,
  PanelRight,
  Pencil,
  Plus,
  RefreshCw,
  Search,
  Server,
  Settings,
  SlidersHorizontal,
  Sparkles,
  Square,
  Sun,
  Terminal,
  Trash,
  X,
} from "nsh-icon-lucide";
import { colors } from "./theme";

const ICONS = {
  search: Search,
  plus: Plus,
  close: X,
  "arrow-left": ArrowLeft,
  "check-plain": Check,
  cpu: Cpu,
  sun: Sun,
  moon: Moon,
  monitor: Monitor,
  refresh: RefreshCw,
  eye: Eye,
  "eye-off": EyeOff,
  up: ArrowUp,
  down: ArrowDown,
  sidebar: PanelLeft,
  panel: PanelRight,
  terminal: Terminal,
  grid: LayoutGrid,
  "chevron-right": ChevronRight,
  "chevron-down": ChevronDown,
  sparkle: Sparkles,
  check: CircleCheck,
  clock: Clock,
  gear: Settings,
  sliders: SlidersHorizontal,
  edit: Pencil,
  stop: Square,
  server: Server,
  trash: Trash,
} satisfies Record<string, string>;

export type IconName = keyof typeof ICONS;

const strokeFor = (size: number): number => (size <= 12 ? 2.25 : size <= 15 ? 2.0 : 1.75);

export function Icon(props: { name: IconName; size?: number; tint?: string; weight?: number }) {
  const sz = () => props.size ?? 15;
  const style = (): TextStyle => ({ pointerEvents: "none", color: props.tint ?? colors.foreground });
  return (
    <SetIcon
      icon={ICONS[props.name]}
      size={sz()}
      strokeWidth={props.weight ?? strokeFor(sz())}
      style={style()}
    />
  );
}

const BLOB_URIS = [
  "data:image/svg+xml," +
    encodeURIComponent(
      "<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 64 64'><defs><linearGradient id='g0' x1='0' y1='0' x2='1' y2='1'><stop offset='0%' stop-color='#e8894f'/><stop offset='100%' stop-color='#c9642c'/></linearGradient></defs><rect x='4' y='4' width='56' height='56' rx='28' fill='url(#g0)'/><ellipse cx='24' cy='16' rx='13' ry='6' fill='#ffffff' opacity='0.14'/><ellipse cx='23.5' cy='31' rx='3.8' ry='4.8' fill='#ffffff'/><ellipse cx='40.5' cy='31' rx='3.8' ry='4.8' fill='#ffffff'/><circle cx='24.6' cy='30.4' r='1.8' fill='#1c1917'/><circle cx='41.6' cy='30.4' r='1.8' fill='#1c1917'/></svg>",
    ),
  "data:image/svg+xml," +
    encodeURIComponent(
      "<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 64 64'><defs><linearGradient id='g1' x1='0' y1='0' x2='1' y2='1'><stop offset='0%' stop-color='#39a382'/><stop offset='100%' stop-color='#237a5f'/></linearGradient></defs><rect x='4' y='4' width='56' height='56' rx='22' fill='url(#g1)'/><ellipse cx='24' cy='15' rx='13' ry='6' fill='#ffffff' opacity='0.14'/><circle cx='24' cy='32' r='4.2' fill='#ffffff'/><circle cx='40' cy='32' r='4.2' fill='#ffffff'/><circle cx='25' cy='31.5' r='1.9' fill='#14231e'/><circle cx='41' cy='31.5' r='1.9' fill='#14231e'/></svg>",
    ),
  "data:image/svg+xml," +
    encodeURIComponent(
      "<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 64 64'><defs><linearGradient id='g2' x1='0' y1='0' x2='1' y2='1'><stop offset='0%' stop-color='#518fd6'/><stop offset='100%' stop-color='#2f6bb3'/></linearGradient></defs><rect x='4' y='4' width='56' height='56' rx='28' fill='url(#g2)'/><ellipse cx='25' cy='16' rx='13' ry='6' fill='#ffffff' opacity='0.15'/><ellipse cx='23.5' cy='30.5' rx='3.6' ry='4.6' fill='#ffffff'/><ellipse cx='40.5' cy='30.5' rx='3.6' ry='4.6' fill='#ffffff'/><circle cx='24.4' cy='29.8' r='1.8' fill='#152130'/><circle cx='41.4' cy='29.8' r='1.8' fill='#152130'/></svg>",
    ),
  "data:image/svg+xml," +
    encodeURIComponent(
      "<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 64 64'><defs><linearGradient id='g3' x1='0' y1='0' x2='1' y2='1'><stop offset='0%' stop-color='#737be6'/><stop offset='100%' stop-color='#545bc4'/></linearGradient></defs><rect x='4' y='4' width='56' height='56' rx='24' fill='url(#g3)'/><ellipse cx='25' cy='15' rx='13' ry='6' fill='#ffffff' opacity='0.15'/><circle cx='24' cy='31.5' r='4.2' fill='#ffffff'/><circle cx='40' cy='31.5' r='4.2' fill='#ffffff'/><circle cx='25' cy='31' r='1.9' fill='#191b33'/><circle cx='41' cy='31' r='1.9' fill='#191b33'/></svg>",
    ),
] as const;

export function BotAvatar(props: { shape: number; size: number }) {
  const uri = () => BLOB_URIS[((props.shape % 4) + 4) % 4];
  return (
    <Image
      src={uri()}
      style={{ width: props.size, height: props.size, objectFit: "contain", flexShrink: 0 }}
    />
  );
}
