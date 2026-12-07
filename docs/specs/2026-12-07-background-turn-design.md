# Background turns — design

Status: approved. Date: 2026-12-07.
Tags: **[user]** = decided by the user; **[mine]** = my call, open to change; **[builder]** = left to whoever builds it.

## 1. Intent

Today a question blocks the tab: `_cli_agent_run` runs `cli-agent ask` in the foreground inside the Enter widget, and the prompt only comes back when the reply ends. Agent turns that run tools (tests, builds, edits) often take minutes. The user wants to keep working in the same tab meanwhile:

> "when the agent is running I want to press ctrl space, the agent will still running in the background with a status showing under the input bar, then I can run batch command in the input bar"

While waiting, the user interacts with the shell **[user]**.

## 2. Goals

1. **Ctrl+Space while a reply streams** sends the turn to the background and gives back a normal shell prompt. The agent keeps working **[user]**.
2. **A status line under the input bar** shows what the agent is doing right now **[user]**, e.g. `⠼ agent · 0:42 · Bash: npm test`.
3. **While a turn runs, typing only runs shell commands** **[user]**. No new agent question can be asked in that tab until the turn ends.
4. **When the turn ends:**
   - the status line shows `✓ reply ready · Ctrl+Space`;
   - a terminal notification is sent, which Ghostty shows as a desktop notification **[user]**.
5. **Ctrl+Space again resumes the session and shows the update** **[user]**:
   - it prints everything not yet seen;
   - it keeps streaming live if the turn is still running;
   - while you watch, the input is blocked, as today;
   - Ctrl+Space sends it back to the background.
6. **A reply never opened** prints before the next question's turn starts **[user]**.
7. **A question from another tab** to the same main session waits behind the running turn **[user]**. The status line shows it waiting.
8. **Stopping** **[user]**:
   - Ctrl+C while watching stops the turn, as today;
   - closing the tab stops the turn.

## 3. Non-goals

- Several turns at once in one tab, or queueing a second question in the same tab. Goal 3 rules it out.
- A turn that outlives its tab, or shows up in another tab **[mine]**. A background turn belongs to its tab only.
- bash, fish and PowerShell. Only the zsh plugin gets background turns, though the core changes must not assume zsh.
- Interactive permission prompts. Modes behave as today: manual and plan refuse, and the refusal appears in the reply. Nothing pops up over shell work **[mine]**.
- Changing what the agent sees. The terminal context, location line and per-tab environment are the same as for a foreground turn.

## 4. Behaviour

### 4.1 States of a tab

| State | What the user sees | Ctrl+Space | Ctrl+C | Enter |
|---|---|---|---|---|
| **idle** (as today) | the shell or agent prompt | toggles agent mode, as today | as today | as today |
| **watching**: a turn streams in the foreground | the reply streaming; input blocked | → **background** | stops the turn (as today: interrupt, a second press abandons) | ignored, as today |
| **background**: a turn runs, the prompt is a shell prompt | the status line under the input | → **watching**: prints what was missed, then streams | the shell's own meaning (clears the line, stops *your* command) **[mine]** | runs the shell command |
| **ready**: the turn ended unseen | `✓ reply ready · Ctrl+Space` under the input | prints the unseen output, then → idle in agent mode | the shell's own meaning | runs the shell command |

- **After a turn ends in watching,** the tab goes back to idle in agent mode, as today.
- **Going background leaves agent mode** **[mine]**. The prompt is a shell prompt without the agent marker, so it is clear that Enter runs shell commands (goal 3).
- **When a turn waits for another tab's turn** (the daemon's `queued` frame), it is a turn like any other. Its status reads `⠼ agent · waiting for another tab`. It can be watched or sent to the background in the same way.

### 4.2 Status line [user: "show what the agent is currently doing"]

- **Format:** `<spinner> agent · <elapsed m:ss> · <current step>`, dim, on the line under the input.
- **Step names** **[mine]**, from the turn's events:
  - `thinking`: reasoning, or no output yet;
  - `<Tool>: <short argument>`: a tool call, e.g. `Bash: npm test` or `Edit: internal/cli/ask.go`. The argument is cut to fit the terminal width, never wrapped;
  - `writing reply`: text streaming;
  - `waiting for another tab`: queued.
- **Visibility:** shown whenever zle is active (the user is at a prompt).
  - It hides while one of the user's shell commands holds the terminal, and comes back at the next prompt.
  - It must not break completion listings, `zle -M` messages from other plugins, vi mode, or the marker. It is redrawn, not stacked.
