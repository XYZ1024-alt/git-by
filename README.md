<div align="center">

# `git-by`

**Zero-agent-intrusion `$PATH` Git shim and passive provenance probes for multi-agent workflows.**

[![Go Version](https://img.shields.io/badge/Go-1.23%2B-00ADD8?style=flat-square&logo=go)](https://go.dev/)
[![Zero Dependencies](https://img.shields.io/badge/Dependencies-Zero%20(Pure%20Stdlib)-3fb950?style=flat-square)](#overview)
[![Spec](https://img.shields.io/badge/Spec-Linux%20Kernel%20Assisted--by-58a6ff?style=flat-square)](#provenance-specification)
[![GPG / SSH Safe](https://img.shields.io/badge/GPG%20%2F%20SSH%20Signing-100%25%20Intact-a371f7?style=flat-square)](#overview)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg?style=flat-square)](./LICENSE)

**English** · [**简体中文**](./README.zh-CN.md)

[Overview](#overview) · [Installation](#installation) · [Quick Start](#quick-start) · [Passive Probe](#passive-probe--multi-session-isolation) · [Workflows](#workflows) · [Specification](#provenance-specification) · [CLI Reference](#cli-reference--configuration) · [Boundaries](#coverage--security-boundaries)

<br />

<img src="./assets/ai-provenance.svg" alt="git-by AI Provenance Card" width="840" />

</div>

---

## Overview

`git-by` is a zero-dependency, pure-Go (`CGO_ENABLED=0`) **dual-layer provenance engine (`$PATH` Git shim + global `~/.git-by/hooks` fallback) + passive process/session probe + native `git by` CLI**. It records AI provenance **before** Git computes the commit hash and cryptographic signature — while agents and developers keep running plain `git commit` (or in-process `gitoxide`/`libgit2` commits such as Oh My Pi `d.commit()` / `omp commit`).

```text
$ git log -1 --format=fuller
commit 9f4c2e1a8b7d6e5f4a3b2c1d0e9f8a7b6c5d4e3f
Author:     XYZ1024 by gpt-6-astra & 1 more <xyz1024@example.com>
AuthorDate: Wed Nov 25 21:40:12 2026 +0800
Commit:     XYZ1024 <xyz1024@example.com>
CommitDate: Wed Nov 25 21:40:12 2026 +0800

    feat(auth): enforce PKCE S256 challenge verification

    Assisted-by: pi:gpt-6-astra [golangci-lint] [go-test]
    X-Agent-Orchestrator: anthropic/claude-opus-5.5
    X-Agent-Planner: openai/gpt-6.2-astra
    X-Agent-Implementer: openai/gpt-6-astra, anthropic/claude-sonnet-5.5
    X-Agent-Reviewer: google/gemini-4-carbon
    X-Agent-Harness: pi@1.0.0
```

- **Zero System-Prompt Overhead & Zero Model Hallucination** — No rules injected into system prompts, zero wasted context tokens, and zero hallucinated model IDs. Provenance is inferred directly from runtime process ancestry, verified environment fingerprints, and session logs.
- **Zero Agent Config Intrusion** — Never writes into `~/.claude/`, `~/.codex/`, `.cursorrules`, or any AI agent's configuration directory. A single `~/.git-by/shims/git` binary covers every CLI agent and AI IDE uniformly.
- **Transparent Script & Makefile Penetration** — Plain `git commit` invoked inside shell scripts, Makefiles, build pipelines, or nested CLI agents flows seamlessly through the `$PATH` shim.
- **100% Intact GPG/SSH Signing & Human GitHub Graph** — Passes `GIT_AUTHOR_NAME` in memory and injects trailers via a transient `prepare-commit-msg` chain in a single commit pass. Never runs `post-commit --amend`, never touches `.git/config`, and never emits fake bot `Co-authored-by` emails.
- **Strict Fail-Open Safety** — Non-`commit` commands (~99.5% of Git invocations) pass straight through with zero disk I/O. Passive `commit` execution is wrapped in a top-level `recover()` guard: any probe, config, or temp-dir error emits a sanitized single-line warning to `stderr` and falls back to real `git`, ensuring plain `git` never breaks.
- **Worktree Isolation, Auditing & Streaming Analytics** — Per-worktree `by-session.json` (12h default TTL), `git by log`/`blame`/`check` compliance auditing, and constant-memory `git by stats` terminal dashboards, JSON/Markdown reports, and adaptive Light/Dark SVG cards.

<details>
<summary><strong>How does the <code>$PATH</code> Git Shim compare to other approaches?</strong></summary>

<br />

| Dimension | `git-by` (`$PATH` Shim) | Prompt Rules / Agent Hooks | Fake `Co-authored-by` | `post-commit --amend` | `.git/config` Mutators |
| :--- | :---: | :---: | :---: | :---: | :---: |
| **System-Prompt Token Cost** | **Zero** | High (every turn) | Prompt-dependent | None | None |
| **Model-ID Accuracy** | **Runtime facts (zero hallucination)** | LLM self-report drift | Manual / prompt | Manual / prompt | Static only |
| **Agent Config Writes** | **Zero** | Modifies every agent's files | Prompt edits | Repo hooks | Dirty `.git/config` |
| **Script / Makefile Penetration** | **Transparent (`$PATH`)** | Bypassed by subshells | Bypassed | Fragile | Global race |
| **GPG / SSH Signatures (`-S`)** | **100% Intact** | Intact | Intact | **Broken** (rewrites SHA) | Intact |
| **GitHub Contribution Graph** | **100% Human** | Human | Bot account pollution | Human | Fragile |
| **Failure Mode** | **Strict Fail-Open** | Silent omission / broken hooks | Manual | Lost / double-amend | **Dirty `.git/config`** |
| **Runtime Footprint** | **1 static binary (0 deps)** | Per-agent rules/scripts | None | Shell / Node / Python | Shell scripts |

</details>

---

## Installation

Any `git-by` binary on `$PATH` is automatically discovered by Git as **`git by`**.

```bash
# Go toolchain (Recommended, Go 1.23+)
go install github.com/XYZ1024-alt/git-by/cmd/git-by@latest

# Homebrew (macOS / Linux)
brew install XYZ1024-alt/tap/git-by

# Scoop (Windows)
scoop bucket add git-by https://github.com/XYZ1024-alt/scoop-bucket
scoop install git-by

# Build from source
git clone https://github.com/XYZ1024-alt/git-by.git && cd git-by && make install
```

Prebuilt static binaries (`CGO_ENABLED=0`) for Linux, macOS, and Windows (`amd64` / `arm64`) are available on [GitHub Releases](https://github.com/XYZ1024-alt/git-by/releases).

---

## Quick Start

### 1. Install the `$PATH` Git shim (`git by setup`)

Run `git by setup` once after installing:

```bash
git by setup
```

`git by setup` deploys the dual-layer wrapper:
1. **`~/.git-by/shims/git`** (`%USERPROFILE%\.git-by\shims\git.exe` on Windows, overridable via `GIT_BY_HOME`), idempotently prepended to `$PATH` via a managed `# >>> git-by initialize >>>` block.
2. **`~/.git-by/hooks/`** with global `core.hooksPath`, providing a transparent `commit-msg` fallback for in-process `gitoxide`/`libgit2` clients (such as Oh My Pi `d.commit()` and `omp commit`) that bypass `$PATH`. Any pre-existing global `core.hooksPath` is preserved in `by.previousHooksPath` and chained alongside per-repo `.git/hooks/*` (and cleanly restored on `git by setup --uninstall`). Pass `--no-hooks` to skip global hooks.

| Platform | Default `git by setup` Targets (No Admin Needed) | Notes |
| :--- | :--- | :--- |
| **macOS** | `~/.zshenv`, `~/.zprofile`, `~/.zshrc`, `~/.bashrc` (if present), `~/.config/fish/conf.d/git-by.fish` | Re-promotes the shim *after* `/etc/zprofile`'s `path_helper` reorders `/usr/bin`; symlinks to stable `$PATH` `git-by` (Homebrew-safe). |
| **Linux** | `~/.zshenv`, `~/.profile`, `~/.bashrc`, `~/.config/fish/conf.d/git-by.fish`, `~/.config/environment.d/10-git-by.conf` | `environment.d` propagates the shim into systemd desktop & IDE sessions. |
| **Windows** | PowerShell 7 & Windows PowerShell 5.1 `$PROFILE`, Git Bash (`~/.bashrc`, `~/.bash_profile`), `HKCU\Environment\Path` (User `PATH`) | Deploys an atomic standalone binary copy (never a symlink) with NTFS `Rename-Aside` upgrade safety and grants AppContainer sandbox Read & Execute ACLs (`ALL APPLICATION PACKAGES` / `ALL RESTRICTED APPLICATION PACKAGES`) so sandboxed agents (`agy`, `codex`, etc.) execute `shims\git.exe` seamlessly. |

> **Windows `User PATH`, AppContainer Sandboxes & Optional `--system`:** By default (without Administrator privileges), `git by setup` registers `%USERPROFILE%\.git-by\shims` in `HKCU\Environment\Path` (User `PATH`) — enabling AppContainer sandboxes such as `agy` and `codex` to discover and grant execute capability to the shim directory at startup — and prepends it ahead of system Git in PowerShell 7, Windows PowerShell 5.1, and Git Bash profiles. Because Windows constructs raw process `PATH` in fixed `Machine PATH + User PATH` order and Git for Windows typically resides in `Machine PATH` (`C:\Program Files\Git\cmd`), non-profile processes (`pwsh -NoProfile`, direct `CreateProcess("git")` spawns, or desktop GUI Commit buttons) still resolve `Machine PATH` first unless you also run **`git by setup --system`** from an elevated Administrator terminal to prepend `%USERPROFILE%\.git-by\shims` to `HKLM` `Machine PATH`.

After initial setup:

1. Open a new terminal (or run `hash -r` in your current shell to clear cached `git` lookup) and **restart already-running IDEs / agents** so they inherit the updated `$PATH`.
2. Verify everything is wired up cleanly:

```bash
git by doctor     # verify shim precedence, version sync, real git, and active probe
git by status     # inspect live passive probe, staged session, and preview Author/Trailers
```

### 2. Commit as usual with plain `git commit`

Once the shim is active, neither you nor your AI coding agents need special commit commands:

```bash
# Inside Claude Code, Codex, Gemini CLI, Cursor, Antigravity, scripts, or Makefiles:
git add .
git commit -S -m "feat(auth): enforce PKCE S256 verification"
# -> Automatically attributed from the active agent context with GPG/SSH signing intact!

# Inside a plain human terminal (no AI harness or staged session):
git commit -m "chore: update dependencies"
# -> Passes straight through to real git with zero modification.
```

Need to bypass attribution for a single commit or an entire repository?

```bash
git commit --no-by -m "chore: manual hotfix"   # strip --no-by and pass straight to real git
GIT_BY_DISABLE=1 git commit -m "..."           # process-level bypass before any arg parsing
git config by.enabled false                    # disable passive shim for the current repo
```

---

## Passive Probe & Multi-Session Isolation

When `shims/git` intercepts `git commit` (or a non-`!` Git alias expanding to `commit`, such as `alias.ci = commit`), it resolves AI provenance through an **8-level waterfall** (highest priority first):

1. **Explicit CLI flags** — `git by commit --impl ...` (explicit invocation only).
2. **`GIT_BY_*` environment variables** — sanitized tokens overriding session and probe values.
3. **Non-expired worktree `by-session.json`** — staged via `git by set`, checked against `by.sessionTTL` (default **`12h`**).
4. **Active harness `*_MODEL` environment variables** — scoped strictly to the detected harness (`ANTHROPIC_MODEL` / `CLAUDE_MODEL` for `claude-code`, `CODEX_MODEL` / `OPENAI_MODEL` for `codex`, `GEMINI_MODEL` for `gemini-cli`, `OPENCODE_MODEL` for `opencode`, `PI_MODEL` for `pi`, `AIDER_MODEL` for `aider`).
5. **Nearest ancestor CLI `--model` / `-m` flag** — extracted zero-CGO from the matched agent's OS process command line.
6. **Exact `SESSION_ID` / `THREAD_ID` reverse-window tail lookup** — reads up to `4 MiB` backwards in `64 KiB` chunks only when an exact unique session key is present:
   - `agy` / `antigravity` (`ANTIGRAVITY_CONVERSATION_ID`): `<appDataDir>/brain/<uuid>/.system_generated/logs/transcript.jsonl` (latest `PLANNER_RESPONSE` `model` with full reasoning effort suffix preserved).
   - `claude-code` (`CLAUDE_CODE_SESSION_ID`): `~/.claude/projects/*/<uuid>.jsonl` (latest `assistant` `message.model`).
   - `codex` (`CODEX_THREAD_ID`): `$CODEX_HOME/sessions/*/*/*/rollout-*-<uuid>.jsonl` (latest `turn_context.payload.model`).
   - `opencode` (`OPENCODE_SESSION_ID`): pure-JSON session metadata (silently skips SQLite `opencode.db` to stay zero-dependency).
   - `omp` / `pi` (`PI_SESSION_FILE` / `PI_SESSION_ID`): reverse-scans the exact session `.jsonl` for the active model and `runtime.version`.
   - **Strict multi-session isolation:** when no unique session ID is available, `git-by` **never** guesses by scanning directories by `mtime`, eliminating cross-tab contamination.
7. **Sanitized public static config fallback** — bounded to `64 KiB` (repo-local before user-global: `.claude/settings.local.json`, `.claude/settings.json`, `~/.claude/settings.json`, `$CODEX_HOME/config.toml` / `~/.codex/config.toml`, `.gemini/settings.json`, `~/.gemini/antigravity-cli/settings.json`, `opencode.json`, `~/.omp/agent/config.yml` — prioritizing `modelRoles.commit` → `smol` → `default` for `omp commit`, `~/.pi/agent/config.yml` / `settings.json`, `.aider.conf.yml`). Every untrusted value must pass the strict token allowlist (`[A-Za-z0-9._:+/@-]`, max `128` bytes, rejecting whitespace, `\r`/`\n`, `<>`, and control characters) or it is dropped to prevent Author/Trailer injection from untrusted cloned repos.
8. **Harness-only fallback** — when an agent/IDE (such as Cursor, Windsurf, or an integrated terminal without an active conversation ID) exposes no dynamic model ID, `git-by` emits `Author: <Name> by <harness>`, `Assisted-by: <harness>`, and `X-Agent-Harness: <harness>` without fabricating `X-Agent-Implementer`.

### Innermost-Agent-Wins & Commit Safety Guards

- **Innermost-Agent-Wins (Nesting Isolation):** The probe walks the ancestor process chain from `git` upward (Linux `/proc`, macOS `sysctl`/`kinfo_proc`, Windows Toolhelp32 + PEB), verifying `parent.StartTime <= child.StartTime` at every hop to stop immediately on PID reuse, and de-tainting detached `tmux`/`screen`/`zellij` multiplexers. The **closest** matched agent wins exclusively — e.g. running `claude` inside Antigravity's integrated terminal (`git → bash → claude → pwsh → language_server → Antigravity`) locks onto `claude-code` and ignores outer `ANTIGRAVITY_AGENT=1`.
- **Zero Secret Leakage:** `git by status`, `git by doctor`, and stderr diagnostics only print matched environment variable **keys** (e.g. `env:CLAUDE_CODE_SESSION_ID`), never raw environment values.
- **Merge, Reuse & `--amend` Safety:**
  - Skips merge conflict commits (`MERGE_HEAD` present) and `-C`/`-c` message-reuse commits.
  - Read-only previews (`-h`, `--help`, `--dry-run`, `--short`, `--porcelain`, `--long`) pass straight through without clearing `by-session.json`.
  - On `--amend`, if `HEAD`'s author email differs from your `user.email` (e.g., editing a teammate's commit during `git rebase -i`), `git-by` **refuses to rewrite the original author's name**. On same-author `--amend`, concrete `X-Agent-*` models already on `HEAD` are preserved instead of downgrading to harness-only.
  - Expired `by-session.json` entries (> `by.sessionTTL`) are ignored by the passive shim with a one-line `stderr` note and left intact until you run `git by clear` or explicit `git by commit`.

<details>
<summary><strong>View passively recognized CLI agents, AI IDEs, and editor extensions</strong></summary>

<br />

- **CLI Agents (17):** Antigravity CLI (`agy`), Claude Code (`claude-code`), OpenAI Codex (`codex`), Gemini CLI (`gemini-cli`), OpenCode (`opencode`), Pi Agent (`pi`), Oh My Pi (`omp`), Aider (`aider`), Goose (`goose`), Crush (`crush`), Factory Droid (`droid`), Amp (`amp`), Qwen Code (`qwen-code`), Kimi Code (`kimi-code`), DeepSeek Harness (`dsh`), OpenHands (`openhands`), Hermes Agent (`hermes`).
- **AI-Native IDEs (5):** Antigravity (`antigravity`), Cursor (`cursor`), Windsurf (`windsurf`), Trae (`trae`), Kiro (`kiro`).
- **VS Code / JetBrains Extension-ID Gated Harnesses (6):** Cline (`cline`), Roo Code (`roo-code`), Kilo Code (`kilocode`), GitHub Copilot (`copilot`), Continue (`continue`), Augment (`augment`) — matched only when the extension ID is present in the ancestor process tree so plain VS Code / JetBrains terminals remain clean human environments.

</details>

---

## Workflows

### Multi-Agent Relay (`set` / `unset` / `status` / `clear` / `commit`)

For multi-model orchestration where multiple roles contribute before a commit, stage per-worktree state in `$(git rev-parse --git-path by-session.json)` (isolated across parallel `git worktree` checkouts):

```bash
git by set orch anthropic/claude-opus-5.5 --harness pi@1.0.0
git by set plan openai/gpt-6.2-astra
git by set impl openai/gpt-6-astra --tool go-test
git by set impl anthropic/claude-sonnet-5.5 --tool golangci-lint # appends & deduplicates
git by set rev  google/gemini-4-carbon

git by status                                                    # inspect probe + staged session
git commit -m "feat(engine): add zero-amend hook forwarding"     # shim injects & clears session on exit 0
```

| Role | Aliases | Behavior |
| :--- | :--- | :--- |
| `orchestrator` | `orch` | Scalar — replaces previous value |
| `planner` | `plan` | Scalar — replaces previous value |
| `implementer` | `impl`, `code` | **List** — appends deduplicated models (comma-separated supported); `--replace` resets |
| `reviewer` | `rev` | Scalar — replaces previous value |
| `committer` | `commit` | Scalar — auto-omitted from trailers when identical to the sole `implementer` |

Use `git by unset <role|harness|tools>` (or `git by unset --tool <name>`) to remove a single field, or `git by clear` to discard the entire staged session.

### Stateless One-Liners, Env Vars & Explicit `git by commit`

When you want strict error validation (e.g., in CI) or explicit flag overrides:

```bash
# Stateless one-liner
git by commit --impl anthropic/claude-sonnet-5.5 --plan openai/gpt-6.2-astra --tool vitest -am "feat: PKCE verifier"

# Environment variables (work with both plain 'git commit' via shim and 'git by commit')
export GIT_BY_IMPLEMENTER="openai/gpt-6-astra,anthropic/claude-sonnet-5.5"
export GIT_BY_HARNESS="antigravity@2.0"
export GIT_BY_TOOLS="go-test,golangci-lint"
git commit -m "refactor: extract trailer encoder"

# Keep original human Author name while still writing canonical trailers
git by commit --trailers-only -m "fix: preserve human author line"

# Strip managed AI trailers and author attribution suffix from an existing commit
git by commit --clear-trailers --amend --no-edit
```

### History Query, Line Blame & CI Policy Auditing (`log`, `blame`, `check`)

```bash
# Filter commit history by AI roles, harness, or verification tools (forwards native git log flags)
git by log --ai --oneline -n 20
git by log --impl claude-sonnet-5.5 --harness claude-code --stat
git by log --human --since "30 days ago"

# Line-by-line Human vs AI provenance blame
git by blame -L 1,60 cmd/git-by/main.go
git by blame --json internal/probe/detect.go

# Enforce team provenance policies in CI (reads optional by.check.* git config keys)
git by check --strict origin/main..HEAD
git by check --require-reviewer --allow-provider anthropic,openai --require-tool go-test --json
```

### Streaming Analytics & Adaptive SVG Cards (`stats`)

```bash
git by stats                                       # ANSI terminal dashboard
git by stats --since "2026-01-01" --trend week     # weekly AI provenance ratio trend
git by stats --repos ./api,./web --normalize --format md
git by stats --badge ./assets/ai-provenance.svg    # adaptive Light/Dark SVG card (--theme auto|dark|light)
git by stats --shields ./assets/ai-badge.svg       # compact single-line Shields.io SVG badge
```

Embed the generated card in Markdown:

```markdown
![AI Provenance](./assets/ai-provenance.svg)
```

---

## Provenance Specification

### 1. Dynamic Author + Untouched Human Committer

- **Primary model priority:** `Implementer[0] > Planner > Orchestrator > Committer` (provider prefix before the last `/` is stripped: `openai/gpt-6-astra` → `gpt-6-astra`).
- **Single primary model:** `GIT_AUTHOR_NAME` becomes `<user.name> by <short-model-id>` (e.g., `XYZ1024 by gpt-6-astra`).
- **Multiple `Implementer` models (`M > 1`):** `GIT_AUTHOR_NAME` becomes `<user.name> by <first-short-model-id> & <M-1> more`.
- **Harness-only fallback (no model ID detected):** `GIT_AUTHOR_NAME` becomes `<user.name> by <harness-base>` (e.g., `XYZ1024 by antigravity`).
- **Trailers-only mode:** Set `git config by.author off` (or pass `--trailers-only` to `git by commit`) to keep `GIT_AUTHOR_NAME` untouched while still recording trailers.
- **100% Human Committer & Email:** `GIT_AUTHOR_EMAIL`, `GIT_COMMITTER_NAME`, and `GIT_COMMITTER_EMAIL` are never modified.

### 2. Canonical Git Trailers

Aligned with Linux Kernel `coding-assistants` guidelines (`Co-authored-by` and `Signed-off-by` are **never** emitted for AI). Non-empty trailers are emitted in strict order:

| # | Trailer Key | Format & Rules |
| :---: | :--- | :--- |
| 1 | `Assisted-by` | `<harness>:<short-model-id> [tool1] [tool2]` (strips `@version`; emits single-token `<harness>` in Harness-only fallback) |
| 2 | `X-Agent-Orchestrator` | `<provider/model-id>` — top-level coordinator / router |
| 3 | `X-Agent-Planner` | `<provider/model-id>` — architecture / plan author |
| 4 | `X-Agent-Implementer` | `<provider/model-id>, ...` — comma-joined, deduplicated in order (omitted in Harness-only fallback) |
| 5 | `X-Agent-Reviewer` | `<provider/model-id>` — review / verification model |
| 6 | `X-Agent-Committer` | `<provider/model-id>` — auto-omitted when identical to the sole `Implementer` |
| 7 | `X-Agent-Harness` | `<name[@version]>` — agent runtime identifier (e.g., `claude-code`, `pi@1.0.0`, `antigravity`) |

### 3. Runtime Architecture

```mermaid
flowchart TD
    Entry["Process Start: Detect Persona (Unix argv[0] / Windows Exe)"]
    Entry -->|"git-by"| NativeCLI["git by Subcommand Router (Strict Validation)"]
    Entry -->|"shims/git"| TopGuard["Top-Level defer recover() Fail-Open Guard"]

    TopGuard --> ShortCircuit{"GIT_BY_DISABLE=1, GIT_BY_ACTIVE=1, or SHIM_DEPTH Limit ?"}
    ShortCircuit -->|"Yes (Zero Arg Parsing)"| FastExec["ExecRealGit: Direct Passthrough (Args, Env, Signals)"]
    ShortCircuit -->|"No"| ParseTop["Zero-IO Top-Level Flag Scan (Preserve -C, -c, --git-dir)"]

    ParseTop -->|"Subcommand == by"| InProcessCLI["Route Directly to git by CLI In-Process"]
    ParseTop -->|"Builtin Non-Commit (status/diff/log/...)"| FastExec
    ParseTop -->|"Unknown Word (e.g. ci)"| AliasCheck{"Non-! git alias Expanding to commit ?"}
    AliasCheck -->|"No"| FastExec
    AliasCheck -->|"Yes"| CommitGate["Passive Commit Gate (Fail-Open)"]
    ParseTop -->|"Subcommand == commit"| CommitGate

    CommitGate --> GateCheck{"--no-by or Read-Only Preview (-h/--dry-run/--short/--porcelain) ?"}
    GateCheck -->|"Yes (Strip --no-by if Present)"| FastExec
    GateCheck -->|"No"| RepoCheck["Discover Target Repo via -C / --git-dir / cwd"]

    RepoCheck -->|"Not a Repo / by.enabled=false / MERGE_HEAD / -C or -c"| FastExec
    RepoCheck -->|"Normal Commit or --amend"| Probe["Passive Probe Waterfall: Session TTL + Env + Nearest Ancestor + SESSION_ID + Sanitized Config"]

    Probe -->|"No AI Context (Plain Human Terminal)"| FastExec
    Probe -->|"Probe or Temp Dir Error"| WarnFallback["Emit Sanitized 1-Line stderr Warning"]
    WarnFallback --> FastExec
    Probe -->|"AI Harness or Model Resolved"| RepoCommit["Repo.Commit: Preserve Prefix Flags & LC_ALL/TTY, Chain Existing Hooks, Inject Author & Trailers, GPG/SSH Sign"]

    RepoCommit -->|"exit == 0 (Non-Expired Session)"| ClearSession["Clear Worktree by-session.json"]
    RepoCommit -->|"exit != 0"| KeepSession["Preserve by-session.json for Retry"]
```

---

## CLI Reference & Configuration

| Command | Summary |
| :--- | :--- |
| `git by setup [flags]` | Deploy `~/.git-by/shims/git` and prepend `$PATH` across shells (or `--uninstall`) |
| `git by status [--no-color]` | Show live sanitized probe, staged worktree session (with TTL), and Author/Trailer preview |
| `git by doctor [flags]` | Diagnose `$PATH` shim precedence, version sync, real `git`, probe detection, and config |
| `git by set <role> <model> [flags]` | Stage role, harness, and tools in the current worktree's `by-session.json` |
| `git by unset <target>` | Remove a single staged role, harness, or verification tool from `by-session.json` |
| `git by clear` | Remove staged provenance metadata (`by-session.json`) for the current worktree |
| `git by commit [flags] [git-flags]` | Explicit commit with strict validation, forwarding all native `git commit` flags |
| `git by log [filters] [git-flags]` | Filter commit history by AI roles, harness, tools, `--ai`, or `--human` |
| `git by blame [flags] [<rev>] <file>` | Annotate file lines with Human vs AI provenance |
| `git by check [flags] [range]` | Audit commits for trailer validity, forbidden AI `Co-authored-by`, and team policies |
| `git by stats [flags] [<rev-range>]` | Stream-analyze Human vs AI commits/LOC into terminal, JSON, Markdown, or SVG |
| `git by completion <shell>` | Generate shell completion scripts (`bash`, `zsh`, `fish`, `powershell`) |
| `git by version` / `git by help [cmd]` | Print version or detailed help for any command |

### Escape Hatches & Git Config

| Control | Scope | Effect |
| :--- | :--- | :--- |
| `git commit --no-by ...` | Single commit | Safely stripped by the shim; passes straight to real `git` without clearing `by-session.json` (literal `-m "--no-by"` is preserved). |
| `GIT_BY_DISABLE=1` | Process / shell | Short-circuits the shim before any argument parsing and executes real `git` directly. |
| `git config by.enabled false` | Repo / global / `-c` | Disables passive shim interception (also supports one-off `git -c by.enabled=false commit`). |
| `git config by.author off` | Repo / global | Keeps human `GIT_AUTHOR_NAME` untouched while still writing canonical AI trailers. |
| `git config by.sessionTTL 12h` | Repo / global | Sets expiration for `by-session.json` in passive shim mode (default `12h`; accepts Go durations or `<N>d`; `0`/`off`/`false`/`never` disables expiry). |
| `GIT_BY_HOME` | Process / shell | Overrides shim base directory (default `~/.git-by`). |

<details>
<summary><strong>Full Flag & Environment Variable Reference</strong></summary>

<br />

**`git by setup`**
- `--no-path` — Skip editing shell profiles and Windows `PATH` registries (`HKCU` User `PATH` / `HKLM` Machine `PATH`)
- `--no-hooks` — Skip installing `~/.git-by/hooks` and configuring global `core.hooksPath`
- `--system` — Windows only (run from an elevated Administrator terminal): additionally prepend/remove `%USERPROFILE%\.git-by\shims` in `HKLM` `Machine PATH` and broadcast `WM_SETTINGCHANGE`
- `--uninstall` (alias `--remove`) — Remove the shim binary, managed global hooks (restoring `by.previousHooksPath`), managed `# >>> git-by initialize >>>` profile blocks, and Windows `PATH` entries cleanly
- `--dry-run` — Preview planned changes without writing to disk or registry
- `--no-color` — Disable ANSI color output

**`git by doctor`**
- `--json` — Output structured JSON diagnostic report
- `--strict` — Exit with code `1` if any warning or health issue is detected
- `--no-color` — Disable ANSI colors

**`git by status`**
- `--no-color` — Disable ANSI colors

**`git by set <role> <model>`**
- `--harness <name>` — Record agent harness (e.g., `claude-code@1.0.24`, `pi@1.0.0`)
- `--tool <tool>` — Record verification/external tools (repeatable or comma-separated)
- `--replace` — Replace existing implementers/tools instead of appending

**`git by unset <role|harness|tools>`**
- `--tool <name>` (or `git by unset tool <name>`) — Remove specific verification tool(s) (repeatable or comma-separated)

**`git by commit`**
- `--orch`, `--orchestrator <model>` / `--plan`, `--planner <model>` / `--impl`, `--implementer <model>` (repeatable) / `--rev`, `--reviewer <model>` / `--committer <model>`
- `--harness <name>` / `--tool <tool>` (repeatable)
- `--trailers-only` — Keep human Git Author untouched while writing canonical trailers
- `--clear-trailers` — Strip managed AI trailers and author attribution suffix (ideal with `--amend`)
- All native `git commit` flags (`-m`, `-am`, `-S`, `--amend`, `--no-verify`, `--author`, `-- <paths>`, etc.) are forwarded verbatim.

**`git by log`**
- `--impl`, `--plan`, `--orch`, `--rev`, `--committer`, `--harness`, `--tool` (repeatable or comma-separated)
- `--ai` / `--human` — Show only AI-attributed or human-authored commits
- `--no-color` — Disable ANSI colors; native `git log` flags (`-n`, `--oneline`, `--format=...`, `--stat`, `-p`, `--since`, `--until`, `--author`, `--no-merges`, `--reverse`, `<rev-range>`, `-- <paths>`) are forwarded.

**`git by blame`**
- `-L <start>,<end>` (repeatable), `-w`, `-M[<n>]`, `-C[<n>]`, `--first-parent`, `--root`, `--json`, `--no-color`

**`git by check`**
- `--strict`, `--require-provenance`, `--require-trailers` (`--require-trailers-on-ai`), `--require-harness`, `--require-reviewer`, `--allow-provider <name>`, `--allow-model <id>`, `--allow-harness <name>`, `--require-tool <tool>`, `--no-merges`, `--json`, `--no-color`
- Git config policy keys: `by.check.require-provenance`, `by.check.require-trailers-on-ai`, `by.check.require-harness`, `by.check.require-reviewer`, `by.check.allowed-providers`, `by.check.allowed-models`, `by.check.allowed-harnesses`, `by.check.required-tools`

**`git by stats`**
- `--since <date>`, `--until <date>`, `--path <dir>` (repeatable), `--author <pattern>`, `--trend <week|month>`, `--repo <dir>` (repeatable), `--repos <d1,d2,...>`, `--normalize`, `--format <terminal|json|md>`, `--json`, `--badge <output.svg>`, `--badge-style <card|shields>`, `--shields <output.svg>`, `--theme <auto|dark|light>`, `--top <n>` (default `5`), `--no-color`

**`git by completion <bash|zsh|fish|powershell>`**
- Generates completion scripts for `git-by` and `git by`.

**Environment Variables**
- `GIT_BY_ORCHESTRATOR`, `GIT_BY_PLANNER`, `GIT_BY_IMPLEMENTER`, `GIT_BY_REVIEWER`, `GIT_BY_COMMITTER`, `GIT_BY_HARNESS`, `GIT_BY_TOOLS`
- `GIT_BY_DISABLE=1` — Globally disable the passive Git shim for the process tree
- `GIT_BY_HOME` — Override `~/.git-by` base directory
- `NO_COLOR` — Disables ANSI colors across CLI commands when non-empty

</details>

---

## Coverage & Security Boundaries

To keep expectations transparent and honest, the following boundaries are inherent to OS process models and Git's internal architecture:

1. **Git Invocations That Bypass the `$PATH` Shim**
   - **Git internal `--exec-path` subprocesses:** When Git runs, it prepends its own `--exec-path` (e.g., `/usr/libexec/git-core`) to child `$PATH`. As a result, commits created internally by `git rebase --continue`, `git cherry-pick`, `git revert`, Git hooks calling `git`, shell aliases prefixed with `!`, and external helpers such as `git-flow` do not re-enter the `$PATH` shim.
   - **Non-`commit` commands:** Automated commits produced by `git merge`, `git am`, or `git pull` do not invoke the `commit` subcommand gate.
   - **Clients bypassing `$PATH`:** In-process `gitoxide` / `libgit2` clients that honor global `core.hooksPath` (such as Oh My Pi `d.commit()` and `omp commit`) are covered by the global `~/.git-by/hooks/commit-msg` fallback (injecting canonical AI trailers while leaving the Git `Author` name untouched). Tools that bypass both `$PATH` and Git hooks entirely, or repos overriding `core.hooksPath` locally without invoking the shim, remain outside automatic capture.
2. **Separate Setup Across Execution Environments**
   - WSL2 distributions, Remote-SSH hosts, Dev Containers, and Docker containers each maintain isolated `$PATH` and PID namespaces. Run `git by setup` inside each environment you commit from, and restart running IDE / agent processes after initial setup.
3. **Subagent Granularity & AI-Native IDE Full-Tree Coverage**
   - Subagents spawned by Claude Code share their parent session's `CLAUDE_CODE_SESSION_ID`, so the passive probe resolves the main session's model.
   - Under AI-native IDEs (Cursor, Antigravity, Windsurf, Trae, Kiro), once the IDE inherits the shim `$PATH`, commits made via the IDE's graphical **Commit** button are also attributed to that IDE harness. In repositories where you do not want automatic IDE attribution, set `git config by.enabled false`.
4. **Threat Model: Self-Reported Provenance**
   - Git `Author` headers and `Assisted-by` / `X-Agent-*` trailers are **self-reported collaborative provenance metadata**. Anyone with local commit rights can edit commit messages or bypass attribution with `--no-by`. `git-by` metadata is **not** a tamper-proof cryptographic attestation; cryptographic identity integrity continues to rest on the human developer's GPG / SSH commit signatures (`-S`).

---

## License

Released under the [MIT License](./LICENSE).
