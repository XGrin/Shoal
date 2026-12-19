---
name: shoal-ui
description: "Guide for building, modifying, and visually verifying Shoal's native UI with Go, MyGo Native UI, and the shadcn/ui Rhea visual specification. Use when editing anything under internal/ui or cmd/shoal UI wiring, adding controls/panels/dialogs/mobile sheets, managing theme tokens or reactive signals, or running e2e screenshot reviews."
---

# Shoal Native UI Development & Review

Shoal's product UI is 100% native Go + MyGo Native UI (`github.com/egoist/mygo`). Never introduce React, HTML/CSS/JS, or WebView into Shoal product UI. All screens follow `DESIGN.md` (shadcn/ui Rhea Neutral visual specification).

## 1. MyGo Entry Points in Shoal

| Package | Import Alias | Primary Usage in Shoal |
| --- | --- | --- |
| `github.com/egoist/mygo` | `mygo` | App lifecycle, native window chrome (`TitleBarHiddenInset`), native dialogs, `mygo.Theme.SetSource`, shell reveal/open (`cmd/shoal/main.go`, `backend_desktop.go`) |
| `github.com/egoist/mygo/style` | `s` | Layout (`Width`, `Height`, `Grow`, `Padding`, `Gap`), colors (`Hex`, `RGBA`, `LightDark`, `Palette`), interaction states (`Hover`, `Pressed`, `Disabled`), shadows (`BoxShadow`), radii |
| `github.com/egoist/mygo/ui` | `myui` | Primitives (`Row`, `Column`, `Box`, `Text`, `Spans`, `Icon`, `Image`, `ScrollView`, `List`, `ButtonBase`, `TextInput`, `TextInputBase`, `TextArea`, `Switch`, `Spinner`, `Tabs`, `TabPanels`, `CollapsibleBase`, `Dialog`, `DialogBase`, `DialogFor`, `Popover`, `AttachTo`, `Router`, `ToastViewportBase`), reactivity (`Signal`, `Memo`, `Dynamic`, `DynamicOn`, `Show`, `For`, `Watch`, `Effect`, `OnCleanup`, `Untrack`), testing (`myui.Tester`) |
| `github.com/egoist/mygo/ui/mobile` | `mobile` | Native bottom sheet (`mobile.Sheet`, `mobile.SheetOptions`) used by `pickerSheet` in `internal/ui/mobile_picker.go` |
| `github.com/egoist/mygo/ui/editor` | `editor` | Syntax-highlighted read-only file preview (`editor.View`) and unified/split diff rendering (`editor.DiffView`, `editor.ParsePatch`) |
| `github.com/egoist/mygo/ui/markdown` | `markdown` | Assistant message and GitHub description/comment rendering (`markdown.View`, `markdown.Options`) synced with Rhea colors in `state.go` |
| `github.com/egoist/mygo/plugins/terminal` | `terminal` | Desktop-only embedded PTY terminal (`panel_terminal.go`, gated by `//go:build !ios && !android`) |
| `github.com/egoist/mygo/plugins/automation` | `_` | Enabled only via `//go:build e2e` (`cmd/shoal/automation_e2e.go`) for automated inspection and PNG window screenshots |

## 2. Theme, Tokens & Shared Controls

Always reuse tokens and primitives before adding new styling:

- **Theme & Palette (`internal/ui/theme.go`)**:
  - `ThemeMode` (`ThemeSystem`, `ThemeLight`, `ThemeDark`) drives both `App.themeMode` and native window chrome via `Options.OnThemeChange` → `mygo.Theme.SetSource(...)`.
  - `WindowBackground = "light-dark(#f5f5f6, #171717)"` keeps native macOS titlebar chrome synced with `colShellBg`.
  - `LightTheme()` / `DarkTheme()` configure MyGo's base palette (`Radius: 10`, `FocusRingWidth: 2`, `ScrollbarWidth: 3`).
  - Adaptive semantic tokens use `s.LightDark(...)`: `colShellBg`, `colCanvasBg`, `colSurfaceRaised`, `colSurfaceSubtle`, `colTabTrack`, `colTabActive`, `colUserBubble`, `colRowSelected`, `colRowHover`, `colBarHover`, `colBarPressed`, `colHairline`, `colHairlineFirm`, `colFocusBorder`, `colTextSecondary`, `colTextTertiary`, `colPrimaryBg`, `colPrimaryHover`, `colPrimaryInk`, `colDangerWash`, `colWarnWash`, `colSuccessWash`, `colSpinner`, `colAccentTint`.
  - Keep `colSpinner` (`#2563eb` / `#6aa6ff`) distinct from `colAccentTint` and verify contrast in `theme_test.go`.