- **Refresh:** often enough that the spinner moves and the step is current, about every 200 ms **[builder]**. Never at source time.
- **Cost:** the time to start a shell with the plugin must not grow.
- **When the turn ends,** the line becomes `✓ reply ready · Ctrl+Space` (or `✗ agent stopped · Ctrl+Space` on an error). It stays until the reply is opened.

### 4.3 Notification [user]

- **When:** a turn ends while its tab is in background state. The notification is a terminal escape (OSC 9, or OSC 777 where supported **[builder]**) with a short text, e.g. `cli-agent: reply ready`.
- **Where it goes:** it must reach the terminal even while a full-screen program (`vim`, `less`) or a long command holds it. So it is written by the process that runs the turn, not by the zsh prompt.
- **Never** when the turn ended while watched.

### 4.4 Unseen replies [user]

- **When the user asks the next question** while the previous reply is unseen (state ready), the unseen output prints first, followed by the new turn. In practice this happens when Ctrl+Space is pressed in ready state: the output prints, and the tab goes to idle in agent mode.
- **Unseen output is kept** in a per-tab file in the private state dir (0700/0600), and deleted once it has been shown or its shell is gone. It may contain secrets from tool output, so it is never logged.

### 4.5 Stopping [user]

- **Ctrl+C while watching:** exactly as today, including the second-press abandon.
- **Closing the tab** (or the shell exiting) stops a running background turn: the turn is interrupted, and its unseen output is deleted.
  - It must stop on a normal exit, on SIGHUP and when the shell is killed.
  - In the last case, within a few seconds, by noticing that the parent shell or the tty is gone **[builder]**.
- **No `/stop` command** **[mine]**. Goal 3 means no agent command can be typed during a turn.

### 4.6 What stays the same

- **The turn itself.** The daemon protocol, warm sessions, the cold fallback, `CLI_AGENT_IN_TURN`, the tab's recorded environment and the location line are all taken at ask time.
  - Shell commands the user runs while the turn is in the background (`export X=1`, `cd`) do not change the running turn **[mine]**.
  - The next question picks them up as usual.
- **Rendering.** The output looks identical whether watched live or replayed: colours, the cold-cache note and OSC 133 marks around the reply. Replayed output is not run through the renderer a second time if that would change it **[builder]**.
- **herdr reporting:** working while the turn runs, idle when it ends.
- **The "last command" context** sent with the next question is the user's last shell command. A background turn never counts as one.

## 5. Constraints

- **Tab start-up:** source time adds no process and no measurable cost (the existing `startup.zsh` budget).
- **Secrets:**
  - unseen output and status files are private (dir 0700, files 0600), never logged, and removed when their shell is gone;
  - the status line shows tool names and short arguments only, so no environment values.
- **The Ghostty fix stays:** a reply must not disappear on a tab switch, so the OSC 133 C/D marks still wrap printed replies.
- **Portability:** the core changes build and test on Windows. Background turns there can be absent, but nothing may break.
- **Tests:** every behaviour above is covered by a zpty test in `shell/test` or the e2e suite (`test/e2e`, fake claude with `hold` / `drip` / `slow`), and `make check` stays green on Linux and macOS CI.

## 6. Left to the builder

- **How the turn leaves the foreground.** One shape: the plugin starts `cli-agent ask` detached, writing to a per-tab output file plus a status file; a small foreground "attach" step replays and follows that file and watches the tty for Ctrl+Space and Ctrl+C. Another: `cli-agent ask` itself reads the tty and re-parents on Ctrl+Space. Pick one and record it in an ADR.
  - The renderer currently decides colour from "stdout is a TTY". A turn writing to a file needs an explicit colour and width setting.
- **How zsh learns about updates** for the status line: `zle -F` on a pipe or fd, `sched`, or a `TMOUT`/`TRAPALRM` tick. It must not run when no turn exists.
- **The status file format,** written atomically by the turn process.
- **Exact spinner frames and colours,** following the existing marker colours and `CLI_AGENT_COLOR`.
- **Where Ctrl+Space is caught while watching.** Today the key goes to the tty while `cli-agent ask` runs and is not read by anyone.

## 7. Settled details (from the builder check)

All of these are **[mine]** unless tagged otherwise.

### Which turns, and when

1. **Only `ask` turns** go to the background. `/new` and `/resume` stay in the foreground.
2. **Ctrl+Space works as soon as the turn process exists.** That includes while it waits for the conversation lock or is still connecting.

### Ended turns

3. **A turn that ended in error** behaves like ready:
   - the status line shows `✗ agent stopped · Ctrl+Space`;
   - the notification text is `cli-agent: agent stopped`;
   - Ctrl+Space prints its output, then the tab goes to idle in agent mode.
