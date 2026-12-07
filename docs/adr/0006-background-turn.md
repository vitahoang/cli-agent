# 6. Background turns: a detached ask and an attach process

**Context.** `_cli_agent_run` runs `cli-agent ask` as the foreground job of a zle widget, so the tab is blocked until the reply ends. Agent turns that run tools often take minutes, and the user wants to press Ctrl+Space, get a shell prompt back, keep working, and return to the reply later (spec [2026-12-07](../specs/2026-12-07-background-turn-design.md)). The spec (§6) leaves the mechanism to the builder. Two shapes were possible:
- `ask` reads the tty itself and re-parents (detaches) when Ctrl+Space arrives; or
- `ask` runs detached from the start, and a separate process shows it.

**Decision.** The second shape, as in the plan:
- **The turn is a detached `cli-agent ask`** started by the plugin with hidden flags `--turn-dir D --width N --color on|off`. Its rendered output goes to `D/out`, and its progress to `D/status.json`. It still takes the conversation lock, talks to the warm daemon (or runs cold), and sets `CLI_AGENT_IN_TURN` exactly as a foreground turn does (spec §4.6).
- **A small foreground `cli-agent attach`** (T3) replays and follows `D/out` and reads the tty. Ctrl+Space makes it stop attaching, so "go to the background" is just "stop watching". Ctrl+C is forwarded to the turn's pid.
- **Detaching from a process that is already the foreground job of a widget is fragile** (process groups, the controlling tty, the shell's job table). A turn that was never attached to the tty has none of those problems, and Ctrl+Space while it waits for the lock or the daemon works for free (spec §7.2).

**The turn folder** (package `internal/turnfile`): `<runtime dir>/turns/<tab key>/`, dir 0700, files 0600, symlinks refused, tab key the sanitised `<shell pid>-<tty>` of `envtab`. It holds:
- `out`: the rendered bytes, capped at 10 MB;
- `status.json`: `pid`, `id` (the turn id: its start time in ns), `state` (`waiting|running|ended`), `started`, `step`, `exit`, `detached`, written atomically (temp file + rename) under a lock file, because two processes write it (the turn: state, step, exit; attach: detached);
- `seen` (T3): how much the user has seen.

**Output and the cap.** Offsets (`seen`) are logical: bytes written since the turn started. `out` has a 24 byte header with the logical offset of its first byte and the turn id. When a write would take the body past 10 MB, the writer rewrites the file with exactly the newest 5 MB (no line alignment: an up-to-date reader must never lose a byte it has not seen) and raises that offset. A reader asking from an offset below it gets the body from the first kept byte, led by a dim `… earlier output dropped` line; an up-to-date reader never sees the line. A reader also passes the turn id its `seen` belongs to: another id (a new turn replaced the folder's contents) or an offset past the end replays from the start. The full rules are in the package comment of `turnfile`.

**A new turn replaces the old one safely.** The turn writes a fresh `status.json` (new pid and id, `running`, `detached` false, exit 0) before it replaces `out`, so a poller never sees the old `ended` next to the new, empty output.

**Every ask with `--turn-dir` ends its status.** Whenever the folder can be opened, the status ends with the exit code even for a nested ask, a wrong command line or a failure before the turn starts, and the message goes into `out`. The one case with no status is a folder that cannot be opened. A process that is killed cannot write `ended`, so the launcher and attach must also watch for the turn process's death (its pid) and not wait on the status alone.

**No spinner frames in a file.** The renderer's live status line redraws with `\r\e[2K`, which only makes sense on a live terminal. With `--turn-dir` it is off, and the current step goes to `status.json`. Step names (`thinking`, `<Tool>: <short arg>`, `writing reply`, `waiting for another tab`) and the argument cut come from one helper, `render.Stepper`, which the renderer's own status line uses for its cut too, so the shell's status line and the in-stream one cannot drift apart (spec §7.17).

**Consequences.**
- The turn is replayed, not re-rendered: colour and width are fixed when it starts (`--color`, `--width`), and what is stored is what a live watcher saw, cold-cache note included.
- Output may hold secrets from tool output: the folder is private, never logged, and removed by the shell side when it has been shown or its shell is gone (T4).
- Errors that a foreground ask prints to stderr (backend not installed, bad mode) go into `out` in a turn, because nobody reads a detached process's stderr.
- A reply bigger than 10 MB loses its oldest part.
- A crash can leave a `.tmp-*` file in the turn folder (the atomic writers' temp files). They are harmless and go when the folder is cleared (T4: clear it, and prune old ones on a fresh turn).
- The status step is cut to the terminal width minus the shell status line's prefix (`render.StatusPrefixWidth`), so the shell can show it without wrapping.
- On Windows, renaming over `out` needs it closed first; the writer closes its handle around the rewrite (a reader holding it open at that moment makes the rewrite fail there).
- **The turn stops with its tab (T2).** Hidden flags `--parent PID` and `--tty PATH`. The turn polls `kill(PID, 0)` about once a second, and SIGHUP and SIGTERM mean the same: the turn is interrupted as on a first Ctrl+C, and if it is still running after `abandonWait` it gives up as on a second. Then `out` and `seen` are deleted (nobody can read them) and `status.json` stays, ended. SIGINT (attach forwards Ctrl+C) is a plain interrupt and keeps the output. A reused pid keeps a turn alive: accepted, because the shell side also removes the folder.
- **Notification (T2).** When the turn ends with `detached` set in `status.json` (read at the end), `render.notify` allows it (`auto`: only on a terminal recognised from the inherited environment: Ghostty, iTerm2, WezTerm, kitty, VS Code), and the tab was not lost, it writes OSC 9 `cli-agent: reply ready` (or `agent stopped` on a non-zero exit) to `--tty`, opened write-only with `O_NOCTTY`, with a 2 s bound. OSC 777 is not sent: the auto terminals all take OSC 9, and sending both would notify twice.
- The flags and `attach` are internal and do not exist on Windows (`--turn-dir` is refused there); the foreground path is unchanged.
