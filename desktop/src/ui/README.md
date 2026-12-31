# desktop/src/ui — Philo UI Component Layer

`desktop/src/ui` is the single place where Philo's controls get their visual styling and interaction states.
Page components under `desktop/src/pages` and `desktop/App.tsx` compose these primitives and pass data/callbacks;
they should not hardcode theme colors, corner radii, or duplicate control styles.

## Rules

- **Single source of visual truth**: All colors come from `theme.ts` (backed by `desktop/theme.json` tokens); all sizes, radii, spacing, and durations come from `tokens.ts`.
- **Icons**: All UI icons come from `icons.tsx` (`nsh-icon` + `nsh-icon-lucide`) with adaptive optical stroke widths. Bot companion avatars also live in `icons.tsx`.
- **Consistent interaction states**: Hover, active, keyboard focus (`focusVisibleStyle` / `focusRing`), field focus (`fieldFocus`), and disabled states are defined once per control primitive.
- **Native behaviors**: Destructive confirmations use `nsh/base`'s `AlertDialog`, dropdowns use `Select`, toggles use `Switch`, markdown replies use `TextView`, and modals use `Dialog`.
