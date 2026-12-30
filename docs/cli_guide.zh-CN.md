# flashcli 命令指南

[English](cli_guide.md) · **简体中文**

`flashcli` 是 FlashRT Model Bundle 的主机 CLI。Bundle ref 有两种形式：FlashHub ref（`flashcli-bundle/<name>:<version>[@variant]`）或包含 `flashcli-bundle.json` 的本地目录。

查看某条命令的完整参数：`flashcli <command> --help`。`run`/`serve` 的 bundle 专属参数用 `flashcli <command> <ref> --help`。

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
| `flashcli doctor` | 探测主机能力与 accelerator env-key，按 host/accelerator/checks/warnings/mirror/tools 分组输出（无警告时省略 warnings）；只探测适用于当前主机厂商的检查项，并返回完整用户 home 和 FlashCLI 数据目录作为路径显示锚点。`--verbose` 展开探测细节，`--json` 输出结构化结果，`--python-abi` 覆盖 ABI 后缀。 |
| `flashcli du` | 显示 bundles、models、runtimes、caches 的唯一磁盘占用，并显示信息性 `runtime_cache` 汇总（已包含在 `models` 中）。 |
| `flashcli upgrade` | 用 release 二进制替换独立 CLI，同时替换自身安装目录中的 `flashcli_bundle-*.whl`；旧 release 没有 wheel 时回退二进制 + `install.env`。`--check`、`--version`、`--base-url`、`--url`、`--sha256`、`--target`、`--insecure`。 |
| `flashcli uninstall` | 卸载独立 CLI（程序、wheel、安装标记、PATH 项/软链接），保留模型、bundle、runtime 等数据。默认交互确认；脚本用 `-y`/`--yes` 跳过。 |
| `flashcli purge` | 执行 uninstall 并删除该安装数据目录下的全部 flashcli 数据。默认交互确认；脚本用 `-y`/`--yes` 跳过。 |
| `flashcli version` | 打印 CLI 版本。 |
| `flashcli completion <shell>` | 生成 shell 补全脚本；不在 `flashcli -h` 中显示。 |
| `flashcli help [command]` | Cobra 内置帮助。 |

`weights pull` 已删除：统一使用 `flashcli pull <ref>`（也接受本地路径）。

## 人类可读路径与确认

CLI 的人类可读状态、路径结果和 desktop 日志视图会把操作系统用户 home 下的绝对路径缩写为 `~`（例如 Linux 的 `~/.flashcli/runtimes/...` 或 Windows 的 `~\AppData\Local\flashcli\runtimes\...`）。JSON/API 值、文件操作、磁盘原始日志和导出的诊断日志仍保留完整路径。`flashcli doctor --json` 返回完整的 `home` 与 `flashcli_home` 字段，可用于还原缩写路径。

`uninstall` 与 `purge` 默认要求确认。只有 `y`/`Y` 才继续；空 Enter、`n` 或其他回答都会打印 `Aborted`、不修改任何内容并以退出码 0 结束。无输入（非交互 EOF）时命令以退出码 1 失败，并提示使用 `--yes`。该参数只跳过提示：marker 校验、legacy 安装拒绝和 purge 路径安全检查仍会在任何删除前执行。

## 平台说明

release 发布 `flashcli-windows-amd64.exe`、Linux 二进制和带版本的 `flashcli_bundle-*.whl`。独立 CLI 使用单一安装根目录（Windows 默认 `%LOCALAPPDATA%\flashcli`，Linux 默认 `~/.flashcli`），程序与 wheel 在 `bin/` 下，数据在同一根目录。`install.ps1`/`install.sh` 支持 `-InstallDir`/`-HomeDir` 与 `--dir`/`--home`，只有独立 CLI 进入 PATH。`flashcli upgrade` 校验 `sha256sums.txt` 并同时替换二进制与 wheel（Windows 以 `.old` 备份），也可以使用 `go build -o flashcli.exe ./cmd/flashcli` 的源码构建。Python bundle 使用选中的 `...-windows-x86_64-py{PY}` runtime cell 与 `.pyd` 原生扩展，bundle venv 解释器位于 `venv\Scripts\python.exe`；bundle 校验拒绝 Windows cell 中的 `.so`（运行时加载器仍保留对已发布 PE `.so` 映像的兼容回退）。`run`/`serve` 通过子进程执行 `python -m flashcli_bundle.infer` 并透传退出码。独立 Windows CLI 按 `FLASHCLI_BUNDLE_PIP_SPEC`、本地 checkout、exe 同目录或 `%FLASHCLI_HOME%\lib` 下的 `flashcli_bundle-*.whl`、git fallback 的顺序解析 `flashcli-bundle[infer]`。已有 bundle venv 只在 `CACHE_SCHEMA_VERSION` 低于 host 的 `RequiredCacheSchema` 时自动重装 `flashcli-bundle[infer]`。Windows 的 `native-exec`/`native-abi` bundle 会明确 fail closed（本版本暂不支持）。

flashserver/desktop 安装包不再附带 `flashcli`；flashserver 通过内部 `flashserver modelserve <bundle-ref> ...` 启动模型子进程。WSL 也使用同一方案，程序位于 `/usr/bin/flashserver`，支持文件位于 `/usr/lib/flashserver`。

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

主机参数（`--checkpoint`、`--mtp-checkpoint`、`--quiet`、`--no-auto-install`）会在 bundle 收到 argv 前被剥离。`--checkpoint` 使用本地权重而不是缓存。`--help` 只解析 bundle manifest，不下载 bundle 树、权重或运行时。

`bundle install` 会先应用所选 v4 环境覆盖再创建 venv。`bundle sync` 会准备运行时但不会下载权重；需要权重时使用 `pull` 或 `run`/`serve`。

## 退出码

| 退出码 | 含义 |
|--------|------|
| `0` | 成功 |
| `1` | 命令失败（校验、IO、用户取消、资源缺失等） |
| `2` | 主机环境问题（缺少 GPU/运行时/工具） |

错误写入 stderr。支持的命令可用 `--quiet`/`-q` 关闭进度输出。

## 环境变量

`FLASHCLI_HOME`、镜像选择、`FLASHCLI_RUNTIME_ENV_KEY`、`FLASHCLI_SKIP_PREFLIGHT` 等主机开关见 [environment.zh-CN.md](environment.zh-CN.md)。`flashcli doctor --json` 输出与打包脚本一致的宿主摘要。