- **Shared Controls (`internal/ui/controls.go`)**:
  - Radii: `rheaRadiusKeycap` (6), `rheaRadiusControl` (10), `rheaRadiusField` (12), `rheaRadiusPopover` (14), `rheaRadiusPane` (16), `rheaRadiusComposer` (20).
  - Surfaces: `framedSurface` (in `app.go`), `groupCard`, `menuSurface`, `pickerSurface`, `dialogSurface`.
  - Controls: `segmentedTabsTrack` + `segmentedTab`, `segmentedTrack` + `segmentedChoice`, `addButton`, `sizedActionBtn`, `destructiveButton`, `rheaPillBadge`, `rheaKbd` / `keycapBadge`, `formField`, `settingsSearchField`, `embeddedSearch`, `clearSearch`, `rheaSkeletonBar`, `emptyMessage`, `loadingMessage`, `panelLoading`.
- **Icons (`internal/ui/icons.go`)**:
  - Parse inline Lucide-style SVGs via `parseIcon(...)`, render with `glyph(svg, size, color)`.
  - Reuse `iconBtn`, `iconButtonBase`, `copyIconBtn`, `newRefreshButton`.

## 3. Reactive & Layout Rules

- **Signal hygiene**:
  - Inside `Dynamic` / `Memo` / `Watch` / `s.Dynamic`, read reactive dependencies with `.Get()`.
  - Inside event handlers (`OnClick`, `OnSubmit`, goroutines) and non-tracking setup, use `.Peek()` or `myui.Untrack(...)`.
  - Never mutate signals synchronously inside a `Dynamic` render body (causes owned-write failures in `myui.Tester`).
  - Push all background I/O, RPC, and subprocess results back to the UI thread with `a.postUI(...)` / `ctx.Post(...)`.
- **Responsive layout (`classifyWidth` in `internal/ui/state.go`)**:
  - Desktop (`>= 960 DIP`): 3-pane workbench (`colShellBg` outer shell + left sidebar + `framedSurface` main chat + `framedSurface` right panel).
  - Tablet (`640–959 DIP`): 2-pane workbench (left sidebar + `framedSurface` main chat) + bottom `mobileInspector` sheet.
  - Mobile (`< 640 DIP`): `myui.Router` stack (`/hosts`, `/draft`, `/session/{host}/{id}`) + bottom `mobileSettings` / `mobileInspector` sheets.
- **Adaptive pickers & touch**:
  - Use `adaptivePicker`, `pickerDialog`, `pickerPresentation`, `pickerSheet`, and `actionSheet` (`internal/ui/mobile_picker.go`) so popovers/dialogs downgrade to native bottom sheets on mobile or short viewports (`< 480 DIP`).
  - Use `pickerDimension(desktop, touch)` to keep touch rows `>= 44–48 DIP`.
  - Respect `ctx.SafeArea()` for notches, home indicator, and keyboard avoidance. Keep `NoHover` fallback visibility for hover-only actions.
- **Transient notices & IME**:
  - Report transient errors/feedback via `a.notifyToast(...)` (bottom-right `ToastViewportBase`); never add top full-width alert banners.
  - Guard Enter-to-send and shortcuts with `!area.Composing()` so Chinese/CJK IME candidate confirmation never triggers submission.

## 4. Verification & Screenshot Review Workflow

### Automated checks (run after every UI change)

```bash
gofmt -w internal/ui
go test ./internal/ui
go tool mygo vet ./internal/ui
bash scripts/ci/check-deps.sh
```

For cross-package changes or pre-delivery verification:

```bash
go test ./...
make engine
```

### Real desktop & narrow-window screenshot review (`e2e` + `-mock`)

Use reproducible mock data and identical window sizes for before/after comparisons. Never include private paths, secrets, or real user sessions in screenshots.

1. Build the e2e-enabled binary:
   ```bash
   go build -tags e2e -o /tmp/shoal-e2e ./cmd/shoal
   ```
2. Launch Shoal with `-mock`, explicit theme, language, window size, and `MYGO_AUTOMATION` socket:
   ```bash
   # Desktop light (1240x800)
   MYGO_AUTOMATION=/tmp/shoal-light.sock /tmp/shoal-e2e -mock -theme light -lang zh -width 1240 -height 800 &
   # Desktop dark (1240x800)
   MYGO_AUTOMATION=/tmp/shoal-dark.sock /tmp/shoal-e2e -mock -theme dark -lang zh -width 1240 -height 800 &
   # Tablet (768x900) / Mobile narrow window (390x844)
   MYGO_AUTOMATION=/tmp/shoal-narrow.sock /tmp/shoal-e2e -mock -theme light -lang zh -width 390 -height 844 &
   ```
3. Drive interactions and capture PNGs over the Unix socket (newline-delimited JSON RPC, see `go doc github.com/egoist/mygo/plugins/automation`), checking:
   - Desktop Light & Dark: main session workspace, sidebar, composer + approval card, inspector/workspace panel, Settings (Appearance / Devices / Agents / Projects / Worktrees / Shortcuts), `⌘K` search palette, `⇧⌘N` project picker.
   - Narrow / Tablet / Mobile widths: sidebar collapse, mobile home list (`/hosts`), draft (`/draft`), session header + transcript + composer, bottom sheets (`mobileSettings`, `mobileInspector`, action sheet).
   - Inspect every captured PNG visually for contrast, alignment, clipping, radius consistency, and focus/hover/active clarity.
4. Clean up temporary binaries/sockets/screenshots before finishing (`trash` instead of `rm`).
