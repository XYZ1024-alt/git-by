<div align="center">

# `git-by`

**零侵入 `$PATH` Git 包装器与被动进程/会话探针，为 Git 与多智能体协作提供签名安全的 AI 代码溯源。**

[![Go Version](https://img.shields.io/badge/Go-1.23%2B-00ADD8?style=flat-square&logo=go)](https://go.dev/)
[![Zero Dependencies](https://img.shields.io/badge/Dependencies-Zero%20(Pure%20Stdlib)-3fb950?style=flat-square)](#项目概览)
[![Spec](https://img.shields.io/badge/Spec-Linux%20Kernel%20Assisted--by-58a6ff?style=flat-square)](#溯源规范与架构)
[![GPG / SSH Safe](https://img.shields.io/badge/GPG%20%2F%20SSH%20Signing-100%25%20Intact-a371f7?style=flat-square)](#项目概览)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg?style=flat-square)](./LICENSE)

[**English**](./README.md) · **简体中文**

[项目概览](#项目概览) · [安装](#安装) · [快速上手](#快速上手) · [被动探针](#被动探针与多会话隔离) · [核心用法](#核心用法) · [溯源规范](#溯源规范与架构) · [CLI 速查](#cli-速查与配置) · [覆盖边界](#覆盖范围限制与安全边界)

<br />

<img src="./assets/ai-provenance.svg" alt="git-by AI Provenance Card" width="840" />

</div>

---

## 项目概览

`git-by` 是一款纯 Go 标准库编写、零外部依赖（`CGO_ENABLED=0`）的**双层溯源引擎（`$PATH` Git Shim + 全局 `~/.git-by/hooks` 兜底）+ 被动进程/会话探针 + 原生 `git by` CLI**。它在 Git 计算 Commit 哈希与加密签名**之前**单趟注入 AI 溯源信息——开发者与各类编程 Agent 照常执行原生 `git commit`（或 Oh My Pi `d.commit()` / `omp commit` 等进程内 `gitoxide`/`libgit2` 提交）即可，无需改动任何 Agent 的提示词或配置目录。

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

- **零系统提示词 Token 开销，零模型 ID 幻觉** — 不再向 Agent 注入规则文档，不消耗任何上下文 Token，也不会因模型自我报告漂移或产生幻觉；溯源信息直接采集自运行时的进程树、经核实的环境变量指纹与会话日志。
- **零写入任何 AI Agent 配置目录** — 绝不改动 `~/.claude/`、`~/.codex/`、`.cursorrules` 或任何工具的私有配置文件，单一的 `~/.git-by/shims/git` 即可统一覆盖所有 CLI Agent 与 AI IDE。
- **透明穿透 Shell 脚本与 Makefile** — 无论是脚本、Makefile、构建流水线还是嵌套调用的 CLI Agent，只要执行普通 `git commit` 即可自动经由 `$PATH` Shim 完成溯源。
- **GPG / SSH 签名与 GitHub 贡献图 100% 完好** — 仅在内存中传入 `GIT_AUTHOR_NAME` 并通过临时链式 `prepare-commit-msg` 单趟写入 Trailers：绝不事后 `post-commit --amend`、绝不修改 `.git/config`、绝不伪造机器人 `Co-authored-by` 邮箱，确保 `-S` 加密签名有效且 GitHub 绿格子 100% 归属开发者本人。
- **严格 Fail-Open 故障降级** — 约 99.5% 的非 `commit` 命令以零磁盘 I/O 极速直通真实 `git`；被动 `commit` 路径全程受顶层 `recover()` 兜底保护，任何探针、配置或临时目录异常均只向 `stderr` 打印脱敏单行警告并立即回退真实 `git`，确保全机 Git 永不瘫痪。
- **Worktree 隔离、合规审计与流式统计** — 按 Worktree 独立隔离 `by-session.json`（默认 12 小时 TTL），内置 `git by log` / `blame` / `check` 审计与恒定内存 `git by stats` 看板、Markdown/JSON 报表及深浅色自适应 SVG 卡片。

<details>
<summary><strong>为什么选择 <code>$PATH</code> Git Shim，而非 Prompt 规则、<code>Co-authored-by</code> 或 <code>--amend</code>？</strong></summary>

<br />

| 对比维度 | `git-by`（`$PATH` Shim） | Prompt 规则 / Agent Hook | 伪造 `Co-authored-by` | `post-commit --amend` | 修改 `.git/config` |
| :--- | :---: | :---: | :---: | :---: | :---: |
| **系统提示词 Token 开销** | **零开销** | 每轮对话持续消耗 | 依赖提示词 | 无 | 无 |
| **模型 ID 准确度** | **运行时事实（零幻觉）** | 易受 LLM 漂移影响 | 手动 / 提示词 | 手动 / 提示词 | 仅静态配置 |
| **写入 Agent 配置目录** | **零侵入** | 需修改各工具规则文件 | 修改提示词 | 写入仓库钩子 | 污染 `.git/config` |
| **脚本 / Makefile 穿透** | **透明穿透（`$PATH`）** | 子 Shell 易绕过 | 易绕过 | 脆弱 | 全局竞态 |
| **GPG / SSH 签名（`-S`）** | **100% 完好有效** | 有效 | 有效 | **签名损坏**（重写 SHA） | 有效 |
| **GitHub 绿格子统计** | **100% 归属人类** | 归属人类 | 混入虚假机器人账号 | 归属人类 | 改邮箱即丢失 |
| **异常降级策略** | **严格 Fail-Open** | 静默漏报或钩子阻断 | 手动处理 | 丢失或重复 amend | **残留脏配置** |
| **运行时体积与依赖** | **单文件静态二进制（0 依赖）** | 多套规则与脚本 | 无 | Shell / Node / Python | Shell 脚本 |

</details>

---

## 安装

Git 会自动将 `$PATH` 中的 `git-by` 可执行文件识别为原生子命令 **`git by`**。

```bash
# Go 工具链安装（推荐，Go 1.23+）
go install github.com/XYZ1024-alt/git-by/cmd/git-by@latest

# Homebrew (macOS / Linux)
brew install XYZ1024-alt/tap/git-by

# Scoop (Windows)
scoop bucket add git-by https://github.com/XYZ1024-alt/scoop-bucket
scoop install git-by

# 源码编译安装
git clone https://github.com/XYZ1024-alt/git-by.git && cd git-by && make install
```

也可前往 [GitHub Releases](https://github.com/XYZ1024-alt/git-by/releases) 下载适用于 Linux、macOS、Windows（`amd64` / `arm64`）的零依赖预编译静态二进制包（`CGO_ENABLED=0`）。

---

## 快速上手

### 1. 一键部署 `$PATH` Git Shim（`git by setup`）

安装完成后只需运行一次：

```bash
git by setup
```

`git by setup` 默认部署双层拦截架构：
1. **`~/.git-by/shims/git`**（Windows 为 `%USERPROFILE%\.git-by\shims\git.exe`，可通过 `GIT_BY_HOME` 自定义根目录），并通过受控的 `# >>> git-by initialize >>>` 标记块幂等置顶至各 Shell 的 `$PATH`。
2. **`~/.git-by/hooks/` 与全局 `core.hooksPath`**，为绕过 `$PATH` 的进程内 `gitoxide`/`libgit2` 客户端（如 Oh My Pi `d.commit()`、`omp commit`）提供透明的 `commit-msg` 兜底注入。若宿主机此前已配置全局 `core.hooksPath`，将自动保存至 `by.previousHooksPath` 并与各仓库本地 `.git/hooks/*` 无缝链式转发（执行 `git by setup --uninstall` 时完整还原）；传入 `--no-hooks` 可跳过全局钩子安装。

| 平台 | 默认 `git by setup` 写入目标（无需管理员权限） | 实现细节 |
| :--- | :--- | :--- |
| **macOS** | `~/.zshenv`、`~/.zprofile`、`~/.zshrc`、`~/.bashrc`（若存在）、`~/.config/fish/conf.d/git-by.fish` | 在系统 `/etc/zprofile` 运行 `path_helper` 重排 `/usr/bin` 之后再次将 Shim 顶回首位；软链接优先指向 `$PATH` 中的稳定 `git-by` 路径（防止 Homebrew 升级后悬空）。 |
| **Linux** | `~/.zshenv`、`~/.profile`、`~/.bashrc`、`~/.config/fish/conf.d/git-by.fish`、`~/.config/environment.d/10-git-by.conf` | 通过 `environment.d` 让 systemd 桌面会话与 IDE 直接继承 Shim `$PATH`。 |
| **Windows** | PowerShell 7 与 Windows PowerShell 5.1 `$PROFILE`、Git Bash（`~/.bashrc`、`~/.bash_profile`）、`HKCU\Environment\Path`（用户级 `PATH`） | 全程免管理员提权；始终部署独立静态二进制副本（绝不创建 NTFS 符号链接）并结合 `Rename-Aside` 实现升级与卸载零自锁，同时自动授予 AppContainer 沙箱读取与执行 ACL（`ALL APPLICATION PACKAGES` / `ALL RESTRICTED APPLICATION PACKAGES`），确保 `agy`、`codex` 等受限沙箱环境无缝执行 `shims\git.exe`。 |

> **Windows 用户级 `PATH`、AppContainer 沙箱兼容与可选 `--system`：** 默认情况下（无需管理员权限），`git by setup` 会同时将 `%USERPROFILE%\.git-by\shims` 写入用户注册表 `HKCU\Environment\Path`（使 `agy`、`codex` 等基于注册表 `PATH` 初始化权限的 Windows AppContainer 沙箱在启动时自动识别并放行 Shim 目录），并在 PowerShell 7、Windows PowerShell 5.1 与 Git Bash Profile 末尾将其置顶至系统 Git 之前。由于 Windows 拼装原生进程环境变量固定遵循 `Machine PATH + User PATH` 顺序，而 Git for Windows 通常位于系统级 `Machine PATH`（`C:\Program Files\Git\cmd`），若希望不加载 Shell Profile 的调用场景（如 `pwsh -NoProfile`、直接 `CreateProcess("git")` 派生的子进程或桌面 GUI 提交按钮）同样优先命中 Shim，可在以管理员身份运行的终端中执行 **`git by setup --system`**，将 `%USERPROFILE%\.git-by\shims` 一并置顶写入 `HKLM` 系统 `Machine PATH`。

首次配置完成后：

1. 新开终端（或在当前 Shell 执行 `hash -r` 刷新命令缓存），并**重启正在运行的 IDE / Agent 进程**使其加载新的 `$PATH`。
2. 运行诊断与状态检查确认一切就绪：

```bash
git by doctor     # 检查 Shim 优先级、版本一致性、真实 git 路径与探针状态
git by status     # 查看脱敏后的实时探针结果、暂存会话与 Author/Trailers 预览
```

### 2. 像往常一样直接运行原生 `git commit`

Shim 生效后，开发者与 AI Agent 均无需改变任何提交习惯：

```bash
# 在 Claude Code、Codex、Gemini CLI、Cursor、Antigravity、脚本或 Makefile 中直接提交：
git add .
git commit -S -m "feat(auth): enforce PKCE S256 verification"
# -> 自动识别当前 Agent 上下文并完成单趟溯源注入，GPG/SSH 签名 100% 完好！

# 在纯人类终端（无 AI 宿主且无暂存会话）中提交：
git commit -m "chore: update dependencies"
# -> 零修改直通原生 git。
```

随时可使用逃生开关跳过溯源：

```bash
git commit --no-by -m "chore: manual hotfix"   # 安全剥离 --no-by 并直通真实 git
GIT_BY_DISABLE=1 git commit -m "..."           # 进程级全局禁用，零参数解析极早直通
git config by.enabled false                    # 在当前仓库关闭被动 Shim 拦截
```

---

## 被动探针与多会话隔离

当 `shims/git` 拦截到 `git commit`（或非 `!` 开头且展开为 `commit` 的 Git 别名，如 `alias.ci = commit`）时，探针引擎按以下 **8 级优先级瀑布**由高到低解析 AI 溯源上下文：

1. **显式 CLI 参数** — 仅限显式执行 `git by commit --impl ...` 时生效。
2. **`GIT_BY_*` 环境变量** — 经过严格字符消毒后覆盖会话与探针结果。
3. **未过期的 Worktree `by-session.json`** — 通过 `git by set` 暂存，受 `by.sessionTTL`（默认 **`12h`**）过期保护。
4. **当前生效 Harness 专属 `*_MODEL` 环境变量** — 严格按命中的 Harness 读取对应变量（`claude-code` 读 `ANTHROPIC_MODEL` / `CLAUDE_MODEL`、`codex` 读 `CODEX_MODEL` / `OPENAI_MODEL`、`gemini-cli` 读 `GEMINI_MODEL`、`opencode` 读 `OPENCODE_MODEL`、`pi` 读 `PI_MODEL`、`aider` 读 `AIDER_MODEL`）。
5. **最近祖先 CLI 进程命令行 `--model` / `-m` 参数** — 零 CGO 读取操作系统进程树命令行提取。
6. **精确 `SESSION_ID` / `THREAD_ID` 绑定的尾部反向滑窗查找** — 仅在存在唯一会话主键时按 `64 KiB` 分块反向扫描（上限 `4 MiB`）：
   - `agy` / `antigravity`（`ANTIGRAVITY_CONVERSATION_ID`）：`<appDataDir>/brain/<uuid>/.system_generated/logs/transcript.jsonl`（提取最后一条 `PLANNER_RESPONSE` 的完整 `model` ID，保留推理档位后缀）。
   - `claude-code`（`CLAUDE_CODE_SESSION_ID`）：`~/.claude/projects/*/<uuid>.jsonl`（提取最后一条 `assistant` 的 `message.model`）。
   - `codex`（`CODEX_THREAD_ID`）：`$CODEX_HOME/sessions/*/*/*/rollout-*-<uuid>.jsonl`（提取最后一条 `turn_context.payload.model`）。
   - `opencode`（`OPENCODE_SESSION_ID`）：仅解析纯 JSON 会话元数据（遇 SQLite `opencode.db` 静默跳过，坚守零外部依赖）。
   - `omp` / `pi`（`PI_SESSION_FILE` / `PI_SESSION_ID`）：反向扫描精确绑定的会话 `.jsonl`，提取当前生效模型与 `runtime.version`。
   - **严格多会话隔离：** 缺乏唯一会话 ID 时**严禁**按目录 `mtime` 盲扫，彻底杜绝多窗口并行会话串台。
7. **消毒后的公开静态配置兜底** — 读取上限 `64 KiB`（仓库级优先于用户级：`.claude/settings.local.json`、`.claude/settings.json`、`~/.claude/settings.json`、`$CODEX_HOME/config.toml` / `~/.codex/config.toml`、`.gemini/settings.json`、`~/.gemini/antigravity-cli/settings.json`、`opencode.json`、`~/.omp/agent/config.yml`——当执行 `omp commit` 时按 `modelRoles.commit` → `smol` → `default` 顺序解析、`~/.pi/agent/config.yml` / `settings.json`、`.aider.conf.yml`）。所有来自外部或仓库文件的不可信值均须通过严格白名单校验（仅允许 `[A-Za-z0-9._:+/@-]`、上限 `128` 字节，拒绝空格、`\r`/`\n`、`<>` 与控制字符），非法值直接丢弃，阻断恶意仓库注入伪造 Author 或 Trailer。
8. **Harness-only 回退** — 对于 Cursor、Windsurf 等不暴露动态模型的 GUI IDE（或无活跃会话 ID 的内置终端），回退生成 `Author: <Name> by <harness>`、`Assisted-by: <harness>` 与 `X-Agent-Harness: <harness>`，绝不伪造 `X-Agent-Implementer`。

### 最近祖先优先（Innermost-Agent-Wins）与提交门禁保护

- **嵌套宿主隔离与防 PID 复用：** 探针沿 `git` 的父进程链由近及远向上扫描（Linux `/proc`、macOS `sysctl`/`kinfo_proc`、Windows Toolhelp32 + PEB），每层校验 `parent.StartTime <= child.StartTime` 防范 PID 复用误判，并对脱离会话的 `tmux`/`screen`/`zellij` 复用器执行环境去污。**距离 `git` 最近的 Agent 唯一胜出**——例如在 Antigravity 内置终端中运行 `claude` 时（`git → bash → claude → pwsh → language_server → Antigravity`），探针在 `claude` 处立即锁定 `claude-code` 并停止，彻底忽略外层继承的 `ANTIGRAVITY_AGENT=1`。
- **机密凭据零泄露：** `git by status`、`git by doctor` 与所有 stderr 诊断信息仅输出命中的环境变量**键名（Key）**（如 `env:CLAUDE_CODE_SESSION_ID`），严禁打印任何环境变量原始值。
- **合并、预览与 `--amend` 安全门禁：**
  - 检测到 `MERGE_HEAD`（合并冲突收尾提交）或 `-C`/`-c`（复用提交信息）时自动跳过打标，直通真实 `git`。
  - 只读预览标志（`-h`、`--help`、`--dry-run`、`--short`、`--porcelain`、`--long`）原样直通且绝不误删 `by-session.json`。
  - 执行 `--amend` 时，若原 `HEAD` 作者邮箱与当前 `user.email` 不同（如 `git rebase -i` 编辑同事提交），**严禁改写原作者 `Author` 姓名**；若为同一作者且原 `HEAD` 已记录具体 `X-Agent-*` 模型而当前探针仅为 Harness-only，则自动继承原模型归属不降级。
  - `by-session.json` 超过 `by.sessionTTL` 后，被动 Shim 不自动套用也不静默删除，仅在 `stderr` 与 `status` 提示已过期（可执行 `git by clear` 清理，或显式运行 `git by commit` 强制使用）。

<details>
<summary><strong>查看被动探针内置识别的 CLI Agent、AI IDE 与编辑器扩展</strong></summary>

<br />

- **CLI 智能体（17 款）：** Antigravity CLI (`agy`)、Claude Code (`claude-code`)、OpenAI Codex (`codex`)、Gemini CLI (`gemini-cli`)、OpenCode (`opencode`)、Pi Agent (`pi`)、Oh My Pi (`omp`)、Aider (`aider`)、Goose (`goose`)、Crush (`crush`)、Factory Droid (`droid`)、Amp (`amp`)、Qwen Code (`qwen-code`)、Kimi Code (`kimi-code`)、DeepSeek Harness (`dsh`)、OpenHands (`openhands`)、Hermes Agent (`hermes`)。
- **AI 原生 IDE（5 款）：** Antigravity (`antigravity`)、Cursor (`cursor`)、Windsurf (`windsurf`)、Trae (`trae`)、Kiro (`kiro`)。
- **VS Code / JetBrains 扩展 ID 精确门控（6 款）：** Cline (`cline`)、Roo Code (`roo-code`)、Kilo Code (`kilocode`)、GitHub Copilot (`copilot`)、Continue (`continue`)、Augment (`augment`)——仅在祖先进程链命中对应扩展 ID 时激活，确保普通 VS Code / JetBrains 终端保持纯净人类环境。

</details>

---

## 核心用法

### 多智能体分步接力（`set` / `unset` / `status` / `clear` / `commit`）

当一次提交由多个模型按角色接力完成时，可在当前 Worktree 独立存储的 `$(git rev-parse --git-path by-session.json)` 中暂存完整角色分工（多 `git worktree` 并行互不干扰）：

```bash
git by set orch anthropic/claude-opus-5.5 --harness pi@1.0.0
git by set plan openai/gpt-6.2-astra
git by set impl openai/gpt-6-astra --tool go-test
git by set impl anthropic/claude-sonnet-5.5 --tool golangci-lint # 默认按序去重追加
git by set rev  google/gemini-4-carbon

git by status                                                    # 预览探针与暂存会话
git commit -m "feat(engine): add zero-amend hook forwarding"     # 提交成功后自动清空会话
```

| 角色名称 | 简写别名 | 赋值行为 |
| :--- | :--- | :--- |
| `orchestrator` | `orch` | 单值（覆盖旧值） |
| `planner` | `plan` | 单值（覆盖旧值） |
| `implementer` | `impl`, `code` | **列表** — 默认按序去重追加（支持逗号分隔）；传 `--replace` 可覆盖重置 |
| `reviewer` | `rev` | 单值（覆盖旧值） |
| `committer` | `commit` | 单值（与唯一 `implementer` 相同时自动省略冗余 Trailer） |

使用 `git by unset <role|harness|tools>`（或 `git by unset --tool <name>`）移除单项字段，或运行 `git by clear` 清空整个暂存会话。

### 无状态单行模式、环境变量与显式 `git by commit`

在 CI 流水线或需要严格错误校验的场景中，可直接传参或通过环境变量注入：

```bash
# 无状态单行提交（严格校验模式）
git by commit --impl anthropic/claude-sonnet-5.5 --plan openai/gpt-6.2-astra --tool vitest -am "feat: PKCE verifier"

# 环境变量注入（同时兼容原生 git commit 与 git by commit）
export GIT_BY_IMPLEMENTER="openai/gpt-6-astra,anthropic/claude-sonnet-5.5"
export GIT_BY_HARNESS="antigravity@2.0"
export GIT_BY_TOOLS="go-test,golangci-lint"
git commit -m "refactor: extract trailer encoder"

# 仅写入 Trailers，保持原始人类 Author 姓名不变
git by commit --trailers-only -m "fix: preserve human author line"

# 一键剥离已有提交中的受管 AI Trailers 与作者归属后缀
git by commit --clear-trailers --amend --no-edit
```

### 历史检索、逐行溯源与 CI 合规校验（`log`、`blame`、`check`）

```bash
# 按 AI 角色、Harness 或验证工具筛选提交历史（透传全部原生 git log 参数）
git by log --ai --oneline -n 20
git by log --impl claude-sonnet-5.5 --harness claude-code --stat
git by log --human --since "30 days ago"

# 文件级逐行 Human vs AI 归属标注
git by blame -L 1,60 cmd/git-by/main.go
git by blame --json internal/probe/detect.go

# 在 CI 中校验溯源合规性与团队策略（支持 by.check.* 配置键）
git by check --strict origin/main..HEAD
git by check --require-reviewer --allow-provider anthropic,openai --require-tool go-test --json
```

### 流式统计看板与自适应 SVG 卡片（`stats`）

```bash
git by stats                                       # 终端可视化统计看板
git by stats --since "2026-01-01" --trend week     # 按周追踪 AI 占比趋势
git by stats --repos ./api,./web --normalize --format md
git by stats --badge ./assets/ai-provenance.svg    # 深浅色自适应 SVG 卡片（--theme auto|dark|light）
git by stats --shields ./assets/ai-badge.svg       # 紧凑单行 Shields.io 风格 SVG 徽章
```

在 Markdown 文档中直接引用生成的卡片：

```markdown
![AI Provenance](./assets/ai-provenance.svg)
```

---

## 溯源规范与架构

### 1. 动态 Author 展示 + 纯人类 Committer 身份

- **主展示模型优先级：** `Implementer[0] > Planner > Orchestrator > Committer`（自动剥离最后一个 `/` 前的厂商前缀，如 `openai/gpt-6-astra` → `gpt-6-astra`）。
- **单主模型：** `GIT_AUTHOR_NAME` 设为 `<user.name> by <short-model-id>`（如 `XYZ1024 by gpt-6-astra`）。
- **多 `Implementer` 协作（`M > 1`）：** `GIT_AUTHOR_NAME` 设为 `<user.name> by <first-short-model-id> & <M-1> more`。
- **Harness-only 降级（未获取到具体模型 ID）：** `GIT_AUTHOR_NAME` 设为 `<user.name> by <harness-base>`（如 `XYZ1024 by antigravity`）。
- **仅 Trailers 模式：** 配置 `git config by.author off`（或为 `git by commit` 传入 `--trailers-only`）可保持原始 `GIT_AUTHOR_NAME` 不变，仅写入规范 Trailers。
- **100% 人类提交身份与邮箱：** `GIT_AUTHOR_EMAIL`、`GIT_COMMITTER_NAME` 与 `GIT_COMMITTER_EMAIL` 始终保持原样。

### 2. 标准化有序 Git Trailers

严格兼容 Linux Kernel `coding-assistants` 社区规范（绝不为 AI 输出 `Co-authored-by` 或 `Signed-off-by`），按固定顺序输出非空字段：

| 顺序 | Trailer 键名 | 格式与规则 |
| :---: | :--- | :--- |
| 1 | `Assisted-by` | `<harness>:<short-model-id> [tool1] [tool2]`（剥离 `@version`；Harness-only 降级时输出单 Token `<harness>`） |
| 2 | `X-Agent-Orchestrator` | `<provider/model-id>` — 顶层编排与任务路由模型 |
| 3 | `X-Agent-Planner` | `<provider/model-id>` — 架构设计与方案规划模型 |
| 4 | `X-Agent-Implementer` | `<provider/model-id>, ...` — 逗号连接，按参与顺序去重（Harness-only 降级时不输出） |
| 5 | `X-Agent-Reviewer` | `<provider/model-id>` — 代码审查与验证模型 |
| 6 | `X-Agent-Committer` | `<provider/model-id>` — 与唯一 `Implementer` 完全相同时自动省略降噪 |
| 7 | `X-Agent-Harness` | `<name[@version]>` — 宿主运行时标识（如 `claude-code`、`pi@1.0.0`、`antigravity`） |

### 3. 运行时架构流程

```mermaid
flowchart TD
    Entry["进程启动: 识别调用身份 (Unix 看 argv[0] / Windows 优先看 Exe 名)"]
    Entry -->|"git-by"| NativeCLI["原生 git by 子命令路由 (严格校验模式)"]
    Entry -->|"shims/git"| TopGuard["顶层 defer recover() 兜底: 任何 panic 均 Fail-Open 回退"]

    TopGuard --> ShortCircuit{"GIT_BY_DISABLE=1、GIT_BY_ACTIVE=1 或超出递归深度 ?"}
    ShortCircuit -->|"是 (零参数解析极早短路)"| FastExec["ExecRealGit: 原样透传参数、环境与控制台信号"]
    ShortCircuit -->|"否"| ParseTop["零 I/O 扫描顶层选项 (保留前置 -C、-c、--git-dir)"]

    ParseTop -->|"子命令 == by"| InProcessCLI["进程内直通 git by CLI (避免 Windows 锁死 shim)"]
    ParseTop -->|"内置非 commit 白名单 (status/diff/log 等)"| FastExec
    ParseTop -->|"未知短词 (如 ci)"| AliasCheck{"非 ! 别名且首词展开为 commit ?"}
    AliasCheck -->|"否"| FastExec
    AliasCheck -->|"是"| CommitGate["进入被动 commit 拦截门禁 (全程 Fail-Open)"]
    ParseTop -->|"子命令 == commit"| CommitGate

    CommitGate --> GateCheck{"含 --no-by 或只读预览标志 (-h/--dry-run/--short/--porcelain) ?"}
    GateCheck -->|"是 (若含 --no-by 则安全剥离)"| FastExec
    GateCheck -->|"否"| RepoCheck["按前置 -C / --git-dir / cwd 发现目标 Worktree"]

    RepoCheck -->|"非仓库 / by.enabled=false / MERGE_HEAD / 含 -C 或 -c"| FastExec
    RepoCheck -->|"正常提交或 --amend"| Probe["被动探针瀑布: 未过期 Session + Env + 最近祖先 + SESSION_ID + 消毒后静态配置"]

    Probe -->|"未命中 AI 上下文 (纯人类终端)"| FastExec
    Probe -->|"探针或临时目录异常"| WarnFallback["stderr 输出脱敏单行警告"]
    WarnFallback --> FastExec
    Probe -->|"命中 AI Harness 或模型"| RepoCommit["Repo.Commit: 保留前置选项与 LC_ALL/TTY，链式转发原钩子，注入 Author & Trailers 并保留 GPG/SSH 签名"]

    RepoCommit -->|"exit == 0 (未过期会话)"| ClearSession["清理当前 Worktree 的 by-session.json"]
    RepoCommit -->|"exit != 0"| KeepSession["保留 by-session.json 供修复后重试"]
```

---

## CLI 速查与配置

| 命令 | 说明 |
| :--- | :--- |
| `git by setup [参数]` | 部署 `~/.git-by/shims/git` 并在各 Shell 中置顶 `$PATH`（或 `--uninstall` 卸载） |
| `git by status [--no-color]` | 展示脱敏后的实时探针、暂存会话（含剩余 TTL）及 `Author`/`Trailers` 预览 |
| `git by doctor [参数]` | 诊断 `$PATH` 顺位、Shim 版本同步、真实 `git` 路径、探针命中与配置状态 |
| `git by set <role> <model> [参数]` | 在当前 Worktree 的 `by-session.json` 中暂存角色、Harness 与工具 |
| `git by unset <target>` | 从 `by-session.json` 中移除单项角色、Harness 或验证工具 |
| `git by clear` | 清空当前 Worktree 暂存的溯源会话（`by-session.json`） |
| `git by commit [参数] [git 参数]` | 显式严格校验提交，完整透传所有原生 `git commit` 参数 |
| `git by log [筛选] [git 参数]` | 按 AI 角色、Harness、工具、`--ai` 或 `--human` 筛选提交历史 |
| `git by blame [参数] [<rev>] <file>` | 逐行标注文件的 Human vs AI 归属 |
| `git by check [参数] [range]` | 校验提交 Trailers 规范、禁用 AI `Co-authored-by` 与团队策略 |
| `git by stats [参数] [<rev-range>]` | 流式统计人类 vs AI 提交与代码行数占比，输出看板、JSON、Markdown 或 SVG |
| `git by completion <shell>` | 生成 Shell 自动补全脚本（`bash`、`zsh`、`fish`、`powershell`） |
| `git by version` / `git by help [命令]` | 查看版本号或任意子命令的详细帮助 |

### 逃生开关与 Git 配置项

| 开关 / 配置 | 作用范围 | 行为说明 |
| :--- | :--- | :--- |
| `git commit --no-by ...` | 单次提交 | 由 Shim 安全剥离并直通真实 `git`，不清空 `by-session.json`（提交消息正文 `-m "--no-by"` 原样保留）。 |
| `GIT_BY_DISABLE=1` | 进程 / Shell | 在解析任何命令行参数前即极早短路，直接透传给真实 `git`。 |
| `git config by.enabled false` | 仓库 / 全局 / `-c` | 关闭被动 Shim 拦截（也支持单次 `git -c by.enabled=false commit`）。 |
| `git config by.author off` | 仓库 / 全局 | 保持原始人类 `GIT_AUTHOR_NAME` 不变，仅注入规范 AI Trailers。 |
| `git config by.sessionTTL 12h` | 仓库 / 全局 | 配置被动 Shim 读取 `by-session.json` 的过期时间（默认 `12h`，支持 Go duration 或 `<N>d`；设为 `0`/`off`/`false`/`never` 永不过期）。 |
| `GIT_BY_HOME` | 进程 / Shell | 覆盖 Shim 默认根目录（默认为 `~/.git-by`）。 |

<details>
<summary><strong>完整命令行参数与环境变量参考</strong></summary>

<br />

**`git by setup`**
- `--no-path` — 跳过修改任何 Shell Profile 与 Windows `PATH` 注册表（`HKCU` 用户 `PATH` / `HKLM` 系统 `PATH`）
- `--no-hooks` — 跳过安装 `~/.git-by/hooks` 与配置全局 `core.hooksPath`
- `--system` — 仅 Windows（需在以管理员身份运行的终端中执行）：额外在 `HKLM` 系统 `Machine PATH` 中置顶或移除 `%USERPROFILE%\.git-by\shims` 并广播 `WM_SETTINGCHANGE`
- `--uninstall`（别名 `--remove`）— 删除 Shim 文件、移除受管全局钩子（并还原 `by.previousHooksPath`），无损剥离各 Shell Profile 中的 `# >>> git-by initialize >>>` 标记块并清理 Windows `PATH` 条目
- `--dry-run` — 仅预览变更计划，零磁盘及注册表写入
- `--no-color` — 禁用 ANSI 颜色输出

**`git by doctor`**
- `--json` — 输出结构化 JSON 诊断报告
- `--strict` — 发现任意警告或健康问题时以退出码 `1` 退出
- `--no-color` — 禁用 ANSI 颜色

**`git by status`**
- `--no-color` — 禁用 ANSI 颜色

**`git by set <role> <model>`**
- `--harness <name>` — 记录宿主标识（如 `claude-code@1.0.24`、`pi@1.0.0`）
- `--tool <tool>` — 记录使用的验证或外部工具（支持重复传参或逗号分隔）
- `--replace` — 覆盖重置已有 `implementer` / `tool` 列表而非追加

**`git by unset <role|harness|tools>`**
- `--tool <name>`（或 `git by unset tool <name>`）— 移除指定的验证工具（支持重复传参或逗号分隔）

**`git by commit`**
- `--orch`、`--orchestrator <model>` / `--plan`、`--planner <model>` / `--impl`、`--implementer <model>`（可重复）/ `--rev`、`--reviewer <model>` / `--committer <model>`
- `--harness <name>` / `--tool <tool>`（可重复）
- `--trailers-only` — 保持人类 `Author` 姓名不变，仅写入规范 Trailers
- `--clear-trailers` — 剥离受管 AI Trailers 与作者归属后缀（常配合 `--amend` 使用）
- 其余所有原生 `git commit` 参数（`-m`、`-am`、`-S`、`--amend`、`--no-verify`、`--author`、`-- <paths>` 等）按原序完整透传。

**`git by log`**
- `--impl`、`--plan`、`--orch`、`--rev`、`--committer`、`--harness`、`--tool`（支持重复传参或逗号分隔）
- `--ai` / `--human` — 仅展示 AI 归属或纯人类提交
- `--no-color` — 禁用颜色；原生 `git log` 参数（`-n`、`--oneline`、`--format=...`、`--stat`、`-p`、`--since`、`--until`、`--author`、`--no-merges`、`--reverse`、`<rev-range>`、`-- <paths>`）完整透传。

**`git by blame`**
- `-L <start>,<end>`（可重复）、`-w`、`-M[<n>]`、`-C[<n>]`、`--first-parent`、`--root`、`--json`、`--no-color`

**`git by check`**
- `--strict`、`--require-provenance`、`--require-trailers`（`--require-trailers-on-ai`）、`--require-harness`、`--require-reviewer`、`--allow-provider <name>`、`--allow-model <id>`、`--allow-harness <name>`、`--require-tool <tool>`、`--no-merges`、`--json`、`--no-color`
- 团队 Git 配置策略键：`by.check.require-provenance`、`by.check.require-trailers-on-ai`、`by.check.require-harness`、`by.check.require-reviewer`、`by.check.allowed-providers`、`by.check.allowed-models`、`by.check.allowed-harnesses`、`by.check.required-tools`

**`git by stats`**
- `--since <date>`、`--until <date>`、`--path <dir>`（可重复）、`--author <pattern>`、`--trend <week|month>`、`--repo <dir>`（可重复）、`--repos <d1,d2,...>`、`--normalize`、`--format <terminal|json|md>`、`--json`、`--badge <output.svg>`、`--badge-style <card|shields>`、`--shields <output.svg>`、`--theme <auto|dark|light>`、`--top <n>`（默认 `5`）、`--no-color`

**`git by completion <bash|zsh|fish|powershell>`**
- 生成适用于 `git-by` 与 `git by` 的 Shell 补全脚本。

**环境变量**
- `GIT_BY_ORCHESTRATOR`、`GIT_BY_PLANNER`、`GIT_BY_IMPLEMENTER`、`GIT_BY_REVIEWER`、`GIT_BY_COMMITTER`、`GIT_BY_HARNESS`、`GIT_BY_TOOLS`
- `GIT_BY_DISABLE=1` — 对当前进程树全局禁用被动 Git Shim
- `GIT_BY_HOME` — 覆盖默认 `~/.git-by` 根目录
- `NO_COLOR` — 非空时禁用 CLI 彩色输出

</details>

---

## 覆盖范围限制与安全边界

为保持诚实、透明的工程预期，以下受操作系统进程模型或 Git 内部机制决定的固有边界特此明确说明：

1. **不经过 `$PATH` Shim 的 Git 调用路径**
   - **Git 自身派生的内部子进程：** Git 主程序启动后会自动把自身的 `--exec-path`（如 `/usr/libexec/git-core`）插到子进程 `$PATH` 最前面。因此 `git rebase --continue`、`git cherry-pick`、`git revert` 自动生成的续跑提交、Git Hooks 内部调用的 `git`、`!` 开头的 Shell 别名以及 `git-flow` 等外部扩展子命令不会再次经过 `$PATH` Shim。
   - **非 `commit` 子命令产生的提交：** `git merge`（非快进自动合并提交）、`git am` 与 `git pull` 不会触发 `commit` 拦截门禁。
   - **绕过 `$PATH` 的客户端：** 遵循全局 `core.hooksPath` 的进程内 `gitoxide` / `libgit2` 客户端（如 Oh My Pi `d.commit()` 与 `omp commit`）已由默认安装的全局 `~/.git-by/hooks/commit-msg` 兜底覆盖（自动写入规范 AI Trailers，保持 Git `Author` 姓名不变）；而既绕过 `$PATH` 又完全不执行 Git Hooks 的客户端仍不在自动捕获范围内。
2. **多运行环境需分别独立安装**
   - WSL2 各发行版、Remote-SSH 远端主机、Dev Containers 与 Docker 容器均拥有各自独立的 `$PATH` 与进程命名空间，需在对应环境内分别运行 `git by setup`，并在首次安装后重启正在运行的 IDE / Agent 进程。
3. **Subagent 识别粒度与 AI 原生 IDE 全覆盖行为**
   - Claude Code 派生的 Subagent 与主会话共享同一个 `CLAUDE_CODE_SESSION_ID`，因此探针解析得到的是主会话所使用的模型。
   - 在 Cursor、Antigravity、Windsurf、Trae、Kiro 等 AI 原生 IDE 下，一旦 IDE 进程继承了 Shim `$PATH`，点击图形界面的「提交」按钮同样会被归属为该 IDE。对于不需要自动归属的仓库，可执行 `git config by.enabled false` 关闭被动拦截。
4. **安全与可信度模型（Threat Model）**
   - Git `Author` 头与 `Assisted-by` / `X-Agent-*` Trailers 属于开发者侧**自声明协作溯源元数据（Self-reported Provenance）**。任何具备本地提交权限的人都可以自行编辑提交信息或使用 `--no-by` 跳过。`git-by` 记录的元数据**不构成**防篡改的密码学审计证据；提交者身份的密码学真实性仍由人类开发者的 GPG / SSH 加密签名（`-S`）保障。

---

## License

基于 [MIT License](./LICENSE) 开源发布。
