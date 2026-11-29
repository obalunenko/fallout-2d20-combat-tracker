# Desktop UI Contract: Self-Update

These are the affected Fyne surfaces. All update widgets read the `appsvc.Updater` port only and
redraw through `fyne.Do` from `OnStatusChange` (R13). Update events refresh no tracker view.

## 1. Header control `UPDATE`

- It sits in the main screen header, immediately before the ASSISTANT button
  (`internal/ui/fyneui/main_screen.go`).
- It is built with `newRoleButton(…, uiActionSubtle, …)`. A status that needs the GM's attention
  switches it to the high-importance role.
- The control is present in every build. Clicking it opens the update dialog (§2).

| Status | Label | Attention |
|---|---|---|
| `unavailable` | `UPDATE` | no |
| `idle`, `up-to-date`, `deferred` | `UPDATE` | no |
| `checking` | `UPDATE: CHECKING` | no |
| `available` | `UPDATE: vX.Y.Z` | yes |
| `preparing` | `UPDATE: PREPARING` | no |
| `downloading` | `UPDATE: 42%` | no |
| `verifying` | `UPDATE: VERIFYING` | no |
| `ready-to-restart` | `UPDATE: RESTART` | yes |
| `applying` | `UPDATE: RESTARTING` | no |
| `failed` | `UPDATE: FAILED` | yes |

## 2. Update dialog (`dialog.NewCustom`, "Updates", close button "Close")

- **Installed version** row: the version string, or `development build` when unofficial.
- **Status** line: the human-readable state.
  - For `failed`: the step, the message, and the next step.
  - For a `LastOutcome`: "Updated from vA to vB" or the failure notice text. Right after an
    update, the success outcome arrives a moment after the window opens (apply protocol §3), and
    the open dialog re-renders it (§6).
- **Check for updates** button (FR-003):
  - Enabled in `idle`, `up-to-date`, `deferred`, `available`, and `failed`.
  - Disabled while busy (FR-019).
  - Hidden in `unavailable`.
- **Check automatically at startup** checkbox (FR-002):
  - Bound to `SetAutoCheck`.
  - A failed save reverts the box and shows an error.
  - Hidden in `unavailable`.
- **Show update…** button: visible in `available`. It opens §3.
- **Restart now…** button: visible in `ready-to-restart`. It opens §4.
- In `unavailable`, the dialog shows "Updates are available only for official release builds."
  (FR-012), or "No update path for this system" for an unsupported OS/arch.

## 3. Offer dialog

- When an *automatic* check finds a candidate, the offer dialog opens by itself, once per run. A
  manual check opens it as well.
- **Title**: `Update available`.
- **Content**:
  - `Installed: vA`
  - `Available: vB`
  - The changelog in a read-only, multi-line, monospace `widget.Entry` inside a scroll container.
    Each entry starts with `## vX.Y.Z`. The text is plain and never rendered as Markdown or
    hyperlinks (FR-010).
- **Buttons**:
  - `Update now` calls `Accept(attemptID)`.
  - `Later` calls `Defer(attemptID)` and is the dismiss and Escape action (FR-011).
- Pressing a button disables both until the call returns.
- No download starts before `Update now` (FR-013).

## 4. Restart dialog

- **Title**: `Restart to update`.
- **Text**: "vB is ready. The tracker will close and start again. Unsaved input in open dialogs
  will be lost. Saved combat state is kept." (FR-018)
- **Buttons**:
  - `Restart now` calls `RequestRestart(attemptID)`, after which the app quits through the normal
    `fyne.App.Quit()` path.
  - `Later` calls `PostponeRestart` and is the dismiss and Escape action (FR-017).
- The dialog opens by itself once, when the status first reaches `ready-to-restart`. Afterwards
  the GM reopens it from §2.

## 5. Failure notice

- **Background check failure**: no dialog. Only the header label and §2 show it (FR-027).
- **Failure after Accept** (prepare, download, verify): `dialog.ShowInformation("Update failed", …)`,
  non-blocking for tracker state. The text gives the step and the next step, for example "The
  tracker folder /Applications/… is not writable. Download the new version manually from the
  releases page."
- **Recovered failed update** (`LastOutcome.Succeeded == false`): shown once at startup, after the
  main window appears, with the same wording. The `recovery` step also gives the manual restore
  link text `docs/self-update.md`.

## 6. Non-modality and refresh

- Download, verification, and preparation never block input. The tracker views stay usable
  (FR-016).
- Update status changes call only the header label setter and the open §2 dialog's renderer. They
  never call `controller.refresh` or the assistant refresher.
- Shutdown hand-off: `RequestRestart` reuses the existing `shutdownOnce` path. Assistant stop runs
  first, then `onShutdown`. The pending apply is then picked up in `cmd`.

## 7. Wiring (`fyneui.Options`)

```go
type Options struct {
    Assistant     appsvc.AssistantConnection
    Confirmations *appsvc.ConfirmationRouter
    // Updates is the self-update port. Nil means "unavailable".
    Updates appsvc.Updater
    // OnStarted runs once after the main window starts (R11 health signal).
    OnStarted func()
}
```

`Run` calls `Updates.StartAutomaticCheck(ctx)` from `Lifecycle().SetOnStarted`, after `OnStarted`.
