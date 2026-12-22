# flashcli 命令指南

<p align="right"><a href="cli_guide.md">English</a> · <strong>简体中文</strong></p>

`flashcli` 是 FlashRT Model Bundle 的主机 CLI。Bundle ref 有两种形式：
FlashHub ref（`flashcli-bundle/<name>:<version>[@variant]`）或包含
`flashcli-bundle.json` 的本地目录。

查看某条命令的完整参数：`flashcli <command> --help`。`run`/`serve` 的
bundle 专属参数用 `flashcli <command> <ref> --help`。

## 命令表

| 命令 | 用途 |
|------|------|
| `flashcli run <ref>` | 运行一次 bundle。主机参数：`--checkpoint`、`--mtp-checkpoint`、`--quiet`/`-q`、`--no-auto-install`、`--help`。 |
| `flashcli serve <ref>` | 通过 HTTP 提供 bundle。主机参数同上，另有 bundle 声明的 serve 参数（如 `--port`）。 |
| `flashcli pull <ref>` | 下载 bundle 树、准备运行时并下载权重。 |
| `flashcli bundle validate [path]` | 校验本地 bundle manifest 与声明的 serve 方法。`--json`、`--execution-only`、`--skip-abi-probe`、`--skip-static-serve`。 |
| `flashcli bundle sync <ref>` | 预取 FlashHub bundle 树并准备运行时（不下载权重）。 |
| `flashcli bundle install <path>` | 把本地 bundle 的 Python 依赖安装到其 venv。 |
| `flashcli bundle clean [ref]` | 删除缓存的 runtime；`--runtime-cache` 只删除该 ref 的派生运行时缓存（不带 ref 时删所有派生缓存）；`--all` 同时删除该 ref 的 bundle、权重和派生缓存，或重置全部 bundle 数据。`--orphans`、`--yes`。 |
| `flashcli models list` | 列出已缓存 bundle 及其 bundle/runtime/权重及派生运行时缓存磁盘占用。 |
| `flashcli models show [ref]` | 显示缓存 bundle、运行时环境、路径和运行时缓存统计；不带 ref 时列出缓存 bundle。 |
| `flashcli cache clean` | 删除共享缓存（下载缓存、基础 Python、uv/m314dl）。模型数据用 `bundle clean`；其它设备的模型缓存由 flashserver/API 清理。`--yes`。 |
| `flashcli cache prune` | 清理未使用的 uv 缓存项。 |
| `flashcli doctor` | 探测主机能力与 accelerator env-key。`--json`、`--python-abi`。 |
| `flashcli du` | 显示 bundles、models、runtimes、caches 的唯一磁盘占用，并显示信息性 `runtime_cache` 汇总（已包含在 `models` 中）。 |
| `flashcli upgrade` | 用 release 二进制替换当前 CLI。`--check`、`--version`、`--base-url`、`--url`、`--sha256`、`--target`、`--insecure`。 |
| `flashcli version` | 打印 CLI 版本。 |
| `flashcli completion <shell>` | 生成 shell 补全脚本；不在 `flashcli -h` 中显示。 |
| `flashcli help [command]` | Cobra 内置帮助。 |

`weights pull` 已删除：统一使用 `flashcli pull <ref>`（也接受本地路径）。

## 平台说明

release 发布 `flashcli-windows-amd64.exe`；Windows 上的 `flashcli upgrade` 会下载该资产并校验
`sha256sums.txt`，安全替换正在运行的可执行文件（旧副本下次启动清理），也可以使用
`go build -o flashcli.exe ./cmd/flashcli` 的源码构建。Python bundle 使用选中的
`...-windows-x86_64-py{PY}` runtime cell 与 `.pyd` 原生扩展，bundle venv 解释器位于
`venv\Scripts\python.exe`；bundle 校验拒绝 Windows cell 中的 `.so`（运行时加载器仍保留对已发布
PE `.so` 映像的兼容回退）。`run`/`serve` 通过子进程执行 `python -m flashcli_bundle.infer` 并透传
退出码。独立 Windows CLI 按 `FLASHCLI_BUNDLE_PIP_SPEC`、
本地 checkout、exe 同目录或 `%FLASHCLI_HOME%\lib` 下的 `flashcli_bundle-*.whl`、git fallback
的顺序解析 `flashcli-bundle[infer]`。Windows 的 `native-exec`/`native-abi` bundle 会明确
fail closed（本版本暂不支持）。

## Shell 补全

`completion` 由 Cobra 生成，刻意不在顶层 help 中展示，但仍可使用：

```bash
source <(flashcli completion bash)          # bash，当前 shell
flashcli completion zsh > "${fpath[1]}/_flashcli"
flashcli completion fish > ~/.config/fish/completions/flashcli.fish
flashcli completion powershell | Out-String | Invoke-Expression
```

## `run` 与 `serve`

ref 必须是第一个非 flag 参数：

```bash
flashcli run flashcli-bundle/qwen3_8b_nvfp4:1.0.0 --prompt "hi"
flashcli serve flashcli-bundle/qwen3_8b_nvfp4:1.0.0 --port 8000
```

主机参数（`--checkpoint`、`--mtp-checkpoint`、`--quiet`、`--no-auto-install`）
会在 bundle 收到 argv 前被剥离。`--checkpoint` 使用本地权重而不是缓存。
`--help` 只解析 bundle manifest，不下载 bundle 树、权重或运行时。

`bundle install` 会先应用所选 v4 环境覆盖再创建 venv。`bundle sync` 会准备
运行时但不会下载权重；需要权重时使用 `pull` 或 `run`/`serve`。

## 退出码

| 退出码 | 含义 |
|--------|------|
| `0` | 成功 |
| `1` | 命令失败（校验、IO、用户取消、资源缺失等） |
| `2` | 主机环境问题（缺少 GPU/运行时/工具） |

错误写入 stderr。支持的命令可用 `--quiet`/`-q` 关闭进度输出。

## 环境变量

`FLASHCLI_HOME`、镜像选择、`FLASHCLI_RUNTIME_ENV_KEY`、`FLASHCLI_SKIP_PREFLIGHT`
等主机开关见 [environment.zh-CN.md](environment.zh-CN.md)。
`flashcli doctor --json` 输出与打包脚本一致的宿主摘要。