4. **Every way into agent mode replays first.** The replay of goal 6 lives in the toggle widget itself, so it covers a rebound `CLI_AGENT_KEY_TOGGLE` and direct calls. After re-sourcing the plugin, or after `exec zsh` in the same tab, a leftover turn for this tab (same shell pid and tty) is picked up again, in background or ready state.

### Keys and typed input

5. **Half-typed input is kept.** When Ctrl+Space in background or ready state starts watching or printing, the typed line is saved and put back afterwards. A watched turn that goes to the background gives an empty shell prompt.
6. **Keys while watching:**
   - the toggle key is the configured `CLI_AGENT_KEY_TOGGLE` (default `^@`);
   - Ctrl+C behaves as today;
   - Ctrl+Z behaves as today, so the existing `ctrl_z_*` tests stay green;
   - other keys are discarded, so nothing typed ahead runs later as a shell command.
7. **The second Ctrl+C while watching abandons the turn as today:** the turn process gives up and exits.
8. **Ctrl+C on a waiting turn** leaves the queue and exits 130, as today (`TestAskCtrlCWhileQueued`).

### Waiting for another tab

9. **Only the waiting tab shows `waiting for another tab`.** While watched, the message appears in the renderer's existing in-stream status. The running tab shows nothing extra.
10. **Both kinds of wait** (the conversation lock and the daemon's queue) show as waiting. A waiting turn can go to the background, and its wait is unlimited, as today.
11. **`/new`, `/resume` and a backend switch in another tab** wait behind the running turn, exactly as they do on the lock today.

### Output, replay and rendering

12. **Replay is byte-exact,** starting at the first byte the user has not seen. Stored output never contains the renderer's transient spinner frames: when output goes to a file, the in-stream status is off, and the current step goes to the status file instead.
13. **Width and colour are fixed when the turn starts:** the tab's width at ask time, colour on unless `NO_COLOR` is set. `CLI_AGENT_NO_STATUS` turns off only the in-stream spinner, as today.
14. **Stored output is capped at 10 MB per turn.** Beyond that, the oldest output is dropped and the replay starts with a dim `… earlier output dropped` line.
15. **Exit status and OSC 133:**
    - going to the background closes the reply's OSC 133 block with status 0. **Decision [mine, amended after review]:** after going background `$?` is unchanged from before the question (the foreground path behaves the same: a reply does not change `$?`), not set to 0;
    - a replay is wrapped in its own C … D block with the turn's real exit status;
    - `_cli_agent_last_cmd`, `_cli_agent_last_exit` and `_cli_agent_ran` are untouched by background turns.

### Status line

16. **Drawn below the buffer** (e.g. through `POSTDISPLAY` with a dim highlight), not with `zle -M`.
    - Completion lists and other plugins' `zle -M` messages win while shown, and the status line comes back after.
    - It works with multi-line buffers, `RPROMPT` and a prompt on the bottom row.
17. **One source of truth for step names:** the zsh status line uses the same step names and argument cut as the renderer's in-stream status. That in-stream status is unchanged while watching.

### Exit, notification and herdr

18. **`exec zsh` is not "closing the tab"** (see 4). A nested zsh is a separate tab id.
19. **`exit` with a running background turn:** see 8.
20. **The notification is sent when a turn ends while its tab is in the background,** even if the user is at the prompt.
    - It is sent only to terminals known to show it (the same detection as the OSC 133 marks: Ghostty, kitty, iTerm2, WezTerm, VS Code), unless the config sets `render.notify = "on"` or `"off"` (default `"auto"`).
21. **herdr:** the turn process reports working, then idle when the turn ends, as today. An unseen reply is still idle.

### CLI surface and tests

22. **New CLI surface is allowed** but marked internal: e.g. a hidden `attach` subcommand and flags for colour, width and output file. Such commands don't exist on Windows, and other shells don't use them.
23. **The builder's ADR choice of mechanism is final** unless it changes user-visible behaviour.
24. **Tests:**
    - key handling, the status line, state changes, half-typed input and replay are zpty tests (`shell/test`);
    - background → ready → replay with the real binary, cross-tab waiting, tab close and notification are e2e tests;
    - the fake claude may be extended, e.g. with tool-call events, to test step names.

## 8. Exit with a running background turn [user]

The user approved the recommendation:
- The first `exit` (or Ctrl+D at an empty prompt) prints `agent turn running; exit again to stop it` and does not exit.
- A second `exit` stops the turn and exits.

## 9. Glossary

New terms are in [`docs/GLOSSARY.md`](../GLOSSARY.md): *background turn*, *watching*, *status line*.
