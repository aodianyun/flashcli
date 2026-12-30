#![cfg_attr(all(windows, not(debug_assertions)), windows_subsystem = "windows")]

use std::collections::{HashMap, HashSet};
use std::net::{SocketAddr, ToSocketAddrs};
use std::path::PathBuf;
use std::sync::mpsc::{channel, Receiver, Sender};
use std::sync::OnceLock;
use std::time::{Duration, Instant};

use eframe::egui;
use egui_extras::{Column, TableBuilder};
use serde::{Deserialize, Serialize};
use serde_json::Value;

mod data_access;
mod single_instance;

static API_BASE: OnceLock<String> = OnceLock::new();

const STATE_DIR_NAME: &str = "flashcli-desktop";
const LEGACY_STATE_DIR_NAME: &str = "FlashServer";

/// Per-user client state (settings, the WSL distro marker and the setup API
/// URL): `%LOCALAPPDATA%\flashcli-desktop` on Windows,
/// `~/.config/flashcli-desktop` elsewhere. The legacy `FlashServer` directory
/// is renamed on first use so an upgrade keeps its settings and distro marker.
fn state_dir() -> Option<PathBuf> {
    if let Some(base) = std::env::var_os("LOCALAPPDATA").map(PathBuf::from) {
        let dir = base.join(STATE_DIR_NAME);
        let legacy = base.join(LEGACY_STATE_DIR_NAME);
        if !dir.exists() && legacy.exists() && std::fs::rename(&legacy, &dir).is_err() {
            // A running setup log can hold a handle; keep using the legacy
            // directory so this run still works.
            return Some(legacy);
        }
        return Some(dir);
    }
    std::env::var_os("HOME").map(|h| PathBuf::from(h).join(".config").join(STATE_DIR_NAME))
}

/// The setup engine records the selected API URL for clients: `api-url.txt` in
/// the per-user state dir (Windows installer) and `/etc/flashserver/api-url`
/// (Linux package, world-readable) when the default port was busy.
fn api_base() -> &'static str {
    API_BASE.get_or_init(|| {
        pick_api_url(
            std::env::var("FLASHCLI_DESKTOP_API_URL").ok(),
            state_dir().map(|dir| dir.join("api-url.txt")),
            Some(PathBuf::from("/etc/flashserver/api-url")),
        )
    })
}

/// Resolution order: env override, per-user file, system-wide file, default.
fn pick_api_url(
    env_url: Option<String>,
    state_file: Option<PathBuf>,
    system_file: Option<PathBuf>,
) -> String {
    if let Some(url) = env_url.as_deref().and_then(normalize_api_url) {
        return url;
    }
    for path in [state_file, system_file].into_iter().flatten() {
        if let Ok(text) = std::fs::read_to_string(path) {
            if let Some(url) = normalize_api_url(&text) {
                return url;
            }
        }
    }
    "http://127.0.0.1:8790".to_string()
}

fn normalize_api_url(raw: &str) -> Option<String> {
    let url = raw.trim().trim_end_matches('/');
    if url.starts_with("http://") || url.starts_with("https://") {
        Some(url.to_string())
    } else {
        None
    }
}

fn api_addr() -> &'static str {
    api_base()
        .trim_start_matches("http://")
        .trim_start_matches("https://")
}

/// Data-access grants only make sense when the desktop reaches the daemon on
/// this machine over loopback: the access routes are loopback-only and the ACL
/// must be written to the local filesystem.
fn api_is_local() -> bool {
    let addr = api_addr();
    let host = if let Some(rest) = addr.strip_prefix('[') {
        rest.split(']').next().unwrap_or("")
    } else {
        addr.rsplit_once(':').map(|(h, _)| h).unwrap_or(addr)
    };
    matches!(host, "127.0.0.1" | "localhost" | "::1")
}

#[derive(Clone, Copy, PartialEq, Eq)]
enum DataAccessPreset {
    HomeReadWrite,
    HomeReadOnly,
    Custom,
    None,
}

#[derive(Clone, Copy, PartialEq, Eq)]
enum Tab {
    Overview,
    Models,
    Apps,
    Logs,
    Settings,
}

impl Tab {
    fn label(self) -> &'static str {
        match self {
            Tab::Overview => "状态",
            Tab::Models => "模型",
            Tab::Apps => "应用",
            Tab::Logs => "日志",
            Tab::Settings => "设置",
        }
    }
}

#[derive(Clone, Copy, PartialEq, Eq)]
enum ModelTab {
    Local,
    Hub,
}

/// Verb used for a resync job; completion uses it to offer old-version cleanup.
const RESYNC_VERB: &str = "重新同步";

#[derive(Clone, Default)]
struct ModelRow {
    name: String,
    requested: String,
    bundle_ref: String,
    model_name: String,
    weights_source: String,
    weights_revision: String,
    bundle_ready: bool,
    weights_ready: bool,
    serve: bool,
    bundle_bytes: f64,
    runtime_id: String,
    runtime_bytes: f64,
    weights_bytes: f64,
    weights_key: String,
    runtime_cache_bytes: f64,
    runtime_cache_capacity_bytes: f64,
    runtime_cache_over_capacity: bool,
    loaded: bool,
    endpoint: String,
    pid: i64,
    loaded_at: String,
    capabilities: Option<Vec<String>>,
    owned_by: String,
    variant: String,
    cache_key: String,
    directory: String,
    last_used: String,
    preload: String,
    resident: String,
    active_requests: i64,
}

fn capabilities_allow_chat(caps: Option<&[String]>) -> bool {
    caps.map_or(true, |items| items.iter().any(|c| c == "openai.chat"))
}

fn state_label(state: &str) -> &str {
    match state {
        "absent" => "未准备",
        "preloading" => "准备中",
        "preloaded" => "已准备",
        "unloading" => "卸载中",
        "stopped" => "已停止",
        "starting" => "启动中",
        "ready" => "已启动",
        "busy" => "推理中",
        "stopping" => "停止中",
        other => other,
    }
}

impl ModelRow {
    fn can_chat(&self) -> bool {
        capabilities_allow_chat(self.capabilities.as_deref())
    }

    fn has_capability(&self, name: &str) -> bool {
        self.capabilities
            .as_ref()
            .is_some_and(|items| items.iter().any(|c| c == name))
    }

    fn total_bytes(&self) -> f64 {
        self.bundle_bytes + self.runtime_bytes + self.weights_bytes + self.runtime_cache_bytes
    }

    fn runtime_cache_text(&self) -> String {
        if self.runtime_cache_bytes == 0.0 && self.runtime_cache_capacity_bytes == 0.0 {
            return "—".to_string();
        }
        let mut text = fmt_bytes(self.runtime_cache_bytes);
        if self.runtime_cache_capacity_bytes > 0.0 {
            text.push_str(&format!(" / {}", fmt_bytes(self.runtime_cache_capacity_bytes)));
        }
        if self.runtime_cache_over_capacity {
            text.push_str("（超出声明容量）");
        }
        text
    }

    fn status(&self) -> &'static str {
        match self.resident.as_str() {
            "starting" => return "启动中",
            "busy" => return "推理中",
            "stopping" => return "停止中",
            "ready" => return "已启动",
            _ => {}
        }
        match self.preload.as_str() {
            "preloading" => return "准备中",
            "unloading" => return "卸载中",
            _ => {}
        }
        if self.loaded {
            "已启动"
        } else if self.bundle_ready && self.weights_ready {
            if self.serve {
                "就绪"
            } else {
                "仅 run"
            }
        } else if self.bundle_ready {
            "缺权重"
        } else {
            "缺 Bundle"
        }
    }

    fn active(&self) -> bool {
        self.loaded
            || matches!(
                self.resident.as_str(),
                "starting" | "ready" | "busy" | "stopping"
            )
    }

    fn preload_in_progress(&self) -> bool {
        matches!(self.preload.as_str(), "preloading" | "unloading")
    }

    fn status_color(&self, ui: &egui::Ui) -> egui::Color32 {
        if self.active() || (self.ready() && self.serve) {
            green(ui)
        } else if self.preload_in_progress() {
            ui.visuals().text_color()
        } else if self.ready() {
            ui.visuals().weak_text_color()
        } else {
            red(ui)
        }
    }

    fn state_hover(&self) -> String {
        format!(
            "磁盘：{}\n调度：{}\n活动请求：{}",
            if self.preload.is_empty() {
                "-"
            } else {
                state_label(&self.preload)
            },
            if self.resident.is_empty() {
                "-"
            } else {
                state_label(&self.resident)
            },
            self.active_requests
        )
    }

    fn ready(&self) -> bool {
        self.bundle_ready && self.weights_ready
    }
}

/// Weights keys used by more than one cached model. Their directories are
/// shared by `source/repo@revision`.
fn shared_weights_set(models: &[ModelRow]) -> HashSet<&str> {
    let mut seen: HashSet<&str> = HashSet::new();
    let mut shared: HashSet<&str> = HashSet::new();
    for model in models {
        if model.weights_key.is_empty() {
            continue;
        }
        if !seen.insert(model.weights_key.as_str()) {
            shared.insert(model.weights_key.as_str());
        }
    }
    shared
}

/// Find the local cache row for a FlashHub catalog row. Local rows are keyed by
/// the external model id; the catalog namespace/name is the bundle repo, not the
/// model id. Use the bundle ref only as a last-resort display fallback.
fn hub_local_model<'a>(
    models: &'a [ModelRow],
    model_name: &str,
    version: &str,
) -> Option<&'a ModelRow> {
    let model_name = model_name.trim();
    if model_name.is_empty() {
        return None;
    }
    let version = version.trim();
    let with_version = if version.is_empty() {
        model_name.to_string()
    } else {
        format!("{model_name}:{version}")
    };
    if let Some(local) = models.iter().find(|m| m.name == with_version) {
        return Some(local);
    }
    if let Some(local) = models.iter().find(|m| m.name == model_name) {
        return Some(local);
    }
    if version.is_empty() {
        let prefix = format!("{model_name}:");
        return models.iter().find(|m| m.name.starts_with(&prefix));
    }
    let reference = format!("{model_name}:{version}");
    if let Some(local) = models.iter().find(|m| m.bundle_ref == reference) {
        return Some(local);
    }
    let prefix = format!("{model_name}:");
    models.iter().find(|m| m.bundle_ref.starts_with(&prefix))
}

/// The manual load field takes the model name shown in the local list (a
/// FlashHub model id) or a full `namespace/model` id. A cached row maps to its
/// exact model id; unknown values pass through to the server, which resolves
/// hub model ids.
fn manual_load_ref(input: &str, models: &[ModelRow]) -> String {
    let text = input.trim();
    if text.is_empty() {
        return String::new();
    }
    let matching =
        |m: &ModelRow| m.model_name.eq_ignore_ascii_case(text) || m.name.eq_ignore_ascii_case(text);
    models
        .iter()
        .find(|m| matching(m) && m.ready())
        .or_else(|| models.iter().find(|m| matching(m)))
        .map(|m| m.name.clone())
        .unwrap_or_else(|| text.to_string())
}

/// Example for the use-model dialog. Only the actual inference request is
/// shown; the model list, API docs, and console live in Settings → About.
fn usage_example(model: &ModelRow, gateway_v1: &str) -> String {
    let base = gateway_v1.trim_end_matches('/');
    // The public contract uses the model id; the upstream weights repository is
    // metadata, not a request identifier.
    let model_id = model.name.as_str();
    if model.can_chat() {
        format!(
            "curl {base}/chat/completions -H 'Content-Type: application/json' \\\n  -d '{{\"model\":\"{model_id}\",\"messages\":[{{\"role\":\"user\",\"content\":\"Hello\"}}]}}'"
        )
    } else if model.has_capability("openai.embeddings") {
        format!(
            "curl {base}/embeddings -H 'Content-Type: application/json' \\\n  -d '{{\"model\":\"{model_id}\",\"input\":\"Hello\"}}'"
        )
    } else {
        let caps = model
            .capabilities
            .as_ref()
            .map(|items| items.join(", "))
            .unwrap_or_default();
        format!("# This model does not declare openai.chat.\n# capabilities: {caps}")
    }
}

/// FlashHub model ids are the upstream model names; the bundle repo is an
/// internal detail and the server resolves it. Use the requested model-id form
/// (`namespace/model` or `namespace/model:version`) and send the id only.
fn hub_model_reference(row: &ModelRow) -> Option<(String, String)> {
    // Prefer the form the model id was originally requested with: a versionless
    // id resyncs to the current default version, a pinned id stays pinned.
    let model = if row.requested.trim().is_empty() {
        row.name.trim()
    } else {
        row.requested.trim()
    };
    let body = model
        .rsplit_once(':')
        .map(|(body, _)| body)
        .unwrap_or(model);
    let parts: Vec<&str> = body.split('/').collect();
    if parts.len() != 2 || parts.iter().any(|p| p.is_empty()) {
        return None;
    }
    // The external identifier is the model id; the server resolves the bundle
    // repository itself (repo hint is optional).
    Some((model.to_string(), String::new()))
}

/// Version segment of an external model id (`""` when absent).
fn model_id_version(model: &str) -> &str {
    model
        .rsplit_once(':')
        .map(|(_, version)| version)
        .unwrap_or("")
}

/// Sum bundle and per-model runtime bytes, counting each shared weights key
/// once. Two bundle versions using the same source/repo@revision share one
/// weights directory; runtime directories are per bundle/version.
fn unique_model_bytes(models: &[ModelRow]) -> f64 {
    let mut seen_weights: HashSet<&str> = HashSet::new();
    let mut seen_runtimes: HashSet<&str> = HashSet::new();
    let mut seen_runtime_caches: HashSet<&str> = HashSet::new();
    let mut total = 0.0;
    for model in models {
        total += model.bundle_bytes;
        if model.runtime_cache_bytes > 0.0 {
            let cache_key = if model.cache_key.is_empty() {
                model.name.as_str()
            } else {
                model.cache_key.as_str()
            };
            if seen_runtime_caches.insert(cache_key) {
                total += model.runtime_cache_bytes;
            }
        }
        let weights_key = if model.weights_key.is_empty() {
            model.name.as_str()
        } else {
            model.weights_key.as_str()
        };
        if seen_weights.insert(weights_key) {
            total += model.weights_bytes;
        }
        if model.runtime_bytes > 0.0 {
            let runtime_key = if model.runtime_id.is_empty() {
                model.name.as_str()
            } else {
                model.runtime_id.as_str()
            };
            if seen_runtimes.insert(runtime_key) {
                total += model.runtime_bytes;
            }
        }
    }
    total
}

#[derive(Clone)]
struct HubRepo {
    namespace: String,
    name: String,
    model_name: String,
    platform: String,
    tags: Vec<String>,
    version: String,
    versions: i64,
    downloads: i64,
    updated: String,
    hardware: Vec<String>,
}

/// One FlashHub catalog row opened in the detail dialog. The list response
/// omits size/version, so those fields arrive from the on-demand detail call.
#[derive(Clone)]
struct HubDetailState {
    repo: HubRepo,
    loading: bool,
    error: String,
    version: String,
    size: i64,
    files: i64,
    latest_version: String,
}

/// Detail request target for one catalog row: the match key (`namespace/name`,
/// the bundle repository) and the detail route path. FlashHub resolves the
/// path as the upstream model id (`publisher/model`) and uses `repo` to pin the
/// organization repository, so the two differ when several orgs publish one
/// model id.
fn hub_detail_target(repo: &HubRepo) -> (String, String) {
    let key = format!("{}/{}", repo.namespace, repo.name);
    let path = match repo.model_name.split_once('/') {
        Some((ns, name)) if !ns.is_empty() && !name.is_empty() => format!("{ns}/{name}"),
        _ => key.clone(),
    };
    (key, path)
}

/// Download request for one catalog row: the upstream model id (pinned to the
/// listed version when present) plus its bundle repository hint.
fn hub_preload_request(repo: &HubRepo) -> Option<(String, Option<String>)> {
    let base = repo.model_name.trim();
    if base.is_empty() {
        return None;
    }
    let version = repo.version.trim();
    let model = if !version.is_empty() && !base.contains(':') {
        format!("{base}:{version}")
    } else {
        base.to_string()
    };
    // The external identity is the model id; normal preload must not pin a
    // publisher repo. An explicit advanced caller can still send a repo hint.
    Some((model, None))
}

#[derive(Default, Serialize, Deserialize)]
struct Settings {
    dark: bool,
    #[serde(default)]
    wsl_ports: String,
    #[serde(default)]
    stop_wsl: bool,
    #[serde(default)]
    data_access: data_access::DataAccessSettings,
}

#[derive(Clone)]
struct ServeOption {
    name: String,
    flag: String,
    kind: String,
    default: String,
    value: String,
    help: String,
}

#[derive(Clone)]
struct OptionsDialog {
    reference: String,
    host: String,
    default_host: String,
    public_host: String,
    port: String,
    options: Vec<ServeOption>,
    loading: bool,
    saving: bool,
    error: String,
    restart_required: bool,

}

#[derive(Clone)]
struct WslConfig {
    memory: String,
    processors: String,
    swap: String,
    mirrored: bool,
    /// `autoMemoryReclaim=gradual` (on by default): WSL returns idle page
    /// cache to Windows instead of holding it for the whole session.
    auto_memory_reclaim: bool,
}

impl Default for WslConfig {
    fn default() -> Self {
        Self {
            memory: String::new(),
            processors: String::new(),
            swap: String::new(),
            mirrored: false,
            auto_memory_reclaim: true,
        }
    }
}

enum Event {
    System(Value),
    ServiceDown,
    Models(Value),
    Storage(Value),
    Mirror(Value),
    Settings(Value),
    DeviceInfo(Result<Value, String>),
    DeviceRefreshPreview(Result<bool, String>),
    DeviceRefresh {
        previous_id: String,
        result: Result<Value, String>,
    },
    SchedulerSaved(Result<Value, String>),
    LicenseLoaded(Result<String, String>),
    LicenseSaved {
        requested: String,
        result: Result<Value, String>,
    },
    Logs(Option<String>),
    LogLines(Vec<String>),
    LogsNote(String),
    CleanNote(String),
    StorageNote(String),
    OpBusy(String),
    OpDone(Result<String, String>),
    Autostart(bool),
    Status(String),
    /// Live line appended to the request-test log while the probe runs.
    ProbeUpdate { reference: String, line: String },
    /// Final response/error text for the request-test log.
    ProbeDone { reference: String, ok: bool, response: String },
    Job(JobEvent),
    Catalog { repos: Vec<HubRepo>, total: i64 },
    CatalogTags(Vec<(i64, String)>),
    HubError(String),
    /// Detail response for one catalog row, matched by `namespace/name`.
    HubDetail { key: String, result: Result<Value, String> },
    Apps(Vec<Value>, u64),
    AppsError(String, u64),
    AppCover(String, u64, Option<Vec<u8>>),
    AppDetail(Value),
    AppDetailError(String),
    /// Fresh local state for one app (None = not installed). Lets install/configure/uninstall
    /// update the UI immediately without waiting for the FlashHub manifest.
    AppLocal { key: String, state: Option<Value> },
    AppAction(String, Result<String, String>),
    AppJob { verb: String, reference: String, line: String, running: bool },
    AppJobId { reference: String, id: String },
    ModelJobId(String),
    ModelOptions { reference: String, result: Result<Value, String> },
    ModelOptionsSaved { reference: String, result: Result<Value, String> },
    WslApplied(Result<String, String>),
    DataAccessDone(Result<data_access::Applied, data_access::Failure>),
    AccessCapabilities(String),
    Health(bool),
}

struct JobEvent {
    phase: String,
    message: String,
    state: String,
    verb: String,
    reference: String,
    authoritative: bool,
}

enum Pending {
    StopService,
    DisableAutostart,
    Unload(String),
    Clean(Vec<String>),
    #[allow(dead_code)]
    ApplyWsl,
}

struct DialogState {
    title: String,
    message: String,
    action: Pending,
}

/// Confirmation for 重新同步. `refresh_hub` re-resolves the recorded model-id
/// form (versionless -> current default version, pinned -> same version);
/// `verify` forces a full re-download instead of reusing a ready cache.
struct ResyncDialog {
    model: ModelRow,
    /// (requested FlashHub model id, unused repo hint) when the row is published.
    hub: Option<(String, String)>,
    refresh_hub: bool,
    /// Force a full re-verify/re-download instead of reusing a ready cache.
    verify: bool,
}

/// State of one 请求测试, shown in a live modal log window.
#[derive(Clone)]
struct ProbeResult {
    reference: String,
    ok: Option<bool>,
    running: bool,
    started_at: Instant,
    log: String,
}

/// What the user picked in the install confirmation dialog.
enum AppInstallAction {
    /// Install the models only.
    Skip,
    /// Run the manifest shell command on this machine.
    RunScript(String),
    /// Download the installer behind a URL and run it.
    Installer { url: String, kind: InstallerKind },
}

/// Installer type behind an install URL.
#[derive(Clone, Copy, PartialEq, Eq)]
enum InstallerKind {
    Exe,
    Msi,
    Dmg,
    Pkg,
    AppImage,
    Deb,
    Rpm,
    /// A plain download page: opened in the browser, never fetched.
    Page,
}

/// Installer type behind an install URL, by extension (query ignored).
fn installer_kind(url: &str) -> InstallerKind {
    let path = url.split(['?', '#']).next().unwrap_or(url).to_ascii_lowercase();
    if path.ends_with(".exe") {
        InstallerKind::Exe
    } else if path.ends_with(".msi") {
        InstallerKind::Msi
    } else if path.ends_with(".dmg") {
        InstallerKind::Dmg
    } else if path.ends_with(".pkg") {
        InstallerKind::Pkg
    } else if path.ends_with(".appimage") {
        InstallerKind::AppImage
    } else if path.ends_with(".deb") {
        InstallerKind::Deb
    } else if path.ends_with(".rpm") {
        InstallerKind::Rpm
    } else {
        InstallerKind::Page
    }
}

/// File name for a downloaded installer (last path segment, sanitized).
fn installer_file_name(url: &str, kind: InstallerKind) -> String {
    let path = url.split(['?', '#']).next().unwrap_or(url);
    let name = path.rsplit('/').next().unwrap_or("");
    let cleaned: String = name
        .chars()
        .filter(|c| c.is_ascii_alphanumeric() || matches!(c, '.' | '-' | '_'))
        .collect();
    if cleaned.is_empty() || cleaned.starts_with('.') {
        match kind {
            InstallerKind::Msi => "installer.msi".to_string(),
            InstallerKind::Dmg => "installer.dmg".to_string(),
            InstallerKind::Pkg => "installer.pkg".to_string(),
            InstallerKind::AppImage => "installer.AppImage".to_string(),
            InstallerKind::Deb => "installer.deb".to_string(),
            InstallerKind::Rpm => "installer.rpm".to_string(),
            _ => "installer.exe".to_string(),
        }
    } else {
        cleaned
    }
}

/// True when this installer kind is supported by the current build.
fn installer_supported_here(kind: InstallerKind) -> bool {
    match kind {
        InstallerKind::Exe | InstallerKind::Msi => cfg!(windows),
        InstallerKind::Dmg | InstallerKind::Pkg => cfg!(target_os = "macos"),
        InstallerKind::AppImage | InstallerKind::Deb | InstallerKind::Rpm => {
            cfg!(target_os = "linux")
        }
        InstallerKind::Page => false,
    }
}

/// True when this kind is downloaded and executed (not just opened) on this
/// platform.
fn installer_is_runnable(kind: InstallerKind) -> bool {
    !matches!(kind, InstallerKind::Page) && installer_supported_here(kind)
}

/// One client-side setup script from the app manifest.
#[derive(Clone)]
struct AppSetupScript {
    key: String,
    url: String,
    sha256: String,
}

/// A pending start: the user confirms which setup scripts may run afterwards.
#[derive(Clone)]
struct AppSetupPrompt {
    name: String,
    version: String,
    display_name: String,
    scripts: Vec<(AppSetupScript, bool)>,
    /// Re-run the configuration of an application that is already running
    /// (does not change the model state, only re-applies the scripts).
    rerun: bool,
}

/// A pending application install: the user must confirm the install script.
#[derive(Clone)]
struct AppInstallPrompt {
    name: String,
    version: String,
    display_name: String,
    bundles: Vec<String>,
    command: Option<String>,
    force: bool,
}

/// A pending application uninstall.
#[derive(Clone)]
struct AppUninstallPrompt {
    name: String,
    version: String,
    display_name: String,
    purge_models: bool,
}

/// Progress of the install/prepare job for one application.
#[derive(Clone)]
struct AppJobState {
    job_id: String,
    verb: String,
    /// Current step: 安装应用 / 准备模型 / 配置应用 / 完成.
    phase: String,
    /// 0-100 when the daemon reports a percentage; None = indeterminate.
    percent: Option<f32>,
    running: bool,
    log: String,
    /// External model id from daemon state (`/api/v1/apps`), used for the
    /// banner. The internal bundle ref must never be shown.
    model: Option<String>,
}

/// A downloaded application cover, decoded into a UI texture.
enum AppCover {
    Loading,
    Ready(egui::TextureHandle),
    Failed,
}

/// State of the local device-info dialog (Settings → About → 设备信息).
#[derive(Clone, Default)]
struct DeviceInfoState {
    loading: bool,
    error: String,
    data: Option<Value>,
    refresh_checking: bool,
    confirm_refresh: bool,
    refresh_busy: bool,
    note: String,
}

/// State of the License dialog opened from Settings → About.
#[derive(Clone, Default)]
struct LicenseDialogState {
    loading: bool,
    saving: bool,
    error: String,
    license_code: String,
    input: String,
    note: Option<(String, bool)>,
}

pub struct App {
    rx: Receiver<Event>,
    tx: Sender<Event>,
    tab: Tab,
    model_tab: ModelTab,
    dark: bool,
    system: Option<Value>,
    models: Vec<ModelRow>,
    model_detail: Option<ModelRow>,
    use_model: Option<ModelRow>,
    hub_query: String,
    hub_tag: i64,
    hub_tags: Vec<(i64, String)>,
    hub_repos: Vec<HubRepo>,
    hub_total: i64,
    hub_busy: bool,
    hub_searched: bool,
    hub_error: String,
    hub_detail: Option<HubDetailState>,
    apps: Vec<Value>,
    apps_loading: bool,
    apps_loaded: bool,
    apps_error: String,
    apps_search: String,
    apps_domain: String,
    apps_domains: Vec<String>,
    /// Bumped for every list request; stale responses are dropped.
    apps_req: u64,
    /// List request id whose response should re-download every app cover.
    apps_force_req: u64,
    /// Bumped whenever a manual refresh clears covers; stale downloads are dropped.
    cover_epoch: u64,
    /// App key -> display name, so the install banner keeps the name even when
    /// the current filter excludes that app.
    app_names: HashMap<String, String>,
    apps_selected: Option<usize>,
    app_detail: Option<Value>,
    app_install: Option<AppInstallPrompt>,
    app_setup: Option<AppSetupPrompt>,
    app_uninstall: Option<AppUninstallPrompt>,
    /// Install/prepare progress per application ref (name:version).
    app_jobs: HashMap<String, AppJobState>,
    last_app_poll: Instant,
    last_apps_poll: Instant,
    /// Full install log shown in a dialog: (title, text).
    app_log_dialog: Option<(String, String)>,
    app_covers: HashMap<String, AppCover>,
    storage: Vec<(String, String)>,
    storage_total: f64,
    storage_sizes: HashMap<String, f64>,
    storage_note: String,
    mirror_enabled: Option<bool>,
    idle_stop_seconds: String,
    max_loaded: String,
    cache_dialog: bool,
    cache_selected: HashSet<String>,
    device_info: Option<DeviceInfoState>,
    license_dialog: Option<LicenseDialogState>,
    logs: String,
    logs_search: String,
    logs_busy: bool,
    logs_at: Option<Instant>,
    logs_since: Option<u64>,
    logs_ref: Option<String>,
    logs_note: String,
    autostart_known: Option<bool>,
    op_busy: Option<String>,
    op_note: Option<(String, bool, Instant)>,
    selected_models: HashSet<String>,
    known_models: HashSet<String>,
    models_note: String,
    load_ref: String,
    load_status: String,
    load_status_at: Option<Instant>,
    probe_dialog: Option<ProbeResult>,
    loading: bool,
    load_phase: String,
    load_message: String,
    load_pct: Option<f32>,
    job_ref: String,
    job_verb: String,
    model_job_id: String,
    dialog: Option<DialogState>,
    resync_dialog: Option<ResyncDialog>,
    /// Model id before a resync; compared with the resolved id to offer a
    /// cleanup of the superseded version.
    resync_from: Option<String>,
    options_dialog: Option<OptionsDialog>,
    wsl: WslConfig,
    wsl_ports: String,
    stop_wsl: bool,
    data_access: data_access::DataAccessSettings,
    data_access_busy: bool,
    data_access_note: Option<(String, bool, Instant)>,
    data_access_checks: HashMap<String, data_access::AccessCheck>,
    data_access_service_user: String,
    data_access_loaded: bool,
    data_access_preset: DataAccessPreset,
    wsl_pending: Option<WslConfig>,
    wsl_pending_ports: String,
    closing: bool,
    gpu_util: Vec<[f64; 2]>,
    gpu_mem: Vec<[f64; 2]>,
    cpu: Vec<[f64; 2]>,
    x: f64,
    health_at: Instant,
}

impl App {
    fn new(cc: &eframe::CreationContext<'_>) -> Self {
        install_fonts(&cc.egui_ctx);
        let settings = load_settings();
        let dark = settings.dark;
        let wsl_ports = settings.wsl_ports.clone();
        let stop_wsl = settings.stop_wsl;
        let mut data_access = settings.data_access.clone();
        // A fresh install (or an upgrade from a version without the decision)
        // starts from the requested default: the whole home, read-write. The
        // first-run dialog lets the user narrow it before anything is applied.
        // An upgrade that already has grants keeps them for review.
        let mut data_access_preset = DataAccessPreset::HomeReadWrite;
        if !data_access.asked {
            if data_access.applied.is_empty() {
                data_access.grants.clear();
                if let Some(grant) = home_grant(true) {
                    data_access.grants.push(grant);
                }
            } else {
                data_access.grants = data_access.applied.clone();
                data_access_preset = DataAccessPreset::Custom;
            }
        }
        apply_theme(&cc.egui_ctx, dark);

        let (tx, rx) = channel();
        start_ws(tx.clone(), cc.egui_ctx.clone());
        let wsl = load_wslconfig();

        Self {
            rx,
            tx,
            tab: Tab::Overview,
            model_tab: ModelTab::Local,
            dark,
            system: None,
            models: Vec::new(),
            model_detail: None,
            use_model: None,
            hub_query: String::new(),
            hub_tag: 0,
            hub_tags: Vec::new(),
            hub_repos: Vec::new(),
            hub_total: 0,
            hub_busy: false,
            hub_searched: false,
            hub_error: String::new(),
            hub_detail: None,
            apps: Vec::new(),
            apps_loading: false,
            apps_loaded: false,
            apps_error: String::new(),
            apps_search: String::new(),
            apps_domain: String::new(),
            apps_domains: Vec::new(),
            apps_req: 0,
            apps_force_req: 0,
            cover_epoch: 0,
            app_names: HashMap::new(),
            apps_selected: None,
            app_detail: None,
            app_install: None,
            app_setup: None,
            app_uninstall: None,
            app_jobs: HashMap::new(),
            last_app_poll: Instant::now(),
            last_apps_poll: Instant::now(),
            app_log_dialog: None,
            app_covers: HashMap::new(),
            storage: Vec::new(),
            storage_total: 0.0,
            storage_sizes: HashMap::new(),
            storage_note: String::new(),
            mirror_enabled: None,
            idle_stop_seconds: String::new(),
            max_loaded: String::new(),
            cache_dialog: false,
            cache_selected: HashSet::new(),
            device_info: None,
            license_dialog: None,
            logs: String::new(),
            logs_search: String::new(),
            logs_busy: false,
            logs_at: None,
            logs_since: None,
            logs_ref: None,
            logs_note: String::new(),
            autostart_known: None,
            op_busy: None,
            op_note: None,
            selected_models: HashSet::new(),
            known_models: HashSet::new(),
            models_note: String::new(),
            load_ref: String::new(),
            load_status: String::new(),
            load_status_at: None,
            probe_dialog: None,
            loading: false,
            load_phase: String::new(),
            load_message: String::new(),
            load_pct: None,
            job_ref: String::new(),
            job_verb: String::new(),
            model_job_id: String::new(),
            dialog: None,
            resync_dialog: None,
            resync_from: None,
            options_dialog: None,
            wsl,
            wsl_ports,
            stop_wsl,
            data_access,
            data_access_busy: false,
            data_access_note: None,
            data_access_checks: HashMap::new(),
            data_access_service_user: data_access::DEFAULT_SERVICE_USER.to_string(),
            data_access_loaded: false,
            data_access_preset,
            wsl_pending: None,
            wsl_pending_ports: String::new(),
            closing: false,
            gpu_util: Vec::new(),
            gpu_mem: Vec::new(),
            cpu: Vec::new(),
            x: 0.0,
            health_at: Instant::now(),
        }
    }

    fn drain_events(&mut self, ctx: &egui::Context) {
        while let Ok(ev) = self.rx.try_recv() {
            match ev {
                Event::System(v) => {
                    self.autostart_known = match v["autostart"].as_str() {
                        Some("enabled") => Some(true),
                        Some("disabled") => Some(false),
                        _ => self.autostart_known,
                    };
                    let t = v["uptime_seconds"].as_f64().unwrap_or(self.x + 1.0);
                    if t + 0.5 < self.x {
                        // Service restarted: uptime went backwards, start new charts.
                        self.gpu_util.clear();
                        self.gpu_mem.clear();
                        self.cpu.clear();
                    }
                    if self.gpu_util.is_empty() || t - self.x >= 0.5 {
                        self.x = t;
                        let gpu = &v["gpu"][0];
                        let util = gpu["utilization_gpu_pct"].as_f64().unwrap_or(0.0) as f32;
                        let total = gpu["memory_total_bytes"].as_f64().unwrap_or(0.0);
                        let used = gpu["memory_used_bytes"].as_f64().unwrap_or(0.0);
                        let mem = if total > 0.0 {
                            (used / total * 100.0) as f32
                        } else {
                            0.0
                        };
                        let cpu = v["cpu"]["usage_pct"].as_f64().unwrap_or(0.0) as f32;
                        push_point(&mut self.gpu_util, t, util);
                        push_point(&mut self.gpu_mem, t, mem);
                        push_point(&mut self.cpu, t, cpu);
                    }
                    self.system = Some(v);
                }
                Event::Models(v) => {
                    self.models = parse_models(&v, self.system.as_ref());
                    self.sync_model_selection();
                }
                Event::ServiceDown => {
                    self.system = None;
                    for model in &mut self.models {
                        model.loaded = false;
                        model.endpoint.clear();
                        model.pid = 0;
                        model.loaded_at.clear();
                    }
                    self.sync_model_selection();
                    if self.loading {
                        self.loading = false;
                        self.load_pct = None;
                        self.load_message.clear();
                        self.load_status = format!(
                            "无法连接 flashserver（{}）：可能未启动或端口被占用，查看「日志」",
                            api_base()
                        );
                        self.load_status_at = Some(Instant::now());
                    }
                }
                Event::Storage(v) => {
                    let (areas, total, sizes) = parse_storage(&v);
                    self.storage = areas;
                    self.storage_total = total;
                    self.storage_sizes = sizes;
                }
                Event::Mirror(v) => {
                    self.mirror_enabled = v["enabled"].as_bool();
                }
                Event::Settings(v) => {
                    self.idle_stop_seconds = parse_idle_stop(&v);
                    self.max_loaded = parse_max_loaded(&v);
                }
                Event::DeviceInfo(result) => {
                    if let Some(state) = self.device_info.as_mut() {
                        state.loading = false;
                        match result {
                            Ok(v) => {
                                state.error.clear();
                                state.data = Some(v);
                            }
                            Err(err) => state.error = err,
                        }
                    }
                }
                Event::DeviceRefreshPreview(result) => {
                    if let Some(state) = self.device_info.as_mut() {
                        state.refresh_checking = false;
                        match result {
                            Ok(true) => {
                                state.confirm_refresh = true;
                                state.error.clear();
                                state.note.clear();
                            }
                            Ok(false) => {
                                state.confirm_refresh = false;
                                state.error.clear();
                                state.note = "当前环境与设备 ID 一致，无需刷新。".into();
                            }
                            Err(err) => {
                                state.confirm_refresh = false;
                                state.error = err;
                            }
                        }
                    }
                }
                Event::DeviceRefresh {
                    previous_id,
                    result,
                } => {
                    if let Some(state) = self.device_info.as_mut() {
                        state.refresh_busy = false;
                        state.confirm_refresh = false;
                        match result {
                            Ok(v) => {
                                state.error.clear();
                                let changed = device_id_changed(&previous_id, &v);
                                state.data = Some(v);
                                if changed {
                                    state.note = "设备 ID 已刷新并重新上报；旧模型缓存位于旧设备缓存中，可重新加载/同步或清理。".into();
                                    spawn_models_refresh(self.tx.clone(), ctx.clone());
                                    spawn_system_refresh(self.tx.clone(), ctx.clone());
                                } else {
                                    state.note = "当前环境与设备 ID 一致，已跳过刷新。".into();
                                }
                            }
                            Err(err) => state.error = err,
                        }
                    }
                }
                Event::SchedulerSaved(result) => match result {
                    Ok(v) => {
                        self.idle_stop_seconds = parse_idle_stop(&v);
                        self.max_loaded = parse_max_loaded(&v);
                        self.op_note = Some(("调度设置已保存".into(), true, Instant::now()));
                    }
                    Err(err) => {
                        self.op_note = Some((format!("调度设置保存失败: {err}"), false, Instant::now()));
                    }
                },
                Event::LicenseLoaded(result) => {
                    if let Some(state) = self.license_dialog.as_mut() {
                        state.loading = false;
                        match result {
                            Ok(code) => {
                                state.error.clear();
                                state.license_code = code;
                            }
                            Err(err) => state.error = err,
                        }
                    }
                }
                Event::LicenseSaved { requested, result } => {
                    if let Some(state) = self.license_dialog.as_mut() {
                        state.saving = false;
                        match result {
                            Ok(_) => {
                                state.license_code = requested;
                                state.input.clear();
                                state.note = Some((
                                    if state.license_code.is_empty() {
                                        "License 已清除，已触发重新上报".into()
                                    } else {
                                        "License 已保存，已触发重新上报".into()
                                    },
                                    true,
                                ));
                            }
                            Err(err) => {
                                state.note = Some((format!("License 保存失败：{err}"), false));
                            }
                        }
                    }
                }
                Event::Logs(text) => {
                    match text {
                        Some(text) => self.logs = text,
                        None => {
                            if self.logs_ref.is_some() && self.logs.is_empty() {
                                self.logs_note = "模型日志尚不可用（模型可能未启动）".into();
                            }
                        }
                    }
                    self.logs_busy = false;
                    self.logs_at = Some(Instant::now());
                }
                Event::LogLines(lines) => {
                    if self.tab == Tab::Logs && self.logs_ref.is_none() {
                        for line in lines {
                            self.logs.push_str(&line);
                            self.logs.push('\n');
                        }
                        // Keep the view bounded like the initial 300-line load.
                        let all: Vec<&str> = self.logs.lines().collect();
                        if all.len() > 300 {
                            let keep = all.len() - 300;
                            self.logs = all[keep..].join("\n");
                            self.logs.push('\n');
                        }
                    }
                }
                Event::LogsNote(note) => self.logs_note = note,
                Event::CleanNote(note) => self.models_note = note,
                Event::StorageNote(note) => self.storage_note = note,
                Event::OpBusy(label) => {
                    self.op_busy = Some(label);
                    self.op_note = None;
                }
                Event::OpDone(result) => {
                    self.op_busy = None;
                    self.op_note = match result {
                        Ok(message) => Some((display_text(&message), true, Instant::now())),
                        Err(error) => Some((display_text(&error), false, Instant::now())),
                    };
                }
                Event::Autostart(enabled) => self.autostart_known = Some(enabled),
                Event::Status(text) => {
                    self.load_status = display_text(&text);
                    self.load_status_at = Some(Instant::now());
                }
                Event::ProbeUpdate { reference, line } => {
                    if let Some(probe) = self.probe_dialog.as_mut() {
                        if probe.reference == reference {
                            probe.log.push_str(&line);
                            probe.log.push('\n');
                        }
                    }
                }
                Event::ProbeDone {
                    reference,
                    ok,
                    response,
                } => {
                    if let Some(probe) = self.probe_dialog.as_mut() {
                        if probe.reference == reference {
                            probe.log.push_str(&response);
                            probe.ok = Some(ok);
                            probe.running = false;
                        }
                    }
                    self.load_status = if ok {
                        format!("请求完成：{reference}")
                    } else {
                        format!("请求失败：{reference}")
                    };
                    self.load_status_at = Some(Instant::now());
                }
                Event::Job(job) => self.apply_job(job),
                Event::ModelOptions { reference, result } => {
                    if let Some(dlg) = self.options_dialog.as_mut() {
                        if dlg.reference == reference {
                            match result {
                                Ok(v) => {
                                    dlg.loading = false;
                                    dlg.error.clear();
                                    dlg.host = v["host"].as_str().unwrap_or("").to_string();
                                    dlg.default_host =
                                        v["default_host"].as_str().unwrap_or("127.0.0.1").to_string();
                                    dlg.public_host =
                                        v["public_host"].as_str().unwrap_or("").to_string();
                                    let port = v["port"].as_i64().unwrap_or(0);
                                    dlg.port = if port > 0 { port.to_string() } else { "0".to_string() };
                                    dlg.restart_required =
                                        v["restart_required"].as_bool().unwrap_or(false);
                                    dlg.options = v["options"]
                                        .as_array()
                                        .map(|items| {
                                            items
                                                .iter()
                                                .map(|o| ServeOption {
                                                    name: o["name"].as_str().unwrap_or("").to_string(),
                                                    flag: o["flag"].as_str().unwrap_or("").to_string(),
                                                    kind: o["type"].as_str().unwrap_or("string").to_string(),
                                                    default: json_text(&o["default"]),
                                                    value: o["value"].as_str().unwrap_or("").to_string(),
                                                    help: o["help"].as_str().unwrap_or("").to_string(),
                                                })
                                                .collect()
                                        })
                                        .unwrap_or_default();
                                }
                                Err(err) => {
                                    dlg.loading = false;
                                    dlg.error = err;
                                }
                            }
                        }
                    }
                }
                Event::ModelOptionsSaved { reference, result } => {
                    let mut close = false;
                    let mut note: Option<(String, bool, Instant)> = None;
                    if let Some(dlg) = self.options_dialog.as_mut() {
                        if dlg.reference == reference {
                            dlg.saving = false;
                            match result {
                                Ok(v) => {
                                    let restart =
                                        v["restart_required"].as_bool().unwrap_or(false);
                                    note = Some((
                                        if restart {
                                            "启动参数已保存；模型正在运行，停止并重新启动后生效。".to_string()
                                        } else {
                                            "启动参数已保存，下次启动生效。".to_string()
                                        },
                                        true,
                                        Instant::now(),
                                    ));
                                    close = true;
                                }
                                Err(err) => dlg.error = err,
                            }
                        }
                    }
                    if close {
                        self.options_dialog = None;
                    }
                    if note.is_some() {
                        self.op_note = note;
                    }
                }
                Event::WslApplied(result) => {
                    self.op_busy = None;
                    self.wsl = load_wslconfig();
                    self.op_note = Some(match result {
                        Ok(message) => (message, true, Instant::now()),
                        Err(error) => (error, false, Instant::now()),
                    });
                }
                Event::DataAccessDone(result) => {
                    self.data_access_busy = false;
                    match result {
                        Ok(out) => {
                            let skipped = out.skipped;
                            self.data_access.applied = out.applied;
                            self.data_access.enabled = !self.data_access.applied.is_empty();
                            self.data_access_checks = out.checks.into_iter().collect();
                            if !out.service_user.trim().is_empty() {
                                self.data_access_service_user = out.service_user;
                            }
                            self.persist_settings();
                            let unreadable =
                                self.data_access_checks.values().filter(|c| !c.readable).count();
                            self.data_access_note = Some(if unreadable > 0 {
                                (
                                    format!("已应用，但 {unreadable} 个目录仍不可读；请检查路径后重试。"),
                                    false,
                                    Instant::now(),
                                )
                            } else if skipped > 0 {
                                (
                                    format!(
                                        "授权已应用；{skipped} 项无法修改（挂载点/其他所有者的文件），已跳过。"
                                    ),
                                    true,
                                    Instant::now(),
                                )
                            } else {
                                (
                                    "授权已应用：运行时可以访问所选目录。".to_string(),
                                    true,
                                    Instant::now(),
                                )
                            });
                        }
                        Err(failure) => {
                            // A failed revoke keeps `applied` for a retry; a
                            // failed grant keeps the desired list and stays
                            // editable.
                            if failure.revoke {
                                self.data_access.enabled = false;
                            } else {
                                self.data_access.enabled = !self.data_access.grants.is_empty();
                            }
                            self.persist_settings();
                            self.data_access_note = Some((
                                format!("授权失败: {}", failure.message),
                                false,
                                Instant::now(),
                            ));
                        }
                    }
                }
                Event::AccessCapabilities(name) => {
                    if !name.trim().is_empty() {
                        self.data_access_service_user = name;
                    }
                }
                Event::Health(up) => {
                    if !up {
                        if self.system.is_some() {
                            self.system = None;
                            for model in &mut self.models {
                                model.loaded = false;
                                model.endpoint.clear();
                                model.pid = 0;
                                model.loaded_at.clear();
                            }
                            self.sync_model_selection();
                        }
                        if self.loading {
                            self.loading = false;
                            self.load_pct = None;
                            self.load_message.clear();
                        }
                    } else if self.system.is_none() {
                        spawn_system_refresh(self.tx.clone(), ctx.clone());
                    }
                }
                Event::Catalog { repos, total } => {
                    self.hub_repos = repos;
                    self.hub_total = total;
                    self.hub_busy = false;
                    self.hub_error.clear();
                }
                Event::CatalogTags(tags) => {
                    self.hub_tags = tags;
                    self.hub_busy = false;
                }
                Event::HubError(err) => {
                    self.hub_error = err;
                    self.hub_busy = false;
                }
                Event::HubDetail { key, result } => {
                    let Some(detail) = self.hub_detail.as_mut() else {
                        continue;
                    };
                    if format!("{}/{}", detail.repo.namespace, detail.repo.name) != key {
                        continue;
                    }
                    detail.loading = false;
                    match result {
                        Ok(v) => {
                            let repo = &v["repo"];
                            detail.error.clear();
                            detail.version = repo["version"].as_str().unwrap_or("").to_string();
                            detail.latest_version =
                                repo["latest_version"].as_str().unwrap_or("").to_string();
                            detail.size = repo["size"].as_i64().unwrap_or(0);
                            detail.files = repo["file_count"].as_i64().unwrap_or(0);
                            if let Some(downloads) = repo["downloads"].as_i64() {
                                detail.repo.downloads = downloads;
                            }
                            if let Some(updated) = repo["updated_at"].as_str() {
                                if !updated.is_empty() {
                                    detail.repo.updated = short_date(updated);
                                }
                            }
                            if let Some(platform) = repo["platform"]["display_name"]
                                .as_str()
                                .filter(|s| !s.is_empty())
                                .or_else(|| repo["platform"]["name"].as_str())
                            {
                                detail.repo.platform = platform.to_string();
                            }
                            if let Some(hardware) = repo["gpu_models"].as_array() {
                                let names: Vec<String> = hardware
                                    .iter()
                                    .filter_map(|g| g["name"].as_str().map(str::to_string))
                                    .collect();
                                if !names.is_empty() {
                                    detail.repo.hardware = names;
                                }
                            }
                        }
                        Err(err) => detail.error = err,
                    }
                }
                Event::Apps(list, req) => {
                    // Drop responses from a superseded request (rapid chip
                    // switching), otherwise the list would not match the chip.
                    if req != self.apps_req {
                        continue;
                    }
                    let force_covers = self.apps_force_req == req;
                    if force_covers {
                        self.apps_force_req = 0;
                    }
                    // The unfiltered response defines the domain chips; a
                    // filtered request would otherwise shrink the list to one.
                    if self.apps_search.trim().is_empty() && self.apps_domain.is_empty() {
                        let domains = app_domains(&list);
                        if !domains.is_empty() {
                            self.apps_domains = domains;
                        }
                    }
                    for app in &list {
                        let key = app_list_key(app);
                        let name = app["display_name"]
                            .as_str()
                            .filter(|s| !s.is_empty())
                            .or_else(|| app["name"].as_str())
                            .unwrap_or("");
                        if !name.is_empty() {
                            self.app_names.insert(key, name.to_string());
                        }
                    }
                    let selected = self
                        .apps_selected
                        .and_then(|idx| self.apps.get(idx))
                        .map(app_list_key);
                    self.apps = list;
                    // Keep the selection on the same application; a filter that
                    // excludes it clears both the highlight and the detail pane.
                    match selected {
                        Some(key) => match self.apps.iter().position(|app| app_list_key(app) == key)
                        {
                            Some(idx) => self.apps_selected = Some(idx),
                            None => {
                                self.apps_selected = None;
                                self.app_detail = None;
                            }
                        },
                        None => {}
                    }
                    self.apps_loading = false;
                    self.apps_loaded = true;
                    self.apps_error.clear();
                    self.load_app_covers(ctx, force_covers);
                }
                Event::AppsError(err, req) => {
                    if req != self.apps_req {
                        continue;
                    }
                    self.apps_loading = false;
                    if self.apps_force_req == req {
                        self.apps_force_req = 0;
                    }
                    self.apps_error = err;
                }
                Event::AppDetailError(err) => {
                    self.apps_error = err;
                }
                Event::AppCover(url, epoch, bytes) => {
                    if epoch != self.cover_epoch {
                        continue;
                    }
                    let cover = match bytes.as_deref().map(|b| decode_cover(ctx, &url, b)) {
                        Some(Some(tex)) => AppCover::Ready(tex),
                        _ => {
                            eprintln!("flashcli-desktop: failed decoding cover {url}");
                            AppCover::Failed
                        }
                    };
                    self.app_covers.insert(url, cover);
                }
                Event::AppDetail(detail) => {
                    // The detail response carries the local state. Only probe
                    // /status for an installed app (live health/repair of an
                    // interrupted transition); an uninstalled app answers 404
                    // by contract and would only add log noise.
                    let installed = detail
                        .get("local")
                        .map(|local| !local.is_null())
                        .unwrap_or(false);
                    self.app_detail = Some(detail);
                    if installed {
                        self.refresh_app_state(ctx);
                    }
                }
                Event::AppLocal { key, state } => {
                    self.apply_app_local(&key, state);
                }
                Event::AppJob { verb, reference, line, running } => {
                    self.apply_app_job(&verb, &reference, &line, running);
                }
                Event::AppJobId { reference, id } => {
                    if let Some(job) = self.app_jobs.get_mut(&reference) {
                        job.job_id = id;
                    }
                }
                Event::ModelJobId(id) => {
                    self.model_job_id = id;
                }
                Event::AppAction(what, result) => match result {
                    Ok(msg) => {
                        self.op_note = Some((format!("{what}: {msg}"), true, Instant::now()));
                        self.refresh_app_state(ctx);
                        self.refresh_apps_after_action(ctx);
                    }
                    Err(err) => {
                        self.op_note = Some((format!("{what} 失败: {err}"), false, Instant::now()));
                        self.refresh_app_state(ctx);
                        self.refresh_apps_after_action(ctx);
                    }
                },
            }
        }
    }

    fn spawn_job_ui(
        &mut self,
        ctx: &egui::Context,
        ref_str: String,
        force: bool,
        verb: &'static str,
        repo: Option<String>,
        refresh: bool,
    ) {
        self.job_ref = ref_str.clone();
        self.job_verb = verb.to_string();
        self.loading = true;
        self.load_status.clear();
        self.load_status_at = None;
        self.load_message.clear();
        self.load_pct = None;
        self.model_job_id.clear();
        spawn_job(
            self.tx.clone(),
            ctx.clone(),
            ref_str,
            force,
            verb,
            repo,
            refresh,
        );
    }

    fn apply_job(&mut self, job: JobEvent) {
        let same_ref = !job.reference.is_empty() && self.job_ref == job.reference;
        if !job.reference.is_empty() {
            self.job_ref = job.reference.clone();
        }
        if !job.verb.is_empty() {
            // HTTP job polling (authoritative) and WebSocket updates arrive
            // together. Keep the local verb (加载 vs 下载/启动) and only use
            // the WS default when no local job has set one.
            if job.authoritative
                || self.job_verb.is_empty()
                || !same_ref
                || (!self.loading && job.state == "running")
            {
                self.job_verb = job.verb.clone();
            }
        }
        if !job.message.is_empty() {
            self.load_pct = parse_pct(&job.message);
            self.load_message = job.message.clone();
        }
        if !job.phase.is_empty() {
            self.load_phase = translate_phase(&job.phase).to_string();
        }
        match job.state.as_str() {
            "running" => {
                self.loading = true;
                self.load_status.clear();
                self.load_status_at = None;
            }
            "done" => {
                self.loading = false;
                self.model_job_id.clear();
                self.load_pct = Some(100.0);
                self.load_message.clear();
                self.load_status = format!("{}完成", job.verb);
                self.load_status_at = Some(Instant::now());
                if job.verb == RESYNC_VERB {
                    if let Some(old) = self.resync_from.take() {
                        let new = job.reference.trim();
                        if !new.is_empty()
                            && new != old
                            && model_id_version(new) != model_id_version(&old)
                        {
                            self.dialog = Some(DialogState {
                                title: "清理旧版本".into(),
                                message: format!(
                                    "已同步到 {new}。旧版本 {old} 仍占用磁盘，是否清理？"
                                ),
                                action: Pending::Clean(vec![old]),
                            });
                        }
                    }
                }
            }
            "failed" => {
                if job.verb == RESYNC_VERB {
                    self.resync_from = None;
                }
                self.loading = false;
                self.model_job_id.clear();
                // The banner shows one concise line; the full error (including
                // mirror attempts) is in the 日志 tab.
                let (summary, truncated) = error_summary(&job.message);
                self.load_status = if truncated {
                    format!("{}失败：{}（详见日志）", job.verb, summary)
                } else {
                    format!("{}失败：{}", job.verb, summary)
                };
                self.load_status_at = Some(Instant::now());
            }
            "canceled" => {
                if job.verb == RESYNC_VERB {
                    self.resync_from = None;
                }
                self.loading = false;
                self.model_job_id.clear();
                self.load_pct = None;
                self.load_message.clear();
                self.load_status = format!("{}已取消", job.verb);
                self.load_status_at = Some(Instant::now());
            }
            _ => {}
        }
    }

    /// Fetch covers for newly listed apps or previously failed URLs. Ready
    /// textures and in-flight downloads are reused; failures retry on refresh.
    /// A manual full refresh clears every cached cover and re-downloads all.
    fn load_app_covers(&mut self, ctx: &egui::Context, force: bool) {
        if force {
            self.app_covers.clear();
            self.cover_epoch = self.cover_epoch.wrapping_add(1);
        }
        let wanted = cover_urls_to_fetch(&self.apps, &self.app_covers, force);
        for url in wanted {
            self.app_covers.insert(url.clone(), AppCover::Loading);
            spawn_app_cover(self.tx.clone(), ctx.clone(), self.cover_epoch, url);
        }
    }

    /// Track install/prepare progress for one application.
    fn apply_app_job(&mut self, verb: &str, reference: &str, line: &str, running: bool) {
        let model = self.app_job_model_for_key(reference);
        let job = self
            .app_jobs
            .entry(reference.to_string())
            .or_insert_with(|| AppJobState {
                job_id: String::new(),
                verb: verb.to_string(),
                phase: default_app_job_phase(verb),
                percent: None,
                running: true,
                log: String::new(),
                model: model.clone(),
            });
        if job.model.is_none() {
            job.model = model;
        }
        apply_job_event(job, verb, line, running);
    }

    /// External model id for an app job, read from daemon state (the selected
    /// app detail or the list row). Older daemons are covered by the log
    /// fallback in `app_job_subitem`.
    fn app_job_model_for_key(&self, key: &str) -> Option<String> {
        if let Some(detail) = &self.app_detail {
            let (name, version) = app_identity(detail);
            if app_reference(&name, &version) == key {
                return app_model_ref(detail);
            }
        }
        self.apps
            .iter()
            .find(|app| app_list_key(app) == key)
            .and_then(app_list_model)
    }

    /// Merge a fresh local state into the detail pane and the list row.
    fn apply_app_local(&mut self, key: &str, state: Option<Value>) {
        if let Some(detail) = self.app_detail.as_mut() {
            let (name, version) = app_identity(detail);
            if app_reference(&name, &version) == key {
                merge_detail_local(detail, state.clone());
            }
        }
        if let Some(app) = self.apps.iter_mut().find(|app| app_list_key(app) == key) {
            let st = state
                .as_ref()
                .and_then(|s| s["state"].as_str())
                .unwrap_or("");
            merge_list_state(app, state.is_some(), st);
        }
    }

    /// Fetch only the local state of the selected app (no FlashHub round trip).
    fn refresh_app_state(&self, ctx: &egui::Context) {
        if let Some(detail) = self.app_detail.clone() {
            let (name, version) = app_identity(&detail);
            if !name.is_empty() {
                spawn_app_state(self.tx.clone(), ctx.clone(), name, version);
            }
        }
    }

    /// The daemon restores previously running apps on startup without a desktop
    /// job. Keep polling the selected app's status and serve log while it is
    /// transitional, and refresh stale list states occasionally.
    fn poll_transitional_app(&mut self, ctx: &egui::Context) {
        let detail = self.app_detail.clone();
        let detail_state = detail
            .as_ref()
            .and_then(|d| d["local"]["state"].as_str())
            .unwrap_or("");
        let selected_transitional = matches!(
            detail_state,
            "preparing" | "installing" | "configuring"
        );
        let list_transitional = self.apps.iter().any(|app| {
            matches!(
                app["state"].as_str(),
                Some("preparing" | "installing" | "configuring")
            )
        });
        let has_running_job = self.app_jobs.values().any(|job| job.running);
        if !selected_transitional && !list_transitional && !has_running_job {
            return;
        }
        // A desktop job already reports install/prepare progress over its own
        // /api/v1/jobs polling. Probing /status while that job runs only asks
        // for an app the daemon has not installed yet (404 noise during the
        // client-side installer phase). Status polling is for transitions with
        // no desktop job, such as a daemon restore after a restart.
        if selected_transitional
            && !has_running_job
            && self.last_app_poll.elapsed() >= Duration::from_millis(900)
        {
            self.last_app_poll = Instant::now();
            self.refresh_app_state(ctx);
        }
        if list_transitional && self.last_apps_poll.elapsed() >= Duration::from_secs(5) {
            self.last_apps_poll = Instant::now();
            self.reload_apps(ctx);
        }
        ctx.request_repaint_after(Duration::from_millis(400));
    }

    /// One-line status for a daemon-side restore/start (no desktop job).
    fn transitional_banner(&self) -> Option<String> {
        if let Some(detail) = &self.app_detail {
            let state = detail["local"]["state"].as_str().unwrap_or("");
            if let Some(verb) = transitional_verb(state) {
                let display = detail["manifest"]["display_name"]
                    .as_str()
                    .filter(|s| !s.is_empty())
                    .or_else(|| detail["manifest"]["name"].as_str())
                    .unwrap_or("应用");
                return Some(format!("正在{verb} {display} 应用"));
            }
        }
        let app = self.apps.iter().find(|app| {
            transitional_verb(app["state"].as_str().unwrap_or("")).is_some()
        })?;
        let verb = transitional_verb(app["state"].as_str().unwrap_or(""))?;
        let display = app["display_name"]
            .as_str()
            .filter(|s| !s.is_empty())
            .or_else(|| app["name"].as_str())
            .unwrap_or("应用");
        let model = app_list_model(app).unwrap_or_else(|| "模型".to_string());
        Some(format!(
            "正在{verb} {display} 应用 · 模型 {model} {verb}中"
        ))
    }

    /// Reload the app list and the selected app after an action finished.
    fn refresh_apps_after_action(&mut self, ctx: &egui::Context) {
        self.reload_apps(ctx);
        if let Some(detail) = self.app_detail.clone() {
            let (name, version) = app_identity(&detail);
            if !name.is_empty() {
                spawn_app_detail(self.tx.clone(), ctx.clone(), name, version);
            }
        }
    }

    /// Request the app list for the current search + domain and remember the
    /// request id so an older response cannot overwrite it.
    fn reload_apps(&mut self, ctx: &egui::Context) {
        self.reload_apps_with(ctx, false);
    }

    /// Manual refresh: reload list/detail and force every cover to re-download.
    fn reload_apps_fresh(&mut self, ctx: &egui::Context) {
        self.reload_apps_with(ctx, true);
    }

    fn reload_apps_with(&mut self, ctx: &egui::Context, force_covers: bool) {
        self.apps_req = self.apps_req.wrapping_add(1);
        self.apps_loading = true;
        if force_covers {
            self.apps_force_req = self.apps_req;
        } else {
            self.apps_force_req = 0;
        }
        spawn_apps(
            self.tx.clone(),
            ctx.clone(),
            self.apps_search.clone(),
            self.apps_domain.clone(),
            self.apps_req,
        );
    }

    fn sync_model_selection(&mut self) {
        let cleanable: HashSet<String> = self
            .models
            .iter()
            .filter(|m| !m.loaded)
            .map(|m| m.name.clone())
            .collect();
        self.selected_models.retain(|r| cleanable.contains(r));
        for name in &cleanable {
            if !self.known_models.contains(name) {
                self.selected_models.insert(name.clone());
            }
        }
        self.known_models = self.models.iter().map(|m| m.name.clone()).collect();
    }

    fn autostart_state(&self) -> Option<bool> {
        self.system
            .as_ref()
            .and_then(|s| match s["autostart"].as_str() {
                Some("enabled") => Some(true),
                Some("disabled") => Some(false),
                _ => None,
            })
            .or(self.autostart_known)
    }

    fn overview(&mut self, ui: &mut egui::Ui) {
        egui::ScrollArea::vertical()
            .auto_shrink([false, false])
            .show(ui, |ui| {
                ui.label(egui::RichText::new("算力资源").small().strong().weak());
                ui.add_space(8.0);
                ui.columns(2, |columns| {
                    self.gpu_card(&mut columns[0]);
                    self.cpu_card(&mut columns[1]);
                });
                ui.add_space(12.0);
                ui.columns(2, |columns| {
                    self.service_panel(&mut columns[0]);
                    self.storage_panel(&mut columns[1]);
                });
            });
    }

    fn gpu_card(&self, ui: &mut egui::Ui) {
        panel(ui, "显卡", |ui| {
            let Some(sys) = &self.system else {
                ui.label("等待数据…");
                return;
            };
            let gpu = &sys["gpu"][0];
            if gpu.is_null() {
                ui.label(egui::RichText::new("GPU 不可用").strong().color(red(ui)));
                ui.label(sys["gpu_error"].as_str().unwrap_or("GPU 探测不可用"));
                return;
            }
            ui.label(
                egui::RichText::new(gpu["name"].as_str().unwrap_or("GPU"))
                    .strong()
                    .size(15.0),
            );
            let mut meta = Vec::new();
            if let Some(t) = gpu["temperature_c"].as_i64() {
                meta.push(format!("{t}°C"));
            }
            if let (Some(cg), Some(cm)) = (
                gpu["clock_graphics_mhz"].as_i64(),
                gpu["clock_memory_mhz"].as_i64(),
            ) {
                meta.push(format!("{cg}/{cm} MHz"));
            }
            if let Some(limit) = gpu["power_limit_w"].as_f64() {
                match gpu["power_draw_w"].as_f64() {
                    Some(draw) => meta.push(format!("{draw:.0}/{limit:.0} W")),
                    None => meta.push(format!("≤{limit:.0} W")),
                }
            }
            if let Some(fan) = gpu["fan_speed_pct"].as_i64() {
                meta.push(format!("风扇 {fan}%"));
            }
            egui::Grid::new("gpu_env")
                .num_columns(2)
                .spacing([14.0, 4.0])
                .show(ui, |ui| {
                    let driver = gpu["driver_version"].as_str().unwrap_or("—");
                    let vendor = sys["vendor"].as_str().unwrap_or("nvidia");
                    if vendor == "amd" {
                        let rocm = sys["runtime_tag"].as_str().unwrap_or("—");
                        kv(ui, "驱动 / ROCm", &format!("{driver} · ROCm {rocm}"));
                    } else {
                        let cuda = sys["cuda_version"].as_str().unwrap_or("—");
                        kv(ui, "驱动 / CUDA", &format!("{driver} · CUDA {cuda}"));
                    }
                    let mem_total = gpu["memory_total_bytes"].as_f64().unwrap_or(0.0);
                    let mem_used = gpu["memory_used_bytes"].as_f64().unwrap_or(0.0);
                    let vram = if mem_total > 0.0 {
                        format!(
                            "{} / {} ({:.0}%)",
                            fmt_bytes(mem_used),
                            fmt_bytes(mem_total),
                            mem_used / mem_total * 100.0
                        )
                    } else {
                        "—".to_string()
                    };
                    let unified = gpu["unified_memory"].as_bool().unwrap_or(false);
                    kv(ui, if unified { "统一内存" } else { "显存" }, &vram);
                    let accel = gpu["accel"].as_str().or_else(|| sys["accel"].as_str()).unwrap_or("");
                    let sm = sys["sm"].as_str().unwrap_or("");
                    let cap = gpu["compute_cap"].as_str().unwrap_or("");
                    let sm_text = if !accel.is_empty() {
                        accel.to_string()
                    } else if sm.is_empty() {
                        "—".to_string()
                    } else if cap.is_empty() {
                        format!("sm{sm}")
                    } else {
                        format!("sm{sm} ({cap})")
                    };
                    kv(ui, "计算能力", &sm_text);
                    kv(ui, "torch", sys["torch_index"].as_str().unwrap_or("—"));
                    kv(ui, "状态", &meta.join(" · "));
                });
            ui.add_space(2.0);
            ui.horizontal(|ui| {
                legend(ui, egui::Color32::from_rgb(55, 148, 255), "利用率");
                legend(ui, egui::Color32::from_rgb(78, 201, 176), "显存");
            });
            plot(
                ui,
                "gpu_plot",
                168.0,
                &[
                    (
                        "利用率",
                        &self.gpu_util,
                        egui::Color32::from_rgb(55, 148, 255),
                    ),
                    ("显存", &self.gpu_mem, egui::Color32::from_rgb(78, 201, 176)),
                ],
            );
        });
    }

    fn cpu_card(&self, ui: &mut egui::Ui) {
        panel(ui, "处理器", |ui| {
            let Some(sys) = &self.system else {
                ui.label("等待数据…");
                return;
            };
            let cpu = &sys["cpu"];
            ui.label(
                egui::RichText::new(cpu["model"].as_str().unwrap_or("CPU"))
                    .strong()
                    .size(15.0),
            );
            egui::Grid::new("cpu_info")
                .num_columns(2)
                .spacing([14.0, 4.0])
                .show(ui, |ui| {
                    kv(
                        ui,
                        "核心/线程",
                        &format!(
                            "{}C / {}T",
                            cpu["cores"].as_i64().unwrap_or(0),
                            cpu["threads"].as_i64().unwrap_or(0)
                        ),
                    );
                    kv(
                        ui,
                        "当前频率",
                        &format!("{:.0} MHz", cpu["mhz"].as_f64().unwrap_or(0.0)),
                    );
                    kv(
                        ui,
                        "负载 1/5/15m",
                        &format!(
                            "{:.2} / {:.2} / {:.2}",
                            cpu["load1"].as_f64().unwrap_or(0.0),
                            cpu["load5"].as_f64().unwrap_or(0.0),
                            cpu["load15"].as_f64().unwrap_or(0.0)
                        ),
                    );
                    let mem_total = cpu["mem_total_bytes"].as_f64().unwrap_or(0.0);
                    let mem_used = cpu["mem_used_bytes"].as_f64().unwrap_or(0.0);
                    kv(
                        ui,
                        "内存",
                        &format!("{} / {}", fmt_bytes(mem_used), fmt_bytes(mem_total)),
                    );
                    let wsl = if sys["wsl"].as_bool().unwrap_or(false) {
                        " · WSL2"
                    } else {
                        ""
                    };
                    kv(
                        ui,
                        "系统",
                        &format!(
                            "{} / {}{}",
                            sys["os"].as_str().unwrap_or("—"),
                            sys["arch"].as_str().unwrap_or("—"),
                            wsl
                        ),
                    );
                });
            ui.add_space(2.0);
            ui.horizontal(|ui| {
                legend(ui, egui::Color32::from_rgb(215, 186, 125), "利用率");
            });
            plot(
                ui,
                "cpu_plot",
                168.0,
                &[("利用率", &self.cpu, egui::Color32::from_rgb(215, 186, 125))],
            );
        });
    }

    fn service_panel(&self, ui: &mut egui::Ui) {
        panel(ui, "服务状态", |ui| {
            let Some(sys) = &self.system else {
                ui.label("服务未运行");
                return;
            };
            let loaded = format!(
                "{} / {}",
                sys["loaded_count"].as_i64().unwrap_or(0),
                match sys["max_loaded"].as_i64().unwrap_or(0) {
                    0 => "不限".to_string(),
                    n => n.to_string(),
                }
            );
            egui::Grid::new("service_rows")
                .num_columns(6)
                .spacing([12.0, 6.0])
                .show(ui, |ui| {
                    pair(
                        ui,
                        "运行时长",
                        &fmt_uptime(sys["uptime_seconds"].as_f64().unwrap_or(0.0)),
                    );
                    pair(ui, "开机启动", autostart_text(self.autostart_state()));
                    let port = api_addr().rsplit(':').next().unwrap_or("8790");
                    pair(ui, "监听", port);
                    ui.end_row();
                    pair(
                        ui,
                        "认证",
                        if sys["auth"].as_bool().unwrap_or(false) {
                            "已开启"
                        } else {
                            "未开启"
                        },
                    );
                    pair(ui, "已启动", &loaded);
                    pair(ui, "版本", env!("CARGO_PKG_VERSION"));
                    ui.end_row();
                });
        });
    }

    fn storage_panel(&self, ui: &mut egui::Ui) {
        let title = format!("磁盘占用 · 总 {}", fmt_bytes(self.storage_total));
        panel(ui, &title, |ui| {
            if self.storage.is_empty() {
                ui.label("—");
                return;
            }
            egui::Grid::new("storage_rows")
                .num_columns(6)
                .spacing([12.0, 6.0])
                .show(ui, |ui| {
                    for (index, (name, size)) in self.storage.iter().enumerate() {
                        pair(ui, name, size);
                        if (index + 1) % 3 == 0 {
                            ui.end_row();
                        }
                    }
                });
        });
    }

    fn models_page(&mut self, ui: &mut egui::Ui) {
        ui.horizontal(|ui| {
            if ui
                .selectable_label(self.model_tab == ModelTab::Local, "本地模型")
                .clicked()
            {
                self.model_tab = ModelTab::Local;
            }
            if ui
                .selectable_label(self.model_tab == ModelTab::Hub, "FlashHub")
                .clicked()
            {
                self.model_tab = ModelTab::Hub;
                if self.hub_tags.is_empty() && !self.hub_busy {
                    self.hub_busy = true;
                    spawn_catalog_tags(self.tx.clone(), ui.ctx().clone());
                }
            }
            ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                if self.hub_busy {
                    busy_spinner(ui, 14.0);
                }
            });
        });
        ui.add_space(6.0);
        let page_width = ui.available_width();
        self.load_progress(ui);
        ui.set_max_width(page_width);
        match self.model_tab {
            ModelTab::Local => self.local_models(ui),
            ModelTab::Hub => self.hub_models(ui),
        }
        self.show_model_detail(ui.ctx());
        self.show_hub_detail(ui.ctx());
        self.show_resync_dialog(ui.ctx());
    }

    fn load_progress(&mut self, ui: &mut egui::Ui) {
        let stale = self
            .load_status_at
            .map(|at| at.elapsed() > Duration::from_secs(4))
            .unwrap_or(false);
        let failed = self.load_status.contains("失败");
        let error_stale = self
            .load_status_at
            .map(|at| at.elapsed() > Duration::from_secs(30))
            .unwrap_or(false);
        let expired = stale && (!failed || error_stale);
        if !self.loading && (self.load_status.is_empty() || expired) {
            return;
        }
        if !self.loading && !expired {
            ui.ctx().request_repaint_after(Duration::from_millis(1000));
        }
        let status = self.load_status.clone();
        let mut dismiss = false;
        let mut cancel = false;
        ui.add_space(6.0);
        card_frame(ui).show(ui, |ui| {
            let width = ui.available_width();
            ui.set_max_width(width);
            ui.set_width(width);
            ui.horizontal_wrapped(|ui| {
                if self.loading {
                    busy_spinner(ui, 14.0);
                    if !self.job_verb.is_empty() {
                        ui.label(egui::RichText::new(&self.job_verb).strong());
                    }
                    if !self.job_ref.is_empty() {
                        ui.add(
                            egui::Label::new(
                                egui::RichText::new(&self.job_ref)
                                    .monospace()
                                    .weak()
                                    .small(),
                            )
                            .wrap(),
                        );
                    }
                    if !self.model_job_id.is_empty() && ui.small_button("取消").clicked() {
                        cancel = true;
                    }
                } else {
                    let color = if failed {
                        red(ui)
                    } else {
                        green(ui)
                    };
                    ui.add(egui::Label::new(egui::RichText::new(&status).color(color)).wrap());
                    if !self.job_ref.is_empty() {
                        ui.add(
                            egui::Label::new(
                                egui::RichText::new(&self.job_ref)
                                    .monospace()
                                    .weak()
                                    .small(),
                            )
                            .wrap(),
                        );
                    }
                    ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                        if ui.small_button("关闭提示").clicked() {
                            dismiss = true;
                        }
                    });
                }
            });
            if self.loading {
                ui.add_space(2.0);
                ui.horizontal_wrapped(|ui| {
                    ui.label(
                        egui::RichText::new(&self.load_phase)
                            .strong()
                            .color(accent(ui)),
                    );
                    if !self.load_message.is_empty() {
                        ui.add(
                            egui::Label::new(
                                egui::RichText::new(&self.load_message).weak().small(),
                            )
                            .wrap(),
                        );
                    }
                });
                ui.add_space(4.0);
                ui.horizontal(|ui| {
                    let bar = match self.load_pct {
                        Some(pct) => egui::ProgressBar::new((pct / 100.0).clamp(0.0, 1.0))
                            .desired_width(progress_width(ui))
                            .desired_height(8.0)
                            .corner_radius(egui::CornerRadius::same(3))
                            .fill(accent(ui)),
                        None => egui::ProgressBar::new(0.0)
                            .desired_width(progress_width(ui))
                            .desired_height(8.0)
                            .corner_radius(egui::CornerRadius::same(3))
                            .fill(accent(ui))
                            .animate(true),
                    };
                    ui.add(bar);
                    if let Some(pct) = self.load_pct {
                        ui.label(egui::RichText::new(format!("{pct:.0}%")).small().strong());
                    }
                });
            }
        });
        if dismiss {
            self.load_status.clear();
            self.load_status_at = None;
        }
        if cancel {
            cancel_job(&self.model_job_id);
        }
    }


    fn apps_page(&mut self, ui: &mut egui::Ui) {
        if !self.apps_loaded && !self.apps_loading {
            self.reload_apps(ui.ctx());
        }
        ui.spacing_mut().interact_size.y = 26.0;
        ui.horizontal(|ui| {
            ui.add_sized(
                [240.0, 26.0],
                egui::TextEdit::singleline(&mut self.apps_search)
                    .hint_text("搜索应用")
                    .vertical_align(egui::Align::Center)
                    .margin(egui::Margin::symmetric(8, 3)),
            );
            if compact_button(ui, "搜索").clicked() {
                self.reload_apps(ui.ctx());
            }
            if compact_button(ui, "刷新")
                .on_hover_text("强制刷新应用列表、当前详情和全部封面（不使用本地缓存）")
                .clicked()
            {
                self.reload_apps_fresh(ui.ctx());
                if let Some(detail) = self.app_detail.clone() {
                    let (name, version) = app_identity(&detail);
                    if !name.is_empty() {
                        spawn_app_detail(self.tx.clone(), ui.ctx().clone(), name, version);
                    }
                }
            }
            if self.apps_loading {
                busy_spinner(ui, 14.0);
            }
        });
        ui.add_space(4.0);
        ui.horizontal_wrapped(|ui| {
            if ui
                .selectable_label(self.apps_domain.is_empty(), "全部")
                .clicked()
            {
                self.apps_domain.clear();
                self.reload_apps(ui.ctx());
            }
            let domains = self.apps_domains.clone();
            for domain in domains {
                if ui
                    .selectable_label(self.apps_domain == domain, &domain)
                    .clicked()
                {
                    self.apps_domain = domain.clone();
                    self.reload_apps(ui.ctx());
                }
            }
        });
        if let Some((key, job)) = self
            .app_jobs
            .iter()
            .find(|(_, job)| job.running)
            .map(|(key, job)| (key.clone(), job.clone()))
        {            // Prefer the cached display name: the current filter may not list
            // the installing app.
            let label = self
                .app_names
                .get(&key)
                .cloned()
                .or_else(|| {
                    self.apps
                        .iter()
                        .find(|app| app_list_key(app) == key)
                        .map(|app| {
                            app["display_name"]
                                .as_str()
                                .filter(|s| !s.is_empty())
                                .or_else(|| app["name"].as_str())
                                .unwrap_or(key.as_str())
                                .to_string()
                        })
                })
                .unwrap_or_else(|| key.clone());
            let pct = job
                .percent
                .map(|p| format!(" {p:.0}%"))
                .unwrap_or_default();
            ui.add_space(4.0);
            ui.horizontal(|ui| {
                busy_spinner(ui, 13.0);
                ui.label(
                    egui::RichText::new(app_job_status_text(&job, &label, &pct))
                        .small()
                        .strong()
                        .color(accent(ui)),
                );
            });
        } else if let Some(text) = self.transitional_banner() {
            ui.add_space(4.0);
            ui.horizontal(|ui| {
                busy_spinner(ui, 13.0);
                ui.label(
                    egui::RichText::new(text)
                        .small()
                        .strong()
                        .color(accent(ui)),
                );
            });
        }
        if !self.apps_error.is_empty() {
            ui.add_space(4.0);
            ui.colored_label(egui::Color32::from_rgb(200, 90, 80), &self.apps_error);
        }
        ui.add_space(6.0);

        let height = ui.available_height();
        let detail_width = (ui.available_width() * 0.34).clamp(320.0, 560.0);
        let grid_width = (ui.available_width() - detail_width - 16.0).max(160.0);
        let mut clicked: Option<usize> = None;
        let cards: Vec<(Value, bool, Option<egui::TextureHandle>, Option<AppJobState>)> = self
            .apps
            .iter()
            .enumerate()
            .map(|(idx, app)| {
                let cover = app_cover_url(app).and_then(|url| match self.app_covers.get(&url) {
                    Some(AppCover::Ready(tex)) => Some(tex.clone()),
                    _ => None,
                });
                let key = app_list_key(app);
                let job = self.app_jobs.get(&key).cloned();
                (app.clone(), self.apps_selected == Some(idx), cover, job)
            })
            .collect();

        ui.horizontal_top(|ui| {
            ui.vertical(|ui| {
                ui.set_width(grid_width);
                ui.set_min_width(grid_width);
                ui.set_max_width(grid_width);
                egui::ScrollArea::vertical()
                    .id_salt("apps-grid")
                    .max_height(height)
                    .max_width(grid_width)
                    .auto_shrink([false, false])
                    .show(ui, |ui| {
                        if cards.is_empty() && !self.apps_loading {
                            ui.label("没有应用。检查 FlashHub 连接后点击刷新。");
                        }
                        // Each card plus the 16 px gap (8 item spacing + 8 added)
                        // must stay inside the grid column, otherwise the row
                        // paints over the detail pane.
                        let step = APP_CARD_WIDTH + 16.0;
                        let cols = ((grid_width / step).floor() as usize).max(1);
                        for (row_idx, row) in cards.chunks(cols).enumerate() {
                            ui.horizontal(|ui| {
                                for (offset, (app, selected, cover, job)) in row.iter().enumerate() {
                                    let idx = row_idx * cols + offset;
                                    if app_card(ui, app, *selected, cover.as_ref(), job.as_ref())
                                        .clicked()
                                    {
                                        clicked = Some(idx);
                                    }
                                    ui.add_space(8.0);
                                }
                            });
                            ui.add_space(8.0);
                        }
                    });
            });
            ui.separator();
            ui.vertical(|ui| {
                ui.set_width(detail_width);
                ui.set_max_width(detail_width);
                egui::ScrollArea::vertical()
                    .id_salt("app-detail")
                    .max_height(height)
                    .auto_shrink([false, false])
                    .show(ui, |ui| {
                        if let Some(detail) = self.app_detail.clone() {
                            self.render_app_detail(ui, &detail);
                        } else {
                            ui.label("选择左侧应用查看详情。");
                        }
                    });
            });
        });

        if let Some(idx) = clicked {
            self.apps_selected = Some(idx);
            if let Some(app) = self.apps.get(idx).cloned() {
                spawn_app_detail(
                    self.tx.clone(),
                    ui.ctx().clone(),
                    app["name"].as_str().unwrap_or("").to_string(),
                    app["version"].as_str().unwrap_or("").to_string(),
                );
            }
        }
    }

    fn render_app_detail(&mut self, ui: &mut egui::Ui, detail: &Value) {
        let manifest = &detail["manifest"];
        let row = self
            .apps_selected
            .and_then(|idx| self.apps.get(idx))
            .cloned()
            .unwrap_or(Value::Null);
        let name = manifest["name"].as_str().unwrap_or("?");
        let version = manifest["version"].as_str().unwrap_or("");
        let display = row["display_name"]
            .as_str()
            .filter(|s| !s.is_empty())
            .or_else(|| manifest["display_name"].as_str().filter(|s| !s.is_empty()))
            .unwrap_or(name);
        let (app_name, app_version) = app_identity(detail);
        let publisher = row["user"]["username"].as_str().unwrap_or("");
        let local_state = detail["local"]["state"].as_str().unwrap_or("").to_string();
        let installed = !local_state.is_empty();
        let transitional = matches!(
            local_state.as_str(),
            "installing" | "preparing" | "configuring"
        );
        let connection_base = detail["local"]["connection"]["base_url"]
            .as_str()
            .filter(|s| !s.is_empty())
            .map(|s| s.to_string());
        let connection_key = detail["local"]["connection"]["api_key"]
            .as_str()
            .filter(|s| !s.is_empty())
            .map(|s| s.to_string());
        let model_ids = detail["local"]["connection"]["models"]
            .as_array()
            .map(|models| {
                models
                    .iter()
                    .filter_map(|v| v.as_str())
                    .collect::<Vec<_>>()
                    .join(", ")
            })
            .unwrap_or_default();
        let last_error = detail["local"]["error"]
            .as_str()
            .filter(|s| !s.is_empty())
            .map(|s| s.to_string());
        let setup_keys = detail["local"]["setup_scripts"]
            .as_array()
            .map(|items| {
                items
                    .iter()
                    .filter_map(|v| v.as_str())
                    .collect::<Vec<_>>()
                    .join(", ")
            })
            .unwrap_or_default();
        let setup_error = detail["local"]["setup_error"]
            .as_str()
            .filter(|s| !s.is_empty())
            .map(|s| s.to_string());
        let last_log = app_last_log(detail);
        let install_executed = detail["local"]["install"]["executed"]
            .as_bool()
            .unwrap_or(false);
        let recorded_install_command = detail["local"]["install"]["command"]
            .as_str()
            .filter(|s| !s.is_empty())
            .map(|s| s.to_string());
        let job_key = app_reference(&app_name, &app_version);
        let job = self.app_jobs.get(&job_key).cloned();
        let busy = job.as_ref().map(|j| j.running).unwrap_or(false);
        // The daemon may not have written the app state on the first install
        // poll yet; an active job still has status to show.
        let show_status = installed || busy;
        // One install at a time: preparing two applications at once would
        // fight over disk, ports and GPU memory.
        let other_install = self
            .app_jobs
            .iter()
            .any(|(key, j)| j.running && key != &job_key);
        let blocked = busy || other_install;
        let supported = app_platform_supported(manifest);
        let danger = red(ui);

        ui.horizontal_top(|ui| {
            let cover = app_cover_url(&row)
                .and_then(|url| match self.app_covers.get(&url) {
                    Some(AppCover::Ready(tex)) => Some(tex.clone()),
                    _ => None,
                });
            app_cover_widget(ui, cover.as_ref(), 72.0, 72.0, display);
            ui.add_space(1.0);
            ui.vertical(|ui| {
                ui.label(egui::RichText::new(format!("{display} {version}")).size(18.0).strong());
                let mut meta: Vec<String> = Vec::new();
                if let Some(domain) = row["domain"]
                    .as_str()
                    .or_else(|| row["category"].as_str())
                    .filter(|s| !s.is_empty())
                {
                    meta.push(domain.to_string());
                }
                if !publisher.is_empty() {
                    meta.push(publisher.to_string());
                }
                if let Some(downloads) = row["downloads"].as_i64() {
                    meta.push(format!("{downloads} 次下载"));
                }
                if let Some(status) = row["status"].as_str().filter(|s| !s.is_empty()) {
                    meta.push(status.to_string());
                }
                if !meta.is_empty() {
                    ui.label(egui::RichText::new(meta.join(" · ")).small().weak());
                }
                ui.horizontal_wrapped(|ui| {
                    ui.label(egui::RichText::new(&job_key).monospace().small());
                    copy_button(
                        ui,
                        &format!("copy-app-key-{job_key}"),
                        "复制",
                        &job_key,
                        "复制应用标识",
                    );
                    if !supported {
                        ui.label(egui::RichText::new("当前平台不受支持").small().color(danger));
                    }
                });
            });
        });

        let mut action: Option<&'static str> = None;
        let mut open_install = false;
        let mut open_uninstall = false;
        let mut open_log = false;
        let mut cancel_job_id: Option<String> = None;
        let wait_hint = "已有应用正在安装，请等待完成";
        let can_configure = installed;
        ui.add_space(8.0);
        ui.horizontal_wrapped(|ui| {
            let install_label = if installed { "重新安装" } else { "安装" };
            let install = ui
                .add_enabled_ui(!blocked && !transitional && supported, |ui| {
                    compact_button(ui, install_label)
                })
                .inner
                .on_hover_text("安装会先确认是否执行应用自带的安装脚本")
                .on_disabled_hover_text(if other_install { wait_hint } else { "" });
            if install.clicked() {
                open_install = true;
            }
            if busy {
                if let Some(job) = &job {
                    if !job.job_id.is_empty() && compact_button(ui, "取消安装").clicked() {
                        cancel_job_id = Some(job.job_id.clone());
                    }
                }
            }
            if ui
                .add_enabled_ui(!blocked && !transitional && can_configure, |ui| {
                    compact_button(ui, "应用配置")
                })
                .inner
                .on_disabled_hover_text(if other_install { wait_hint } else { "" })
                .clicked()
            {
                action = Some("setup");
            }
            if ui
                .add_enabled_ui(!blocked && !transitional && installed, |ui| {
                    compact_danger_button(ui, "卸载")
                })
                .inner
                .on_disabled_hover_text(if other_install { wait_hint } else { "" })
                .clicked()
            {
                open_uninstall = true;
            }
        });
        if let Some(id) = cancel_job_id {
            cancel_job(&id);
        }
        // Run status block for installed applications: state, the current
        // operation with progress, recent log lines and the full-log entry
        // point. Model loading can take a minute, so a silent spinner is not
        // enough. An app that is not installed has nothing to report here.
        if show_status {
            ui.add_space(10.0);
            egui::Frame::NONE
            .fill(ui.visuals().faint_bg_color)
            .stroke(ui.visuals().widgets.noninteractive.bg_stroke)
            .corner_radius(6)
            .inner_margin(egui::Margin::same(10))
            .show(ui, |ui| {
            ui.horizontal_wrapped(|ui| {
                ui.label(egui::RichText::new("安装状态").strong());
                if transitional {
                    busy_spinner(ui, 12.0);
                }
                if let Some((label, color)) = app_state_badge(&local_state, ui) {
                    ui.label(egui::RichText::new(label).strong().color(color));
                }
            });
            // The single place where the model connection is shown: one field
            // per row, each with its own copy button.
            if matches!(local_state.as_str(), "prepared" | "ready") {
                if let Some(base) = &connection_base {
                    ui.add_space(6.0);
                    egui::Grid::new(format!("app-connection-{job_key}"))
                        .num_columns(3)
                        .spacing([10.0, 4.0])
                        .show(ui, |ui| {
                            ui.label(egui::RichText::new("接入地址").small().weak());
                            ui.label(egui::RichText::new(base).monospace().small());
                            copy_button(ui, &format!("copy-base-{job_key}"), "复制", base, "");
                            ui.end_row();
                            if !model_ids.is_empty() {
                                ui.label(egui::RichText::new("模型").small().weak());
                                ui.label(egui::RichText::new(&model_ids).monospace().small());
                                copy_button(
                                    ui,
                                    &format!("copy-model-{job_key}"),
                                    "复制",
                                    &model_ids,
                                    "",
                                );
                                ui.end_row();
                            }
                            if let Some(key) = &connection_key {
                                ui.label(egui::RichText::new("API Key").small().weak());
                                ui.label(egui::RichText::new(key).monospace().small());
                                copy_button(
                                    ui,
                                    &format!("copy-key-{job_key}"),
                                    "复制",
                                    key,
                                    "",
                                );
                                ui.end_row();
                            }
                        });
                    ui.label(
                        egui::RichText::new("在应用本体中填入上述地址、模型与 API Key 即可连接本地模型。")
                            .small()
                            .weak(),
                    );
                }
            }
            if let Some(job) = job.clone().filter(|job| job.running || !transitional) {
                ui.add_space(6.0);
                ui.horizontal(|ui| {
                    if job.running {
                        busy_spinner(ui, 12.0);
                    }
                    ui.label(
                        egui::RichText::new(format!("{} · {}", job.verb, job.phase))
                            .small()
                            .strong(),
                    );
                    if job.running {
                        if let Some(pct) = job.percent {
                            ui.label(egui::RichText::new(format!("{pct:.0}%")).small().strong());
                        }
                    } else {
                        ui.label(egui::RichText::new("已结束").small().weak());
                    }
                });
                if job.running {
                    let width = ui.available_width().max(120.0);
                    let bar = match job.percent {
                        Some(pct) => egui::ProgressBar::new((pct / 100.0).clamp(0.0, 1.0))
                            .desired_width(width)
                            .desired_height(6.0)
                            .corner_radius(egui::CornerRadius::same(3))
                            .fill(accent(ui)),
                        None => egui::ProgressBar::new(0.0)
                            .desired_width(width)
                            .desired_height(6.0)
                            .corner_radius(egui::CornerRadius::same(3))
                            .fill(accent(ui))
                            .animate(true),
                    };
                    ui.add(bar);
                }
                for line in app_log_tail(&job.log, 6) {
                    ui.label(egui::RichText::new(line).monospace().small().weak());
                }
                if !job.log.is_empty() && ui.small_button("完整日志").clicked() {
                    open_log = true;
                }
            } else if transitional {
                let verb = transitional_verb(&local_state).unwrap_or("处理");
                let model = app_model_ref(detail).unwrap_or_else(|| "模型".to_string());
                ui.add_space(6.0);
                ui.label(
                    egui::RichText::new(format!(
                        "flashserver 正在{verb} {model}，完成后自动刷新"
                    ))
                    .small()
                    .weak(),
                );
            } else if let Some(err) = &last_error {
                ui.label(egui::RichText::new(err).small().color(danger));
            } else if !transitional {
                if last_log.is_empty() {
                    ui.label(egui::RichText::new("暂无操作日志").small().weak());
                } else {
                    for line in last_log.iter().rev().take(6).rev() {
                        ui.label(egui::RichText::new(line).monospace().small().weak());
                    }
                    if ui.small_button("完整日志").clicked() {
                        self.app_log_dialog =
                            Some((format!("{display} · 日志"), last_log.join("\n")));
                    }
                }
            }
            // The application itself lives on the client OS; a skipped script
            // means its command still has to be run in a terminal.
            if !install_executed && !busy {
                if let Some(command) = &recorded_install_command {
                    ui.label(egui::RichText::new("应用本体未安装").small().color(danger));
                    ui.horizontal_wrapped(|ui| {
                        ui.label(egui::RichText::new(command).monospace().small());
                        copy_button(
                            ui,
                            &format!("copy-install-hint-{job_key}"),
                            "复制安装命令",
                            command,
                            "",
                        );
                    });
                }
            }
            if local_state == "ready" && !setup_keys.is_empty() {
                ui.label(
                    egui::RichText::new(format!(
                        "配置脚本: {setup_keys}（重启恢复时自动执行）"
                    ))
                    .small()
                    .weak(),
                );
            }
            if let Some(err) = &setup_error {
                ui.label(
                    egui::RichText::new(format!("配置脚本失败: {err}"))
                        .small()
                        .color(danger),
                );
            }
            });
        }
        if other_install {
            ui.label(
                egui::RichText::new("已有应用正在安装：完成后再操作此应用。")
                    .small()
                    .weak(),
            );
        }
        if open_log {
            if let Some(job) = &job {
                self.app_log_dialog = Some((format!("{display} · 日志"), job.log.clone()));
            }
        }
        if !supported {
            ui.label(
                egui::RichText::new(format!(
                    "当前平台 ({}/{}) 不在 supported 列表中，安装已禁用。",
                    app_os_key(),
                    app_arch_key()
                ))
                .small()
                .color(danger),
            );
        }

        app_section(ui, "简介");
        if let Some(text) = row["description"].as_str().filter(|s| !s.is_empty()) {
            ui.add(egui::Label::new(egui::RichText::new(text).small()).wrap());
        } else {
            ui.label(egui::RichText::new("（无简介）").small().weak());
        }

        app_section(ui, "平台");
        app_field(
            ui,
            "supported",
            &format!(
                "os {} / arch {}",
                csv_list(&manifest["supported"]["os"]),
                csv_list(&manifest["supported"]["arch"])
            ),
        );
        app_field(
            ui,
            "当前",
            &format!(
                "{}/{} ({})",
                app_os_key(),
                app_arch_key(),
                if supported { "支持" } else { "不支持" }
            ),
        );

        app_section(ui, "安装命令");
        let current_key = app_platform_command_key(manifest);
        let commands = app_install_commands(manifest);
        if commands.is_empty() {
            ui.label(
                egui::RichText::new("manifest 未声明安装命令（无需安装脚本）")
                    .small()
                    .weak(),
            );
        }
        for (key, command) in commands {
            let current = current_key.as_deref() == Some(key.as_str());
            ui.horizontal_wrapped(|ui| {
                let label = if current {
                    egui::RichText::new(format!("[{key}]")).monospace().small().color(accent(ui))
                } else {
                    egui::RichText::new(format!("[{key}]")).monospace().small().weak()
                };
                ui.label(label);
                let kind = if is_url_command(&command) { "下载页" } else { "脚本" };
                ui.label(egui::RichText::new(kind).small().weak());
                copy_button(
                    ui,
                    &format!("copy-install-{key}-{app_name}"),
                    "复制",
                    &command,
                    "",
                );
            });
            app_mono(ui, &command);
        }

        app_section(ui, "依赖模型");
        match manifest["model"]["bundles"].as_array() {
            Some(bundles) if !bundles.is_empty() => {
                for bundle in bundles {
                    // `model` is canonical; `bundle` is the legacy alias.
                    let ref_str = bundle["model"]
                        .as_str()
                        .or_else(|| bundle["bundle"].as_str())
                        .unwrap_or("");
                    let default = bundle["default"].as_bool().unwrap_or(false);
                    ui.horizontal_wrapped(|ui| {
                        ui.label(egui::RichText::new(ref_str).monospace().small());
                        if default {
                            ui.label(egui::RichText::new("默认").small().color(accent(ui)));
                        }
                        copy_button(
                            ui,
                            &format!("copy-bundle-{ref_str}"),
                            "复制",
                            ref_str,
                            "",
                        );
                    });
                    if let Some(options) = bundle["serve"]["options"]
                        .as_object()
                        .filter(|o| !o.is_empty())
                    {
                        let text = serde_json::to_string(options).unwrap_or_default();
                        app_mono(ui, &format!("serve.options {text}"));
                    }
                }
            }
            _ => {
                ui.label(egui::RichText::new("manifest 未声明依赖模型").small().weak());
            }
        }

        if open_install {
            self.app_install = Some(AppInstallPrompt {
                name: app_name.clone(),
                version: app_version.clone(),
                display_name: display.to_string(),
                bundles: default_app_bundles(manifest),
                command: install_command(manifest),
                force: installed,
            });
        }
        if open_uninstall {
            self.app_uninstall = Some(AppUninstallPrompt {
                name: app_name.clone(),
                version: app_version.clone(),
                display_name: display.to_string(),
                purge_models: false,
            });
        }
        if let Some(what) = action {
            if what == "setup" {
                let scripts = app_setup_scripts(manifest);
                if !scripts.is_empty() {
                    self.app_setup = Some(AppSetupPrompt {
                        name: app_name,
                        version: app_version,
                        display_name: display.to_string(),
                        scripts: scripts.into_iter().map(|s| (s, true)).collect(),
                        rerun: local_state == "ready",
                    });
                    return;
                }
            }
            // The daemon records installing/preparing/configuring itself; there
            // is no app start/stop lifecycle to reflect optimistically here.
            spawn_app_action(
                self.tx.clone(),
                ui.ctx().clone(),
                app_name,
                app_version,
                what,
                Vec::new(),
            );
        }
    }

    /// Write a state string into the detail and the list row for one app.
    fn set_app_local_state(&mut self, name: &str, version: &str, state: &str) {
        let key = app_reference(name, version);
        if let Some(detail) = self.app_detail.as_mut() {
            let (n, v) = app_identity(detail);
            if app_reference(&n, &v) == key {
                if let Some(obj) = detail.as_object_mut() {
                    if !obj.contains_key("local") {
                        obj.insert("local".to_string(), Value::Object(Default::default()));
                    }
                    if let Some(local) = obj.get_mut("local").and_then(|v| v.as_object_mut()) {
                        local.insert("state".to_string(), Value::String(state.to_string()));
                        local.remove("error");
                    }
                }
            }
        }
        if let Some(app) = self.apps.iter_mut().find(|app| app_list_key(app) == key) {
            if let Some(obj) = app.as_object_mut() {
                obj.insert("state".to_string(), Value::String(state.to_string()));
            }
        }
    }

    fn local_models(&mut self, ui: &mut egui::Ui) {
        let total_bytes = unique_model_bytes(&self.models);
        let ready = self.models.iter().filter(|m| m.ready()).count();
        let loaded = self.models.iter().filter(|m| m.loaded).count();
        let selected_rows: Vec<ModelRow> = self
            .models
            .iter()
            .filter(|m| self.selected_models.contains(&m.name))
            .cloned()
            .collect();
        let selected_bytes = unique_model_bytes(&selected_rows);
        let selected_count = self.selected_models.len();
        ui.horizontal_wrapped(|ui| {
            stat(ui, "本地模型", &self.models.len().to_string());
            stat(ui, "已就绪", &ready.to_string());
            stat(ui, "已启动", &loaded.to_string());
            stat(ui, "模型占用(去重)", &fmt_bytes(total_bytes));
        });
        ui.add_space(4.0);
        let mut clean_request: Option<Vec<String>> = None;
        ui.horizontal(|ui| {
            ui.label(
                egui::RichText::new(format!(
                    "已选 {} 个 · {}",
                    selected_count,
                    fmt_bytes(selected_bytes)
                ))
                .weak()
                .small(),
            );
            if ui
                .add_enabled_ui(selected_count > 0, |ui| {
                    danger_button(ui, "清理所选")
                })
                .inner
                .clicked()
            {
                clean_request = Some(self.selected_models.iter().cloned().collect());
            }
            if !self.models_note.is_empty() {
                ui.label(egui::RichText::new(&self.models_note).weak().small());
            }
        });
        ui.add_space(4.0);
        ui.horizontal(|ui| {
            let width = (ui.available_width() - 110.0).max(200.0);
            ui.add_sized(
                [width, 28.0],
                egui::TextEdit::singleline(&mut self.load_ref)
                    .hint_text("namespace/model")
                    .vertical_align(egui::Align::Center)
                    .margin(egui::Margin::symmetric(8, 4)),
            )
            .on_hover_text(
                "输入 FlashHub 模型 ID（namespace/model）或本地模型名称；加载时自动解析为缓存中的模型 bundle。",
            );
            let load_clicked = ui
                .add_enabled_ui(!self.loading, |ui| button(ui, "加载"))
                .inner
                .clicked();
            if load_clicked {
                let ref_str = manual_load_ref(&self.load_ref, &self.models);
                if !ref_str.is_empty() {
                    self.spawn_job_ui(ui.ctx(), ref_str, false, "加载", None, false);
                }
            }
        });
        ui.add_space(8.0);
        if self.models.is_empty() {
            ui.label("本地还没有缓存模型。切到「FlashHub」搜索并下载。");
            return;
        }

        let mut selected = self.selected_models.clone();
        let cleanable: Vec<String> = self
            .models
            .iter()
            .filter(|m| !m.loaded)
            .map(|m| m.name.clone())
            .collect();
        let all_selected = !cleanable.is_empty() && cleanable.iter().all(|r| selected.contains(r));
        let shared_weights = shared_weights_set(&self.models);
        let mut toggle_all: Option<bool> = None;
        let mut detail_request = None;
        let mut pull_request = None;
        let mut resync_request: Option<ModelRow> = None;
        let mut unload_request = None;
        let mut logs_request = None;
        let mut use_request: Option<ModelRow> = None;
        let list_height = ui.available_height().max(220.0);
        let row_height = local_row_height(ui);
        TableBuilder::new(ui)
            .striped(true)
            .cell_layout(egui::Layout::left_to_right(egui::Align::Center))
            .column(Column::exact(34.0))
            .column(Column::remainder().at_least(100.0))
            .column(Column::exact(74.0))
            .column(Column::exact(82.0))
            .column(Column::exact(104.0))
            .column(Column::exact(LOCAL_TOTAL_COLUMN_WIDTH))
            .column(Column::exact(64.0))
            .column(Column::exact(120.0))
            .max_scroll_height(list_height)
            .header(26.0, |mut header| {
                header.col(|ui| {
                    let mut all = all_selected;
                    let response =
                        ui.add_enabled(!cleanable.is_empty(), egui::Checkbox::new(&mut all, ""));
                    if response.changed() {
                        toggle_all = Some(all);
                    }
                });
                for title in ["模型", "Bundle", "运行时", "权重", "合计", "状态", "操作"]
                {
                    header.col(|ui| {
                        ui.strong(title);
                    });
                }
            })
            .body(|mut body| {
                for m in &self.models {
                    body.row(row_height, |mut row| {
                        row.col(|ui| {
                            let mut checked = selected.contains(&m.name);
                            let response =
                                ui.add_enabled(!m.loaded, egui::Checkbox::new(&mut checked, ""));
                            if response.changed() {
                                if checked {
                                    selected.insert(m.name.clone());
                                } else {
                                    selected.remove(&m.name);
                                }
                            }
                            if m.loaded {
                                response.on_disabled_hover_text("先停止才能清理");
                            }
                        });
                        row.col(|ui| {
                            if model_name_cell(ui, m) {
                                detail_request = Some(m.clone());
                            }
                        });
                        row.col(|ui| {
                            size_cell(ui, m.bundle_ready, m.bundle_bytes);
                        });
                        row.col(|ui| {
                            runtime_cell(ui, m);
                        });
                        row.col(|ui| {
                            weights_cell(ui, m, shared_weights.contains(m.weights_key.as_str()));
                        });
                        row.col(|ui| {
                            total_cell(ui, m);
                        });
                        row.col(|ui| {
                            ui.label(egui::RichText::new(m.status()).color(m.status_color(ui)))
                                .on_hover_text(m.state_hover());
                        });
                        row.col(|ui| {
                            if m.loaded {
                                let clicked = ui
                                    .add_enabled_ui(!self.loading, |ui| table_button(ui, "使用"))
                                    .inner
                                    .clicked();
                                if clicked {
                                    use_request = Some(m.clone());
                                }
                            } else if m.ready() {
                                if m.serve {
                                    let clicked = ui
                                        .add_enabled_ui(!self.loading, |ui| table_button(ui, "使用"))
                                        .inner
                                        .clicked();
                                    if clicked {
                                        use_request = Some(m.clone());
                                    }
                                } else {
                                    ui.label(egui::RichText::new("—").weak())
                                        .on_hover_text("Run 型 bundle 不提供 OpenAI 网关接口");
                                }
                            } else {
                                let active = self.loading
                                    && self.job_ref == m.name
                                    && self.job_verb == "加载";
                                let label = if active { "加载中…" } else { "加载" };
                                let clicked = ui
                                    .add_enabled_ui(!self.loading, |ui| table_button(ui, label))
                                    .inner
                                    .clicked();
                                if clicked {
                                    pull_request = Some(m.name.clone());
                                }
                            }
                            ui.menu_button(egui::RichText::new("更多").size(12.5), |ui| {
                                if ui.button("详情").clicked() {
                                    detail_request = Some(m.clone());
                                    ui.close_menu();
                                }
                                if ui.button("查看日志").clicked() {
                                    logs_request = Some(m.name.clone());
                                    ui.close_menu();
                                }
                                if m.ready() && !m.loaded && ui.button("重新同步").on_hover_text("确认后重新下载当前版本；可选择先从 FlashHub 重新解析模型发布（模型未运行时可用）").clicked() {
                                    resync_request = Some(m.clone());
                                    ui.close_menu();
                                }
                                if m.loaded
                                    && ui
                                        .add(egui::Button::new(
                                            egui::RichText::new("卸载").color(red(ui)),
                                        ))
                                        .clicked()
                                {
                                    unload_request = Some(m.name.clone());
                                    ui.close_menu();
                                }
                            });
                        });
                    });
                }
            });
        if let Some(all) = toggle_all {
            if all {
                for name in cleanable {
                    selected.insert(name);
                }
            } else {
                for name in cleanable {
                    selected.remove(&name);
                }
            }
        }
        self.selected_models = selected;
        if let Some(m) = detail_request {
            self.model_detail = Some(m);
        }
        if let Some(model) = logs_request {
            self.logs_ref = Some(model);
            self.logs_since = None;
            self.logs_search.clear();
            self.logs_note.clear();
            self.logs_at = None;
            self.logs_busy = true;
            self.tab = Tab::Logs;
            spawn_logs(
                self.tx.clone(),
                ui.ctx().clone(),
                None,
                self.logs_ref.clone(),
            );
        }
        if let Some(m) = use_request {
            self.use_model = Some(m);
        }
        if let Some(refs) = clean_request {
            let bytes: f64 = self
                .models
                .iter()
                .filter(|m| refs.contains(&m.name))
                .map(|m| m.total_bytes())
                .sum();
            self.dialog = Some(DialogState {
                title: "清理模型缓存".into(),
                message: format!(
                    "将删除所选 {} 个模型的本地 Bundle、运行时、权重、运行时缓存和缓存记录（约 {}）。\n与其他模型共享的权重会保留；清理后需要重新加载才能使用；已启动的模型不会被清理。\n确定清理？",
                    refs.len(),
                    fmt_bytes(bytes)
                ),
                action: Pending::Clean(refs),
            });
        }
        if let Some(name) = pull_request {
            self.spawn_job_ui(ui.ctx(), name, false, "加载", None, false);
        }
        if let Some(model) = resync_request {
            let hub = hub_model_reference(&model);
            self.resync_dialog = Some(ResyncDialog {
                model,
                refresh_hub: hub.is_some(),
                hub,
                verify: false,
            });
        }
        if let Some(name) = unload_request {
            self.ask_unload(name);
        }
    }

    fn ask_unload(&mut self, name: String) {
        self.dialog = Some(DialogState {
            title: "卸载模型".into(),
            message: format!(
                "卸载会删除 {name} 的 bundle、权重和运行时缓存。\n等待空闲：最多等 30 秒让进行中的请求结束；\n强制卸载：立即中断进行中的请求。\n请选择卸载方式。"
            ),
            action: Pending::Unload(name),
        });
    }

    fn hub_models(&mut self, ui: &mut egui::Ui) {
        let mut run_search = false;
        ui.horizontal(|ui| {
            let resp = ui.add_sized(
                [240.0, 28.0],
                egui::TextEdit::singleline(&mut self.hub_query)
                    .hint_text("搜索 FlashHub 模型")
                    .vertical_align(egui::Align::Center)
                    .margin(egui::Margin::symmetric(8, 4)),
            );
            let enter = resp.lost_focus() && ui.input(|i| i.key_pressed(egui::Key::Enter));
            let tags = self.hub_tags.clone();
            let mut tag_label = "全部分类".to_string();
            for (id, name) in &tags {
                if *id == self.hub_tag {
                    tag_label = name.clone();
                }
            }
            egui::ComboBox::from_id_salt("hub_tag")
                .selected_text(tag_label)
                .width(120.0)
                .show_ui(ui, |ui| {
                    if ui
                        .selectable_value(&mut self.hub_tag, 0, "全部分类")
                        .clicked()
                    {
                        run_search = true;
                    }
                    for (id, name) in &tags {
                        if ui.selectable_value(&mut self.hub_tag, *id, name).clicked() {
                            run_search = true;
                        }
                    }
                });
            if compact_button(ui, "搜索").clicked() || enter {
                run_search = true;
            }
        });
        if run_search {
            self.load_hub(ui.ctx());
        }
        if !self.hub_error.is_empty() {
            ui.label(egui::RichText::new(&self.hub_error).color(red(ui)).small());
        }
        ui.add_space(4.0);
        if self.hub_searched {
            ui.label(
                egui::RichText::new(format!("共 {} 个模型", self.hub_total))
                    .weak()
                    .small(),
            );

        }
        if self.hub_repos.is_empty() {
            if !self.hub_busy {
                if self.hub_searched {
                    ui.label("没有结果。换个关键词或分类再试。");
                } else {
                    ui.label("输入关键词或选择分类后点击「搜索」。");
                }
            }
            return;
        }

        let list_height = ui.available_height().max(220.0);
        let row_heights: Vec<f32> = self
            .hub_repos
            .iter()
            .map(|r| hub_row_height(ui, r))
            .collect();
        let mut preload_request: Option<(String, Option<String>)> = None;
        let mut unload_request: Option<String> = None;
        let mut copied_name: Option<String> = None;
        let mut detail_request: Option<HubRepo> = None;
        TableBuilder::new(ui)
            .id_salt("hub_repos")
            .striped(true)
            .cell_layout(egui::Layout::left_to_right(egui::Align::Center))
            .column(Column::remainder())
            .column(Column::exact(HUB_VERSION_COLUMN_WIDTH))
            .column(Column::exact(160.0))
            .column(Column::exact(260.0))
            .max_scroll_height(list_height)
            .header(26.0, |mut header| {
                for title in ["模型", "分类", "版本", "操作"] {
                    header.col(|ui| {
                        ui.strong(title);
                    });
                }
            })
            .body(|mut body| {
                for (r, row_height) in self.hub_repos.iter().zip(row_heights) {
                    body.row(row_height, |mut row| {
                        row.col(|ui| {
                            let label = if r.model_name.is_empty() {
                                format!("{}/{}", r.namespace, r.name)
                            } else {
                                r.model_name.clone()
                            };
                            let mut hover = format!("模型 ID: {label}");
                            if !r.updated.is_empty() {
                                hover.push_str(&format!("\n更新: {}", r.updated));
                            }
                            if !r.hardware.is_empty() {
                                hover.push_str(&format!("\n硬件: {}", r.hardware.join(", ")));
                            }
                            ui.label(egui::RichText::new(&label).monospace())
                                .on_hover_text(hover);
                        });
                        row.col(|ui| {
                            ui.label(egui::RichText::new(r.tags.join(" ")).small());
                        });
                        row.col(|ui| {
                            hub_version_cell(ui, r);
                        });
                        row.col(|ui| {
                            let copy_name = if r.model_name.is_empty() {
                                format!("{}/{}", r.namespace, r.name)
                            } else {
                                r.model_name.clone()
                            };
                            centered_action_row(ui, |ui| {
                                let copy_id = format!(
                                    "copy-hub-model-{}-{}-{}",
                                    r.namespace, r.name, r.version
                                );
                                if table_copy_button(ui, &copy_id, "复制", &copy_name, "") {
                                    copied_name = Some(copy_name.clone());
                                }
                                let local =
                                    hub_local_model(&self.models, &r.model_name, &r.version);
                                let mut action_drawn = false;
                                if let Some(local) = local {
                                    if local.preload_in_progress() {
                                        let _ = ui.add_enabled_ui(false, |ui| {
                                            table_button(ui, "预加载中…")
                                        });
                                        action_drawn = true;
                                    } else if local.ready()
                                        || local.preload == "preloaded"
                                        || local.loaded
                                    {
                                        let clicked = ui
                                            .add_enabled_ui(!self.loading, |ui| {
                                                table_danger_button(ui, "卸载")
                                            })
                                            .inner
                                            .clicked();
                                        if clicked {
                                            unload_request = Some(local.name.clone());
                                        }
                                        action_drawn = true;
                                    }
                                }
                                if !action_drawn {
                                    if let Some((reference, repo)) = hub_preload_request(r) {
                                        let active = self.loading
                                            && self.job_ref == reference
                                            && self.job_verb == "预加载";
                                        let label =
                                            if active { "预加载中…" } else { "预加载" };
                                        let clicked = ui
                                            .add_enabled_ui(!self.loading, |ui| {
                                                table_button(ui, label)
                                            })
                                            .inner
                                            .clicked();
                                        if clicked {
                                            preload_request = Some((reference, repo));
                                        }
                                    } else {
                                        ui.label(egui::RichText::new("—").weak());
                                    }
                                }
                                if table_button(ui, "详情").clicked() {
                                    detail_request = Some(r.clone());
                                }
                            });
                        });
                    });
                }
            });
        if let Some(name) = copied_name {
            self.op_note = Some((format!("已复制模型名称 {name}"), true, Instant::now()));
        }
        if let Some((reference, repo)) = preload_request {
            self.spawn_job_ui(ui.ctx(), reference, false, "预加载", repo, false);
        }
        if let Some(name) = unload_request {
            self.ask_unload(name);
        }
        if let Some(repo) = detail_request {
            self.open_hub_detail(ui.ctx(), repo);
        }
    }

    /// Open the catalog detail dialog and fetch size/version in the background;
    /// the list endpoint does not carry them.
    fn open_hub_detail(&mut self, ctx: &egui::Context, repo: HubRepo) {
        let (key, model_path) = hub_detail_target(&repo);
        self.hub_detail = Some(HubDetailState {
            repo,
            loading: true,
            error: String::new(),
            version: String::new(),
            size: 0,
            files: 0,
            latest_version: String::new(),
        });
        spawn_hub_detail(self.tx.clone(), ctx.clone(), key, model_path);
    }

    fn show_hub_detail(&mut self, ctx: &egui::Context) {
        let Some(detail) = self.hub_detail.take() else {
            return;
        };
        let dark = ctx.style().visuals.dark_mode;
        let mut close = false;
        let mut copy = false;
        let mut preload: Option<(String, Option<String>)> = None;
        let mut unload: Option<String> = None;
        modal_backdrop(ctx, dark, &mut close);
        let content_width = dialog_width(ctx, 620.0);
        egui::Window::new("hub_detail_dialog")
            .title_bar(false)
            .order(egui::Order::Foreground)
            .frame(dialog_frame(dark))
            .anchor(egui::Align2::CENTER_CENTER, [0.0, 0.0])
            .collapsible(false)
            .resizable(false)
            .max_width(dialog_max_width(ctx))
            .max_height(dialog_max_height(ctx))
            .constrain_to(ctx.screen_rect().shrink(16.0))
            .show(ctx, |ui| {
                ui.set_width(content_width);
                ui.horizontal(|ui| {
                    ui.label(egui::RichText::new("FlashHub 模型详情").size(16.0).strong());
                    ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                        if close_button(ui).clicked() {
                            close = true;
                        }
                    });
                });
                ui.add_space(8.0);
                ui.separator();
                ui.add_space(12.0);
                egui::ScrollArea::vertical()
                    .auto_shrink([false, true])
                    .max_height((ui.available_height() - 84.0).max(120.0))
                    .show(ui, |ui| {
                        let title = if detail.repo.model_name.is_empty() {
                            format!("{}/{}", detail.repo.namespace, detail.repo.name)
                        } else {
                            detail.repo.model_name.clone()
                        };
                        ui.label(egui::RichText::new(title).monospace().strong().size(14.0));
                        ui.add_space(12.0);
                        if detail.loading {
                            ui.horizontal(|ui| {
                                busy_spinner(ui, 14.0);
                                ui.label("正在读取版本信息…");
                            });
                        } else if !detail.error.is_empty() {
                            ui.label(
                                egui::RichText::new(&detail.error).color(red(ui)).small(),
                            );
                        }
                        let version = if detail.version.is_empty() {
                            if !detail.latest_version.is_empty() {
                                detail.latest_version.clone()
                            } else if detail.repo.version.is_empty() {
                                "—".to_string()
                            } else {
                                detail.repo.version.clone()
                            }
                        } else {
                            detail.version.clone()
                        };
                        let size = if detail.size > 0 {
                            format!("约 {}", fmt_bytes(detail.size as f64))
                        } else {
                            "—".to_string()
                        };
                        let tags = if detail.repo.tags.is_empty() {
                            "—".to_string()
                        } else {
                            detail.repo.tags.join(" ")
                        };
                        egui::Grid::new("hub_detail")
                            .num_columns(2)
                            .spacing([18.0, 7.0])
                            .max_col_width((content_width - 120.0).max(160.0))
                            .show(ui, |ui| {
                                kv(ui, "分类", &tags);
                                kv(ui, "最新版本", &version);
                                if detail.repo.versions > 0 {
                                    kv(ui, "版本数", &detail.repo.versions.to_string());
                                }
                                kv(ui, "预估大小", &size);
                                if detail.files > 0 {
                                    kv(ui, "文件数", &detail.files.to_string());
                                }
                                if detail.repo.downloads > 0 {
                                    kv(ui, "下载数", &detail.repo.downloads.to_string());
                                }
                                if !detail.repo.updated.is_empty() {
                                    kv(ui, "更新时间", &detail.repo.updated);
                                }
                                if !detail.repo.hardware.is_empty() {
                                    kv_wrap(ui, "硬件", &detail.repo.hardware.join(", "));
                                }
                            });
                        ui.add_space(10.0);
                        ui.label(
                            egui::RichText::new(
                                "预加载只准备 Bundle、运行时和权重；启动/停止由调度器管理。",
                            )
                            .weak()
                            .small(),
                        );
                    });
                ui.add_space(16.0);
                ui.separator();
                ui.add_space(10.0);
                ui.horizontal(|ui| {
                    if button(ui, "关闭").clicked() {
                        close = true;
                    }
                    if ui
                        .add_enabled_ui(!self.loading, |ui| button(ui, "复制模型名"))
                        .inner
                        .clicked()
                    {
                        copy = true;
                    }
                    ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                        let local = hub_local_model(
                            &self.models,
                            &detail.repo.model_name,
                            &detail.version,
                        );
                        if let Some(local) = local {
                            if local.ready()
                                || local.preload == "preloaded"
                                || local.loaded
                            {
                                if destructive_button(ui, "卸载").clicked() {
                                    unload = Some(local.name.clone());
                                }
                                return;
                            }
                        }
                        if let Some((reference, repo)) = hub_preload_request(&detail.repo) {
                            let active = self.loading
                                && self.job_ref == reference
                                && self.job_verb == "预加载";
                            let label = if active { "预加载中…" } else { "预加载" };
                            if ui
                                .add_enabled_ui(!self.loading, |ui| primary_button(ui, label))
                                .inner
                                .clicked()
                            {
                                preload = Some((reference, repo));
                            }
                        }
                    });
                });
            });
        if copy {
            let name = if detail.repo.model_name.is_empty() {
                format!("{}/{}", detail.repo.namespace, detail.repo.name)
            } else {
                detail.repo.model_name.clone()
            };
            ctx.copy_text(name.clone());
            self.op_note = Some((format!("已复制模型名称 {name}"), true, Instant::now()));
        }
        if let Some(name) = unload {
            self.ask_unload(name);
        }
        if let Some((reference, repo)) = preload {
            self.spawn_job_ui(ctx, reference, false, "预加载", repo, false);
        }
        if !close {
            self.hub_detail = Some(detail);
        }
    }

    fn load_hub(&mut self, ctx: &egui::Context) {
        self.hub_busy = true;
        self.hub_searched = true;
        self.hub_error.clear();
        let query = self.hub_query.trim().to_string();
        let tag = if self.hub_tag > 0 {
            Some(self.hub_tag)
        } else {
            None
        };
        spawn_catalog(self.tx.clone(), ctx.clone(), query, tag);
        if self.hub_tags.is_empty() {
            spawn_catalog_tags(self.tx.clone(), ctx.clone());
        }
    }


    fn show_model_detail(&mut self, ctx: &egui::Context) {
        let Some(model) = self.model_detail.clone() else {
            return;
        };
        let dark = ctx.style().visuals.dark_mode;
        let mut close = false;
        let mut pull = false;
        let mut options = false;
        modal_backdrop(ctx, dark, &mut close);
        let content_width = dialog_width(ctx, 640.0);
        egui::Window::new("model_detail_dialog")
            .title_bar(false)
            .order(egui::Order::Foreground)
            .frame(dialog_frame(dark))
            .anchor(egui::Align2::CENTER_CENTER, [0.0, 0.0])
            .collapsible(false)
            .resizable(false)
            .max_width(dialog_max_width(ctx))
            .max_height(dialog_max_height(ctx))
            .constrain_to(ctx.screen_rect().shrink(16.0))
            .show(ctx, |ui| {
                ui.set_width(content_width);
                ui.horizontal(|ui| {
                    ui.label(egui::RichText::new("模型详情").size(16.0).strong());
                    ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                        if close_button(ui).clicked() {
                            close = true;
                        }
                    });
                });
                ui.add_space(8.0);
                ui.separator();
                ui.add_space(12.0);
                egui::ScrollArea::vertical()
                    .auto_shrink([false, true])
                    .max_height((ui.available_height() - 84.0).max(120.0))
                    .show(ui, |ui| {
                let title = model.name.clone();
                ui.label(egui::RichText::new(&title).monospace().strong().size(14.0));
                ui.add_space(6.0);
                let status = model.status();
                let status_color = model.status_color(ui);
                chip(ui, status, status_color);

                ui.add_space(14.0);
                ui.label(
                    egui::RichText::new("存储")
                        .size(12.0)
                        .strong()
                        .color(ui.visuals().weak_text_color()),
                );
                ui.add_space(6.0);
                let runtime_text = if model.runtime_id.is_empty() {
                    "—".to_string()
                } else if model.runtime_bytes > 0.0 {
                    fmt_bytes(model.runtime_bytes)
                } else {
                    "未安装".to_string()
                };
                egui::Grid::new("model_detail")
                    .num_columns(2)
                    .spacing([18.0, 7.0])
                    .max_col_width((content_width - 120.0).max(160.0))
                    .show(ui, |ui| {
                        kv(ui, "模型 ID", &model.name);
                        if !model.bundle_ref.is_empty() {
                            kv(ui, "Bundle ref", &model.bundle_ref);
                        }
                        if !model.model_name.is_empty() {
                            kv(ui, "上游模型", &model.model_name);
                        }
                        if !model.weights_source.is_empty() {
                            kv(ui, "来源", &model.weights_source);
                        }
                        if !model.weights_revision.is_empty() {
                            kv(ui, "上游 revision", &model.weights_revision);
                        }
                        kv(
                            ui,
                            "Bundle 大小",
                            &size_text(model.bundle_ready, model.bundle_bytes),
                        );
                        kv(
                            ui,
                            "权重",
                            &size_text(model.weights_ready, model.weights_bytes),
                        );
                        kv(ui, "运行时", &runtime_text);
                        kv(ui, "运行时缓存", &model.runtime_cache_text());
                        kv(ui, "模型大小", &fmt_bytes(model.total_bytes()));
                        kv(
                            ui,
                            "服务",
                            if model.serve {
                                "支持 serve"
                            } else {
                                "仅支持 run"
                            },
                        );
                        if !model.owned_by.is_empty() {
                            kv(ui, "owned_by", &model.owned_by);
                        }
                        let caps = model
                            .capabilities
                            .as_ref()
                            .map(|items| items.join(", "))
                            .unwrap_or_default();
                        kv(ui, "能力", if caps.is_empty() { "未声明" } else { &caps });
                        if !model.variant.is_empty() {
                            kv(ui, "变体", &model.variant);
                        }
                        if !model.cache_key.is_empty() {
                            kv(ui, "缓存键", &model.cache_key);
                        }
                        if !model.weights_key.is_empty() {
                            kv_wrap(ui, "权重 key", &model.weights_key);
                        }
                        if !model.directory.is_empty() {
                            kv_wrap(ui, "目录", &display_path(&model.directory));
                        }
                        if !model.last_used.is_empty() {
                            kv(ui, "上次使用", &model.last_used);
                        }
                        kv(
                            ui,
                            "磁盘状态",
                            if model.preload.is_empty() {
                                "—"
                            } else {
                                state_label(&model.preload)
                            },
                        );
                        kv(
                            ui,
                            "调度状态",
                            if model.resident.is_empty() {
                                "—"
                            } else {
                                state_label(&model.resident)
                            },
                        );
                        if model.active_requests > 0 {
                            let active = model.active_requests.to_string();
                            kv(ui, "活动请求", &active);
                        }
                    });
                if !model.runtime_id.is_empty() {
                    ui.add_space(4.0);
                    ui.add(
                        egui::Label::new(
                            egui::RichText::new(format!("runtime: {}", model.runtime_id))
                                .monospace()
                                .weak()
                                .small(),
                        )
                        .wrap(),
                    );
                }

                if model.loaded {
                    ui.add_space(14.0);
                    ui.separator();
                    ui.add_space(12.0);
                    ui.label(
                        egui::RichText::new("运行信息")
                            .size(12.0)
                            .strong()
                            .color(ui.visuals().weak_text_color()),
                    );
                    ui.add_space(6.0);
                    egui::Grid::new("model_runtime")
                        .num_columns(2)
                        .spacing([18.0, 7.0])
                        .max_col_width((content_width - 120.0).max(160.0))
                        .show(ui, |ui| {
                            kv(
                                ui,
                                "推理入口",
                                &format!("{}/v1", api_base().trim_end_matches('/')),
                            );
                            kv(ui, "模型 ID", &model.name);
                            kv(ui, "启动时间", &model.loaded_at);
                            if !model.endpoint.is_empty() {
                                kv(ui, "进程地址", &model.endpoint);
                            }
                            if model.pid > 0 {
                                kv(ui, "进程 PID", &model.pid.to_string());
                            }
                        });
                }

                    });
                if !model.loaded {
                    ui.add_space(16.0);
                    ui.separator();
                    ui.add_space(10.0);
                    ui.horizontal(|ui| {
                        if ui
                            .add_enabled_ui(!self.loading, |ui| button(ui, "参数"))
                            .inner
                            .clicked()
                        {
                            options = true;
                        }
                        if !model.ready() {
                            let active = self.loading
                                && self.job_ref == model.name
                                && self.job_verb == "加载";
                            let label = if active { "加载中…" } else { "加载" };
                            let clicked = ui
                                .add_enabled_ui(!self.loading, |ui| button(ui, label))
                                .inner
                                .clicked();
                            if clicked {
                                pull = true;
                            }
                        } else if !model.serve {
                            ui.label(
                                egui::RichText::new("该 bundle 仅支持 flashcli run")
                                    .weak()
                                    .small(),
                            );
                        }
                    });
                }
            });
        if close {
            self.model_detail = None;
        }
        if options {
            self.model_detail = None;
            self.open_model_options(ctx, model.name.clone());
        }
        if pull {
            self.model_detail = None;
            self.spawn_job_ui(ctx, model.name.clone(), false, "加载", None, false);
        }
    }

    fn show_resync_dialog(&mut self, ctx: &egui::Context) {
        let Some(mut dlg) = self.resync_dialog.take() else {
            return;
        };
        let dark = ctx.style().visuals.dark_mode;
        let mut close = false;
        let mut confirm = false;
        modal_backdrop(ctx, dark, &mut close);
        egui::Window::new("resync_dialog")
            .title_bar(false)
            .order(egui::Order::Foreground)
            .frame(dialog_frame(dark))
            .anchor(egui::Align2::CENTER_CENTER, [0.0, 0.0])
            .collapsible(false)
            .resizable(false)
            .max_width(dialog_max_width(ctx))
            .max_height(dialog_max_height(ctx))
            .constrain_to(ctx.screen_rect().shrink(16.0))
            .show(ctx, |ui| {
                ui.set_width(dialog_width(ui.ctx(), 480.0));
                ui.horizontal(|ui| {
                    ui.label(egui::RichText::new("重新同步").size(16.0).strong());
                    ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                        if close_button(ui).clicked() {
                            close = true;
                        }
                    });
                });
                ui.add_space(8.0);
                ui.separator();
                ui.add_space(12.0);
                ui.label(egui::RichText::new(&dlg.model.name).monospace());
                if !dlg.model.bundle_ref.is_empty() {
                    ui.label(
                        egui::RichText::new(format!("当前 Bundle：{}", dlg.model.bundle_ref))
                            .weak()
                            .small(),
                    );
                }
                ui.add_space(8.0);
                ui.label("默认只重新解析并复用已就绪的缓存；目标版本未就绪时才下载。");
                ui.add_space(8.0);
                if let Some((model_id, repo)) = &dlg.hub {
                    ui.checkbox(
                        &mut dlg.refresh_hub,
                        "重新从 FlashHub 解析该模型",
                    );
                    ui.label(
                        egui::RichText::new(format!("模型 ID：{model_id} · 仓库：{repo}"))
                            .weak()
                            .small(),
                    );
                    if dlg.refresh_hub {
                        ui.label(
                            egui::RichText::new(
                                "不带版本的模型会解析到当前默认版本；固定版本保持原版本。旧版本缓存会保留，可在列表中清理。",
                            )
                            .small(),
                        );
                    }
                } else {
                    ui.label(
                        egui::RichText::new("该模型没有 FlashHub 模型 ID，只能重新拉取当前版本。")
                            .weak()
                            .small(),
                    );
                }
                ui.checkbox(
                    &mut dlg.verify,
                    "强制重新校验并重新下载（force）",
                );
                ui.label(
                    egui::RichText::new(
                        "仅在上次下载不完整或怀疑缓存损坏时需要；正在运行的模型会被拒绝。",
                    )
                    .weak()
                    .small(),
                );
                ui.add_space(16.0);
                ui.separator();
                ui.add_space(10.0);
                ui.horizontal(|ui| {
                    if button(ui, "取消").clicked() {
                        close = true;
                    }
                    ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                        if primary_button(ui, "开始重新同步").clicked() {
                            confirm = true;
                        }
                    });
                });
            });
        if close {
            return;
        }
        if confirm {
            let force = dlg.verify;
            let old = dlg.model.name.clone();
            let model = dlg.model;
            self.resync_from = Some(old);
            match (dlg.refresh_hub, dlg.hub) {
                (true, Some((model_id, _repo))) => {
                    self.spawn_job_ui(ctx, model_id, force, RESYNC_VERB, None, true)
                }
                _ => self.spawn_job_ui(ctx, model.name, force, RESYNC_VERB, None, false),
            }
            return;
        }
        self.resync_dialog = Some(dlg);
    }

    fn show_options_dialog(&mut self, ctx: &egui::Context) {
        let Some(mut dlg) = self.options_dialog.take() else {
            return;
        };
        let dark = ctx.style().visuals.dark_mode;
        #[cfg(windows)]
        let mirrored = self.wsl.mirrored;
        let mut close = false;
        let mut save = false;
        let mut reset = false;
        modal_backdrop(ctx, dark, &mut close);
        egui::Window::new("model_options_dialog")
            .title_bar(false)
            .order(egui::Order::Foreground)
            .frame(dialog_frame(dark))
            .anchor(egui::Align2::CENTER_CENTER, [0.0, 0.0])
            .collapsible(false)
            .resizable(false)
            .max_width(dialog_max_width(ctx))
            .max_height(dialog_max_height(ctx))
            .constrain_to(ctx.screen_rect().shrink(16.0))
            .show(ctx, |ui| {
                ui.set_width(dialog_width(ui.ctx(), 640.0));
                ui.horizontal(|ui| {
                    ui.label(egui::RichText::new("启动参数").size(16.0).strong());
                    ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                        if close_button(ui).clicked() {
                            close = true;
                        }
                    });
                });
                ui.add_space(4.0);
                ui.label(
                    egui::RichText::new(&dlg.reference)
                        .monospace()
                        .weak()
                        .small(),
                );
                ui.add_space(8.0);
                if dlg.loading {
                    ui.horizontal(|ui| {
                        busy_spinner(ui, 14.0);
                        ui.label("正在读取 bundle 的 serve_options…");
                    });
                    return;
                }
                if !dlg.error.is_empty() {
                    ui.label(egui::RichText::new(&dlg.error).color(red(ui)));
                    ui.add_space(6.0);
                }
                egui::Grid::new("serve_host_grid")
                    .num_columns(2)
                    .spacing([12.0, 6.0])
                    .show(ui, |ui| {
                        ui.label("监听地址");
                        let host_hint = dlg.default_host.clone();
                        ui.add(
                            egui::TextEdit::singleline(&mut dlg.host)
                                .hint_text(host_hint)
                                .desired_width(220.0),
                        );
                        ui.end_row();
                        ui.label("端口");
                        ui.add(
                            egui::TextEdit::singleline(&mut dlg.port)
                                .hint_text("0 = 自动（任意空闲端口）")
                                .desired_width(220.0),
                        );
                        ui.end_row();
                    });
                ui.label(
                    egui::RichText::new("0.0.0.0 = 所有网卡；127.0.0.1 = 仅本机。")
                        .weak()
                        .small(),
                );
                if dlg.host.trim() == "0.0.0.0" {
                    #[cfg(windows)]
                    if !wsl_runtime_mode() {
                        ui.label(
                            egui::RichText::new("0.0.0.0 = 所有网卡，局域网可通过本机 IP 访问；公网还需防火墙/路由器放行。")
                                .weak()
                                .small(),
                        );
                    } else if mirrored {
                        ui.label(
                            egui::RichText::new(
                                "已开启 WSL 镜像网络：局域网可通过 Windows 本机 IP 访问；防火墙端口由设置中的“防火墙端口”决定。公网还需路由器映射和 Public 规则。",
                            )
                            .color(green(ui))
                            .small(),
                        );
                    } else {
                        ui.label(
                            egui::RichText::new(
                                "当前 WSL 为 NAT 模式：0.0.0.0 仅 Windows 本机 localhost 可达。局域网 IP 访问请在“设置 → WSL 资源”开启局域网访问；公网还需额外放行 Public。",
                            )
                            .color(egui::Color32::from_rgb(215, 186, 125))
                            .small(),
                        );
                    }
                    #[cfg(not(windows))]
                    ui.label(
                        egui::RichText::new("0.0.0.0 = 所有网卡，局域网可通过本机 IP 访问；公网还需防火墙/路由器放行。")
                            .weak()
                            .small(),
                    );
                }
                if dlg.restart_required {
                    ui.label(
                        egui::RichText::new("模型正在运行：保存后需停止并重新启动才会生效。")
                            .color(egui::Color32::from_rgb(215, 186, 125))
                            .small(),
                    );
                }
                ui.add_space(8.0);
                ui.separator();
                ui.add_space(6.0);
                egui::ScrollArea::vertical()
                    .max_height(330.0)
                    .auto_shrink([false, true])
                    .show(ui, |ui| {
                        if dlg.options.is_empty() {
                            ui.label("该 bundle 未声明 serve_options。");
                        }
                        for opt in &mut dlg.options {
                            ui.horizontal(|ui| {
                                ui.label(egui::RichText::new(&opt.name).strong());
                                ui.label(
                                    egui::RichText::new(format!("--{}", opt.flag))
                                        .monospace()
                                        .weak()
                                        .small(),
                                );
                                ui.label(
                                    egui::RichText::new(format!("({})", opt.kind))
                                        .weak()
                                        .small(),
                                );
                            });
                            if !opt.help.is_empty() {
                                ui.label(egui::RichText::new(&opt.help).weak().small());
                            }
                            let hint = if opt.default.is_empty() {
                                "留空 = bundle 默认值".to_string()
                            } else {
                                format!("留空 = 默认：{}", opt.default)
                            };
                            let width = ui.available_width();
                            ui.add(
                                egui::TextEdit::singleline(&mut opt.value)
                                    .hint_text(hint)
                                    .desired_width(width),
                            );
                            ui.add_space(6.0);
                        }
                    });
                ui.add_space(8.0);
                ui.horizontal(|ui| {
                    if ui
                        .add_enabled_ui(!dlg.saving, |ui| button(ui, "恢复默认"))
                        .inner
                        .clicked()
                    {
                        reset = true;
                    }
                    ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                        if ui
                            .add_enabled_ui(!dlg.saving, |ui| primary_button(ui, "保存"))
                            .inner
                            .clicked()
                        {
                            save = true;
                        }
                        if dlg.saving {
                            busy_spinner(ui, 14.0);
                            ui.label("保存中…");
                        }
                    });
                });
            });
        if close {
            self.options_dialog = None;
            return;
        }
        if reset {
            dlg.host = dlg.default_host.clone();
            dlg.port = "0".to_string();
            for opt in &mut dlg.options {
                opt.value.clear();
            }
        }
        if save {
            let port = match dlg.port.trim() {
                "" | "0" => 0u16,
                text => match text.parse::<u16>() {
                    Ok(p) => p,
                    Err(_) => {
                        dlg.error = "端口必须是 0-65535 的整数（0 = 自动）".to_string();
                        self.options_dialog = Some(dlg);
                        return;
                    }
                },
            };
            let mut values = HashMap::new();
            for opt in &dlg.options {
                let value = opt.value.trim();
                if !value.is_empty() {
                    values.insert(opt.name.clone(), value.to_string());
                }
            }
            dlg.saving = true;
            dlg.error.clear();
            spawn_save_model_options(
                self.tx.clone(),
                ctx.clone(),
                dlg.reference.clone(),
                dlg.host.trim().to_string(),
                port,
                values,
            );
        }
        self.options_dialog = Some(dlg);
    }

    fn open_model_options(&mut self, ctx: &egui::Context, reference: String) {
        self.options_dialog = Some(OptionsDialog {
            reference: reference.clone(),
            host: String::new(),
            default_host: "0.0.0.0".to_string(),
            public_host: String::new(),
            port: "0".to_string(),
            options: Vec::new(),
            loading: true,
            saving: false,
            error: String::new(),
            restart_required: false,
        });
        spawn_model_options(self.tx.clone(), ctx.clone(), reference);
    }

    fn show_use_dialog(&mut self, ctx: &egui::Context) {
        let Some(model) = self.use_model.clone() else {
            return;
        };
        if self.dialog.is_some() {
            return;
        }
        let dark = ctx.style().visuals.dark_mode;
        let mut close = false;
        let mut copied = false;
        let mut copied_example = false;
        let mut probe = false;
        modal_backdrop(ctx, dark, &mut close);
        egui::Window::new("use_model_dialog")
            .title_bar(false)
            .order(egui::Order::Foreground)
            .frame(dialog_frame(dark))
            .anchor(egui::Align2::CENTER_CENTER, [0.0, 0.0])
            .collapsible(false)
            .resizable(false)
            .max_width(dialog_max_width(ctx))
            .max_height(dialog_max_height(ctx))
            .constrain_to(ctx.screen_rect().shrink(16.0))
            .show(ctx, |ui| {
                ui.set_width(dialog_width(ui.ctx(), 620.0));
                ui.horizontal(|ui| {
                    ui.label(egui::RichText::new("使用模型").size(17.0).strong());
                    ui.with_layout(
                        egui::Layout::right_to_left(egui::Align::Center),
                        |ui| {
                            if close_button(ui).clicked() {
                                close = true;
                            }
                        },
                    );
                });
                ui.add_space(4.0);
                ui.add(
                    egui::Label::new(egui::RichText::new(&model.name).monospace().weak())
                        .wrap(),
                );
                ui.add_space(12.0);
                ui.label(
                    egui::RichText::new("OpenAI 网关地址")
                        .size(12.0)
                        .strong()
                        .color(ui.visuals().weak_text_color()),
                );
                ui.add_space(4.0);
                let gateway_base = api_base();
                let gateway_v1 = format!("{}/v1", gateway_base.trim_end_matches('/'));
                ui.horizontal(|ui| {
                    ui.add(
                        egui::Label::new(
                            egui::RichText::new(&gateway_v1).monospace().size(14.0),
                        )
                        .wrap(),
                    );
                    if copy_button_sized(
                        ui,
                        "copy-model-endpoint",
                        "复制地址",
                        &gateway_v1,
                        "",
                        false,
                    ) {
                        copied = true;
                    }
                });
                ui.add_space(12.0);
                let example = usage_example(&model, &gateway_v1);
                ui.horizontal(|ui| {
                    ui.label(
                        egui::RichText::new("OpenAI 兼容接口")
                            .size(12.0)
                            .strong()
                            .color(ui.visuals().weak_text_color()),
                    );
                    ui.with_layout(
                        egui::Layout::right_to_left(egui::Align::Center),
                        |ui| {
                            if copy_button_sized(
                                ui,
                                "copy-model-example",
                                "复制示例",
                                &example,
                                "",
                                false,
                            ) {
                                copied_example = true;
                            }
                        },
                    );
                });
                ui.add_space(4.0);
                ui.add(
                    egui::Label::new(
                        egui::RichText::new(&example).monospace().small(),
                    )
                    .selectable(true),
                );
                ui.add_space(14.0);
                ui.separator();
                ui.add_space(10.0);
                ui.horizontal(|ui| {
                    if model.can_chat() && button(ui, "请求测试").clicked() {
                        probe = true;
                    }
                });
            });
        if copied_example {
            self.op_note = Some(("已复制使用示例".into(), true, Instant::now()));
        } else if copied {
            self.op_note = Some(("已复制 Serve 地址".into(), true, Instant::now()));
        }
        if close {
            self.use_model = None;
        }
        if probe {
            self.begin_probe(ctx, model.name.clone());
        }
    }

    fn logs_page(&mut self, ui: &mut egui::Ui) {
        let mut clear = false;
        let mut reset = false;
        let mut export = false;
        let model_log = self.logs_ref.is_some();
        ui.horizontal(|ui| {
            if let Some(model) = self.logs_ref.clone() {
                ui.label(egui::RichText::new("模型日志").strong());
                ui.add(
                    egui::Label::new(egui::RichText::new(&model).monospace().weak().small()).wrap(),
                );
                if button(ui, "返回服务日志").clicked() {
                    self.logs_ref = None;
                    self.logs_since = None;
                    self.logs_search.clear();
                    self.logs_note.clear();
                    self.logs_at = None;
                    self.logs_busy = true;
                    spawn_logs(self.tx.clone(), ui.ctx().clone(), None, None);
                }
            } else {
                ui.label(egui::RichText::new("服务日志").strong());
            }
            ui.label(
                egui::RichText::new(if !model_log && self.logs_since.is_some() {
                    "仅显示清空后的新日志"
                } else {
                    "最近 300 行"
                })
                .weak()
                .small(),
            );
            ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                if button(ui, "另存为…").clicked() {
                    export = true;
                }
                if !model_log {
                    if button(ui, "清空").clicked() {
                        clear = true;
                    }
                    if self.logs_since.is_some() && button(ui, "最新 300 行").clicked() {
                        reset = true;
                    }
                }
            });
        });
        if !self.logs_note.is_empty() {
            ui.add_space(4.0);
            ui.label(egui::RichText::new(&self.logs_note).weak().small());
        }
        ui.add_space(6.0);
        // Log files/API payloads stay verbatim for support export. Only the UI
        // view abbreviates the current user's home prefix.
        let display_logs = display_text(&self.logs);
        let (_, total_lines, matched_lines) =
            log_lines_matching(&display_logs, &self.logs_search);
        let search_active = !self.logs_search.trim().is_empty();
        ui.horizontal(|ui| {
            let width = (ui.available_width() - 150.0).max(180.0);
            ui.add_sized(
                [width, 26.0],
                egui::TextEdit::singleline(&mut self.logs_search)
                    .hint_text("搜索日志内容")
                    .vertical_align(egui::Align::Center)
                    .margin(egui::Margin::symmetric(8, 3)),
            );
            if search_active && button(ui, "清除搜索").clicked() {
                self.logs_search.clear();
            }
            ui.label(
                egui::RichText::new(if search_active {
                    format!("匹配 {matched_lines} / {total_lines} 行")
                } else {
                    format!("{total_lines} 行")
                })
                .weak()
                .small(),
            );
        });
        if clear {
            self.logs.clear();
            self.logs_since = Some(now_epoch());
            self.logs_note = "已清空当前显示，仅显示之后的新日志。".into();
            // Do not reload the ring: new lines arrive over WebSocket.
            self.logs_at = Some(Instant::now());
        }
        if reset {
            self.logs_since = None;
            self.logs_note.clear();
            self.logs_at = None;
        }
        if export {
            let default_name = if self.logs_ref.is_some() {
                "model.log"
            } else {
                "flashserver.log"
            };
            if let Some(path) = export_log_path(default_name) {
                spawn_export_logs(
                    self.tx.clone(),
                    ui.ctx().clone(),
                    path,
                    self.logs_ref.clone(),
                );
            }
        }
        ui.add_space(8.0);
        let (visible_logs, _, _) = log_lines_matching(&display_logs, &self.logs_search);
        card_frame(ui)
            .inner_margin(egui::Margin::symmetric(12, 10))
            .show(ui, |ui| {
                ui.set_min_width(ui.available_width());
                ui.set_min_height(ui.available_height());
                egui::ScrollArea::vertical()
                    .auto_shrink([false, false])
                    .stick_to_bottom(true)
                    .show(ui, |ui| {
                        if search_active && visible_logs.is_empty() {
                            ui.label(egui::RichText::new("没有匹配的日志行").weak());
                        } else {
                            ui.add(
                                egui::Label::new(
                                    egui::RichText::new(&visible_logs).monospace().size(13.0),
                                )
                                .wrap(),
                            );
                        }
                    });
            });
    }

    fn settings_page(&mut self, ui: &mut egui::Ui) {
        egui::ScrollArea::vertical()
            .auto_shrink([false, false])
            .show(ui, |ui| {
                panel(ui, "服务", |ui| {
                    egui::Grid::new("service_rows")
                        .num_columns(2)
                        .spacing([18.0, 6.0])
                        .show(ui, |ui| {
                            kv(ui, "当前状态", if self.system.is_some() { "运行中" } else { "已停止" });
                            kv(
                                ui,
                                "开机启动",
                                autostart_text(self.autostart_state()),
                            );
                            kv(ui, "监听地址", api_addr());
                        });
                    ui.add_space(8.0);
                    let running = self.system.is_some();
                    let autostart = self.autostart_state().unwrap_or(false);
                    ui.horizontal(|ui| {
                        if running {
                            if danger_button(ui, "停止服务").clicked() {
                                self.dialog = Some(DialogState {
                                    title: "停止服务".into(),
                                    message: if cfg!(windows) && wsl_runtime_mode() && self.stop_wsl {
                                        "停止后正在启动/运行的模型会中断，并关闭 WSL 发行版。\n确定停止？".into()
                                    } else {
                                        "停止后正在启动/运行的模型会中断，已启动模型将不可用。\n确定停止？".into()
                                    },
                                    action: Pending::StopService,
                                });
                            }
                        } else if primary_button(ui, "启动服务").clicked() {
                            spawn_action(self.tx.clone(), ui.ctx().clone(), Action::Start);
                        }
                        ui.add_space(8.0);
                        if autostart {
                            if danger_button(ui, "禁用开机启动").clicked() {
                                self.dialog = Some(DialogState {
                                    title: "禁用开机启动".into(),
                                    message: "只取消开机启动，当前运行的服务不受影响。\n确定继续？".into(),
                                    action: Pending::DisableAutostart,
                                });
                            }
                        } else if button(ui, "启用开机启动").clicked() {
                            spawn_action(self.tx.clone(), ui.ctx().clone(), Action::EnableAutostart);
                        }
                    });
                    #[cfg(windows)]
                    if wsl_runtime_mode() {
                        if ui
                            .checkbox(&mut self.stop_wsl, "停止服务时同时关闭 WSL 发行版")
                            .changed()
                        {
                            self.persist_settings();
                        }
                    }
                });

                if cfg!(target_os = "linux") {
                    ui.add_space(10.0);
                    self.data_access_panel(ui);
                }

                #[cfg(windows)]
                if wsl_runtime_mode() {
                    ui.add_space(10.0);
                    let wsl_now = self
                        .system
                        .as_ref()
                        .map(|sys| {
                            let cpu = &sys["cpu"];
                            format!(
                                "当前 WSL：{} 线程 / {} 内存",
                                cpu["threads"].as_i64().unwrap_or(0),
                                fmt_bytes(cpu["mem_total_bytes"].as_f64().unwrap_or(0.0))
                            )
                        })
                        .unwrap_or_else(|| "服务未运行，无法读取当前 WSL 资源。".to_string());
                    let wsl_path = wslconfig_path()
                        .map(|p| p.display().to_string())
                        .unwrap_or_default();
                    let service_running = self.system.is_some();
                    let mut apply_wsl = false;
                    panel(ui, "WSL 资源", |ui| {
                        ui.label(
                            egui::RichText::new(format!(
                                "全局配置 {}（影响所有 WSL2 发行版）",
                                display_path(&wsl_path)
                            ))
                            .weak()
                            .small(),
                        );
                        ui.add_space(4.0);
                        egui::Grid::new("wsl_resource_rows")
                            .num_columns(2)
                            .spacing([14.0, 6.0])
                            .show(ui, |ui| {
                                ui.label("内存上限");
                                ui.add(
                                    egui::TextEdit::singleline(&mut self.wsl.memory)
                                        .hint_text("默认：物理内存 50%（如 16GB）")
                                        .desired_width(220.0),
                                );
                                ui.end_row();
                                ui.label("CPU 核心");
                                ui.add(
                                    egui::TextEdit::singleline(&mut self.wsl.processors)
                                        .hint_text("默认：全部逻辑处理器")
                                        .desired_width(220.0),
                                );
                                ui.end_row();
                                ui.label("Swap");
                                ui.add(
                                    egui::TextEdit::singleline(&mut self.wsl.swap)
                                        .hint_text("默认：内存的 25%（0 关闭）")
                                        .desired_width(220.0),
                                );
                                ui.end_row();
                                ui.label("自动回收内存");
                                ui.checkbox(
                                    &mut self.wsl.auto_memory_reclaim,
                                    "autoMemoryReclaim=gradual（空闲时把缓存还给 Windows）",
                                );
                                ui.end_row();
                                ui.label("防火墙端口");
                                ui.add(
                                    egui::TextEdit::singleline(&mut self.wsl_ports)
                                        .hint_text("留空 = 所有 TCP 端口；如 18000-18999")
                                        .desired_width(220.0),
                                );
                                ui.end_row();
                            });
                        ui.add_space(4.0);
                        ui.checkbox(
                            &mut self.wsl.mirrored,
                            "局域网访问（WSL 镜像网络，host=0.0.0.0 可通过本机 IP 访问）",
                        );
                        ui.label(
                            egui::RichText::new(if !self.wsl.mirrored {
                                "默认 NAT：模型只在 Windows 本机 localhost 可达；局域网访问请勾选上面的选项（公网还需 Public 规则和路由器映射）。"
                            } else if self.wsl_ports.trim().is_empty() {
                                "未设置端口范围：应用时会放行所有 TCP 端口（Private/Domain），仅建议在受信网络使用。"
                            } else {
                                "应用时会放行输入的 TCP 端口范围（Private/Domain）。"
                            })
                            .weak()
                            .small(),
                        );
                        ui.add_space(6.0);
                        ui.horizontal(|ui| {
                            if button(ui, "应用并重启 WSL").clicked() {
                                apply_wsl = true;
                            }
                            ui.label(egui::RichText::new(&wsl_now).weak().small());
                        });
                        ui.label(
                            egui::RichText::new(
                                "修改后需要重启 WSL 才生效；正在运行的模型会中断。留空表示使用 WSL 默认值。",
                            )
                            .weak()
                            .small(),
                        );
                    });
                    if apply_wsl {
                        if !valid_wsl_size(&self.wsl.memory)
                            || !valid_wsl_size(&self.wsl.swap)
                            || !valid_processors(&self.wsl.processors)
                            || !valid_firewall_ports(&self.wsl_ports)
                        {
                            self.op_note = Some((
                                "WSL 资源格式无效：内存/Swap 用 16GB / 8GB / 0，CPU 核心为 1-256，防火墙端口用 18000-18999 / 8000,8001".into(),
                                false,
                                Instant::now(),
                            ));
                        } else {
                            self.persist_settings();
                            if service_running {
                                self.wsl_pending = Some(self.wsl.clone());
                                self.wsl_pending_ports = self.wsl_ports.trim().to_string();
                                self.dialog = Some(DialogState {
                                    title: "重启 WSL".into(),
                                    message: "应用 WSL 资源/网络设置需要重启 WSL，正在运行的模型会中断。\n完成后 FlashServer 会自动启动。\n确定继续？".into(),
                                    action: Pending::ApplyWsl,
                                });
                            } else {
                                self.op_busy = Some("正在应用 WSL 配置…".into());
                                spawn_apply_wsl(
                                    self.tx.clone(),
                                    ui.ctx().clone(),
                                    self.wsl.clone(),
                                    false,
                                    self.wsl_ports.trim().to_string(),
                                );
                            }
                        }
                    }
                }

                ui.add_space(10.0);
                panel(ui, "下载源", |ui| {
                    let state = self.mirror_enabled;
                    let can_edit = self.system.is_some() && state.is_some() && !self.loading;
                    let mut checked = state.unwrap_or(false);
                    let changed = ui
                        .add_enabled_ui(can_edit, |ui| {
                            ui.checkbox(&mut checked, "使用国内镜像（pip / HuggingFace / ModelScope / GitHub）")
                        })
                        .inner
                        .changed();
                    if changed {
                        spawn_set_mirror(self.tx.clone(), ui.ctx().clone(), checked);
                    }
                    ui.label(
                        egui::RichText::new(
                            "pip 使用阿里云，HuggingFace 使用 hf-mirror，多来源权重优先 ModelScope，GitHub 使用 gh-proxy / Gitee；修改后新下载立即生效。",
                        )
                        .weak()
                        .small(),
                    );
                    if self.system.is_none() {
                        ui.label(
                            egui::RichText::new("服务未运行，无法读取或修改镜像设置。")
                                .weak()
                                .small(),
                        );
                    } else if self.loading {
                        ui.label(
                            egui::RichText::new("下载/启动进行中，完成后再修改镜像设置。")
                                .weak()
                                .small(),
                        );
                    } else if state.is_none() {
                        ui.label(egui::RichText::new("正在读取镜像设置…").weak().small());
                    }
                });

                ui.add_space(10.0);
                panel(ui, "调度", |ui| {
                    ui.horizontal(|ui| {
                        ui.label("空闲停止");
                        ui.add(
                            egui::TextEdit::singleline(&mut self.idle_stop_seconds)
                                .hint_text("600")
                                .desired_width(90.0),
                        );
                        ui.label(egui::RichText::new("秒（0 = 不自动停止）").weak().small());
                    });
                    ui.horizontal(|ui| {
                        ui.label("最大模型数");
                        ui.add(
                            egui::TextEdit::singleline(&mut self.max_loaded)
                                .hint_text("0")
                                .desired_width(90.0),
                        );
                        ui.label(egui::RichText::new("个（0 = 不限制）").weak().small());
                    });
                    if button(ui, "保存调度设置").clicked() {
                        match (
                            self.idle_stop_seconds.trim().parse::<u64>(),
                            self.max_loaded.trim().parse::<u32>(),
                        ) {
                            (Ok(seconds), Ok(maximum)) => spawn_patch_scheduler(
                                self.tx.clone(),
                                ui.ctx().clone(),
                                seconds,
                                maximum,
                            ),
                            (Err(_), _) => {
                                self.op_note = Some((
                                    "空闲停止请输入 0 或正整数秒".into(),
                                    false,
                                    Instant::now(),
                                ));
                            }
                            (_, Err(_)) => {
                                self.op_note = Some((
                                    "最大模型数请输入 0 或正整数".into(),
                                    false,
                                    Instant::now(),
                                ));
                            }
                        }
                    }
                    ui.label(
                        egui::RichText::new(
                            "空闲停止只停 resident，不删除 Bundle/权重/运行时；正在推理的模型会等请求结束。最大模型数是驻留数量上限，调小不会停止正在运行的模型，从下一次启动开始生效。",
                        )
                        .weak()
                        .small(),
                    );
                });

                ui.add_space(10.0);
                panel(ui, "存储", |ui| {
                    ui.horizontal(|ui| {
                        ui.label(
                            egui::RichText::new("共享缓存：下载缓存 / Python / uv 工具")
                                .weak()
                                .small(),
                        );
                        ui.with_layout(
                            egui::Layout::right_to_left(egui::Align::Center),
                            |ui| {
                                if danger_button(ui, "清理缓存…").clicked() {
                                    self.cache_dialog = true;
                                    self.cache_selected.clear();
                                    self.cache_selected.insert("cache".to_string());
                                }
                            },
                        );
                    });
                    if !self.storage_note.is_empty() {
                        ui.add_space(4.0);
                        ui.label(egui::RichText::new(&self.storage_note).weak().small());
                    }
                });

                ui.add_space(10.0);
                panel(ui, "外观", |ui| {
                    ui.horizontal(|ui| {
                        ui.label("主题");
                        let dark = self.dark;
                        if ui.selectable_label(dark, "深色").clicked() && !dark {
                            self.set_theme(ui.ctx(), true);
                        }
                        if ui.selectable_label(!dark, "浅色").clicked() && dark {
                            self.set_theme(ui.ctx(), false);
                        }
                        ui.label(egui::RichText::new("（Ctrl+T 快速切换）").weak().small());
                    });
                });

                ui.add_space(10.0);
                panel(ui, "关于", |ui| {
                    ui.label(format!("flashcli-desktop v{}", env!("CARGO_PKG_VERSION")));
                    ui.add_space(6.0);
                    ui.horizontal(|ui| {
                        if button(ui, "设备信息").clicked() {
                            self.device_info = Some(DeviceInfoState {
                                loading: true,
                                error: String::new(),
                                data: None,
                                ..Default::default()
                            });
                            spawn_device_info(self.tx.clone(), ui.ctx().clone());
                        }
                        if button(ui, "License 设置").clicked() {
                            self.license_dialog = Some(LicenseDialogState {
                                loading: true,
                                ..Default::default()
                            });
                            spawn_load_license_dialog(self.tx.clone(), ui.ctx().clone());
                        }
                        if button(ui, "API 文档").clicked() {
                            let _ = open_external(&format!("{}/docs", api_base()));
                        }
                        if button(ui, "本地控制台").clicked() {
                            let _ = open_external(&format!("{}/", api_base().trim_end_matches('/')));
                        }
                    });
                });
            });
    }

    /// First-run choice for the Linux desktop. The default is the whole home,
    /// read-write (product decision); the user can pick read-only, specific
    /// directories, or skip. The decision is stored so it asks once.
    fn show_data_access_onboarding(&mut self, ctx: &egui::Context) {
        if !cfg!(target_os = "linux")
            || self.data_access.asked
            || self.data_access_busy
            || self.system.is_none()
            || !api_is_local()
        {
            return;
        }
        let dark = ctx.style().visuals.dark_mode;
        let mut ignore_close = false;
        let mut apply = false;
        let mut skip = false;
        modal_backdrop(ctx, dark, &mut ignore_close);
        egui::Window::new("data_access_onboarding")
            .title_bar(false)
            .order(egui::Order::Foreground)
            .frame(dialog_frame(dark))
            .anchor(egui::Align2::CENTER_CENTER, [0.0, 0.0])
            .collapsible(false)
            .resizable(false)
            .max_width(dialog_max_width(ctx))
            .max_height(dialog_max_height(ctx))
            .constrain_to(ctx.screen_rect().shrink(16.0))
            .show(ctx, |ui| {
                ui.set_width(dialog_width(ui.ctx(), 620.0));
                ui.label(
                    egui::RichText::new("允许 FlashServer 访问你的文件？")
                        .size(16.0)
                        .strong(),
                );
                ui.add_space(6.0);
                ui.label(
                    egui::RichText::new(
                        "FlashServer 以独立的服务账户运行，默认读不到你的文件。选择授权范围后立即生效；之后可在 设置 → 数据访问 修改。",
                    )
                    .weak()
                    .small(),
                );
                ui.add_space(8.0);
                ui.separator();
                ui.add_space(8.0);

                let mut preset = self.data_access_preset;
                ui.radio_value(
                    &mut preset,
                    DataAccessPreset::HomeReadWrite,
                    "读写整个用户目录（默认）",
                );
                ui.radio_value(
                    &mut preset,
                    DataAccessPreset::HomeReadOnly,
                    "只读整个用户目录",
                );
                ui.radio_value(&mut preset, DataAccessPreset::Custom, "指定目录");
                ui.radio_value(&mut preset, DataAccessPreset::None, "暂不授权");
                if preset != self.data_access_preset {
                    self.data_access_preset = preset;
                    match preset {
                        DataAccessPreset::HomeReadWrite => {
                            self.data_access.grants.clear();
                            if let Some(grant) = home_grant(true) {
                                self.data_access.grants.push(grant);
                            }
                        }
                        DataAccessPreset::HomeReadOnly => {
                            self.data_access.grants.clear();
                            if let Some(grant) = home_grant(false) {
                                self.data_access.grants.push(grant);
                            }
                        }
                        DataAccessPreset::None => self.data_access.grants.clear(),
                        DataAccessPreset::Custom => {
                            if self.data_access.grants.is_empty() {
                                if let Some(grant) = home_grant(false) {
                                    self.data_access.grants.push(grant);
                                }
                            }
                        }
                    }
                }

                if preset != DataAccessPreset::None {
                    ui.add_space(8.0);
                    let mut edited = false;
                    let mut remove = None;
                    for (i, grant) in self.data_access.grants.iter_mut().enumerate() {
                        ui.horizontal(|ui| {
                            ui.add(
                                egui::Label::new(egui::RichText::new(&grant.path).monospace())
                                    .truncate(),
                            );
                            if ui.checkbox(&mut grant.write, "可写").changed() {
                                edited = true;
                            }
                            if button(ui, "移除").clicked() {
                                remove = Some(i);
                            }
                        });
                    }
                    if let Some(i) = remove {
                        self.data_access.grants.remove(i);
                        edited = true;
                    }
                    if button(ui, "添加目录…").clicked() {
                        if let Some(dir) = rfd::FileDialog::new().pick_folder() {
                            let path = data_access::normalize_path(&dir.display().to_string())
                                .map(|p| p.display().to_string())
                                .unwrap_or_else(|| dir.display().to_string());
                            if !self.data_access.grants.iter().any(|g| g.path == path) {
                                self.data_access.grants.push(data_access::Grant {
                                    path,
                                    write: false,
                                });
                                edited = true;
                            }
                        }
                    }
                    if edited {
                        self.data_access_preset = DataAccessPreset::Custom;
                    }
                }

                ui.add_space(8.0);
                ui.label(
                    egui::RichText::new(
                        "读写授权允许模型创建、修改和删除这些文件（包括隐藏配置）；建议只授权模型/数据目录。",
                    )
                    .color(egui::Color32::from_rgb(215, 150, 60))
                    .small(),
                );
                ui.add_space(10.0);
                ui.separator();
                ui.add_space(10.0);
                ui.horizontal(|ui| {
                    if button(ui, "稍后设置").clicked() {
                        skip = true;
                    }
                    ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                        if primary_button(ui, "保存并授权").clicked() {
                            apply = true;
                        }
                    });
                });
            });

        if skip {
            self.data_access.asked = true;
            // An upgraded profile that already has grants keeps them; a fresh
            // profile clears the prefilled default.
            if self.data_access.applied.is_empty() {
                self.data_access.enabled = false;
                self.data_access.grants.clear();
            } else {
                self.data_access.enabled = true;
            }
            self.persist_settings();
        }
        if apply {
            self.data_access.asked = true;
            self.data_access.enabled = !self.data_access.grants.is_empty();
            self.persist_settings();
            if self.data_access.grants.is_empty() {
                return;
            }
            self.data_access_busy = true;
            self.data_access_note = None;
            spawn_data_access(
                self.tx.clone(),
                ctx.clone(),
                self.data_access.grants.clone(),
                self.data_access.applied.clone(),
            );
        }
    }

    /// Linux only: grant the runtime service account ACL access to local
    /// directories. Only the file owner can write an ACL, so the desktop runs
    /// `setfacl` as the signed-in user and verifies the result with the daemon.
    fn data_access_panel(&mut self, ui: &mut egui::Ui) {
        // The Windows desktop talks to a WSL runtime, where ACLs on the Windows
        // filesystem do not apply; the feature is local Linux only.
        if !cfg!(target_os = "linux") {
            return;
        }
        if !api_is_local() {
            panel(ui, "数据访问", |ui| {
                ui.label(
                    egui::RichText::new(
                        "当前连接的是远程 FlashServer。数据访问授权只在同一台机器上可用，请在运行 FlashServer 的本机桌面中授权。",
                    )
                    .weak()
                    .small(),
                );
            });
            return;
        }
        panel(ui, "数据访问", |ui| {
            ui.label(
                egui::RichText::new(
                    "FlashServer 以独立的服务账户运行，默认读不到你的文件。勾选后默认授权整个用户目录（读写），可移除后改为单个/多个目录并调整只读/读写；授权后运行在 FlashServer 上的模型可以访问这些文件。",
                )
                .weak()
                .small(),
            );
            ui.add_space(6.0);

            let mut dirty = false;
            let mut enabled = self.data_access.enabled;
            let toggle_busy = self.data_access_busy;
            let toggled = ui
                .add_enabled_ui(!toggle_busy, |ui| {
                    ui.checkbox(&mut enabled, "允许 FlashServer 访问我的文件")
                })
                .inner
                .changed();
            if toggled {
                let home = data_access::home_dir();
                self.data_access.set_enabled(enabled, home.as_deref());
                self.data_access.asked = true;
                dirty = true;
                self.data_access_note = None;
                self.data_access_busy = true;
                if enabled {
                    // Checking the box authorizes immediately; later edits use
                    // the apply button.
                    spawn_data_access(
                        self.tx.clone(),
                        ui.ctx().clone(),
                        self.data_access.grants.clone(),
                        self.data_access.applied.clone(),
                    );
                } else {
                    let applied = self.data_access.applied.clone();
                    self.data_access_checks.clear();
                    spawn_data_access(self.tx.clone(), ui.ctx().clone(), Vec::new(), applied);
                }
            }

            if self.data_access.enabled {
                ui.add_space(6.0);
                let mut remove = None;
                for (i, grant) in self.data_access.grants.iter_mut().enumerate() {
                    ui.horizontal(|ui| {
                        ui.add(
                            egui::Label::new(egui::RichText::new(&grant.path).monospace())
                                .truncate(),
                        );
                        if ui
                            .checkbox(&mut grant.write, "允许写入（读写）")
                            .on_hover_text("勾选后模型可以创建、修改、删除该目录下的文件；默认只读。")
                            .changed()
                        {
                            dirty = true;
                        }
                        if button(ui, "移除").clicked() {
                            remove = Some(i);
                        }
                    });
                }
                if let Some(i) = remove {
                    self.data_access.grants.remove(i);
                    dirty = true;
                }
                ui.add_space(4.0);
                ui.horizontal(|ui| {
                    if button(ui, "添加目录…").clicked() {
                        if let Some(dir) = rfd::FileDialog::new().pick_folder() {
                            let path = data_access::normalize_path(&dir.display().to_string())
                                .map(|p| p.display().to_string())
                                .unwrap_or_else(|| dir.display().to_string());
                            if !self.data_access.grants.iter().any(|g| g.path == path) {
                                self.data_access.grants.push(data_access::Grant {
                                    path,
                                    write: false,
                                });
                                dirty = true;
                            }
                        }
                    }
                    let busy = self.data_access_busy;
                    ui.add_enabled_ui(!busy, |ui| {
                        if primary_button(ui, "应用授权").clicked() && !busy {
                            self.data_access_busy = true;
                            self.data_access_note = None;
                            spawn_data_access(
                                self.tx.clone(),
                                ui.ctx().clone(),
                                self.data_access.grants.clone(),
                                self.data_access.applied.clone(),
                            );
                        }
                        if button(ui, "重新检查").clicked()
                            && !busy
                            && !self.data_access.applied.is_empty()
                        {
                            self.data_access_busy = true;
                            let applied = self.data_access.applied.clone();
                            spawn_data_access(
                                self.tx.clone(),
                                ui.ctx().clone(),
                                applied.clone(),
                                applied,
                            );
                        }
                    });
                });
                ui.label(
                    egui::RichText::new(format!(
                        "运行时账户：{}。只读授权不会让模型修改文件；需要写回时再勾选“允许写入”。",
                        self.data_access_service_user
                    ))
                    .weak()
                    .small(),
                );
            }

            if self.data_access_busy {
                ui.horizontal(|ui| {
                    ui.spinner();
                    ui.label("正在应用授权…（目录较大时可能需要几秒）");
                });
            }
            if let Some((note, ok, at)) = &self.data_access_note {
                if at.elapsed() < Duration::from_secs(30) {
                    let color = if *ok {
                        egui::Color32::from_rgb(80, 170, 90)
                    } else {
                        egui::Color32::from_rgb(200, 80, 80)
                    };
                    ui.label(egui::RichText::new(note).color(color).small());
                }
            }
            if !self.data_access.applied.is_empty()
                && !self.data_access.enabled
                && !self.data_access_busy
            {
                ui.horizontal(|ui| {
                    ui.label(
                        egui::RichText::new("上次撤销未完成：运行时仍可访问已授权目录。")
                            .color(egui::Color32::from_rgb(200, 80, 80))
                            .small(),
                    );
                    if button(ui, "重试撤销").clicked() {
                        self.data_access_busy = true;
                        spawn_data_access(
                            self.tx.clone(),
                            ui.ctx().clone(),
                            Vec::new(),
                            self.data_access.applied.clone(),
                        );
                    }
                });
            }
            if !self.data_access.applied.is_empty() {
                ui.add_space(4.0);
                for (path, check) in &self.data_access_checks {
                    let text = if check.readable {
                        format!(
                            "✓ {}（{}{}）",
                            path,
                            if check.is_dir { "目录" } else { "文件" },
                            if check.writable { "，读写" } else { "，只读" }
                        )
                    } else if check.reason.is_empty() {
                        format!("✗ {path}：不可读")
                    } else {
                        format!("✗ {path}：{}", check.reason)
                    };
                    ui.label(egui::RichText::new(text).weak().small());
                }
            }

            if dirty {
                self.persist_settings();
            }

            // Verify the persisted grants once when the settings page opens.
            if !self.data_access_loaded {
                self.data_access_loaded = true;
                spawn_access_capabilities(self.tx.clone(), ui.ctx().clone());
                if !self.data_access.applied.is_empty() && !self.data_access_busy {
                    self.data_access_busy = true;
                    spawn_data_access(
                        self.tx.clone(),
                        ui.ctx().clone(),
                        self.data_access.applied.clone(),
                        self.data_access.applied.clone(),
                    );
                }
            }
        });
    }

    fn set_theme(&mut self, ctx: &egui::Context, dark: bool) {
        if self.dark != dark {
            self.dark = dark;
            apply_theme(ctx, dark);
            self.persist_settings();
        }
    }

    /// Write the client-side preferences (never app/model/install state).
    fn persist_settings(&self) {
        save_settings(&Settings {
            dark: self.dark,
            wsl_ports: self.wsl_ports.clone(),
            stop_wsl: self.stop_wsl,
            data_access: self.data_access.clone(),
        });
    }

    fn show_device_info_dialog(&mut self, ctx: &egui::Context) {
        let Some(state) = self.device_info.clone() else {
            return;
        };
        let dark = ctx.style().visuals.dark_mode;
        let mut close = false;
        let mut reload = false;
        let mut preview_start = false;
        let mut confirm_refresh = false;
        let mut cancel_refresh = false;
        modal_backdrop(ctx, dark, &mut close);
        egui::Window::new("device_info_dialog")
            .title_bar(false)
            .order(egui::Order::Foreground)
            .frame(dialog_frame(dark))
            .anchor(egui::Align2::CENTER_CENTER, [0.0, 0.0])
            .collapsible(false)
            .resizable(false)
            .max_width(dialog_max_width(ctx))
            .max_height(dialog_max_height(ctx))
            .constrain_to(ctx.screen_rect().shrink(16.0))
            .show(ctx, |ui| {
                ui.set_width(dialog_width(ui.ctx(), 680.0));
                ui.horizontal(|ui| {
                    ui.label(egui::RichText::new("设备信息").size(16.0).strong());
                    ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                        if close_button(ui).clicked() {
                            close = true;
                        }
                    });
                });
                ui.add_space(6.0);
                if state.loading {
                    ui.horizontal(|ui| {
                        busy_spinner(ui, 14.0);
                        ui.label("正在读取设备信息…");
                    });
                } else if !state.error.is_empty() {
                    ui.colored_label(red(ui), &state.error);
                    if button(ui, "重试").clicked() {
                        reload = true;
                    }
                } else if let Some(data) = &state.data {
                    let text = |key: &str| data[key].as_str().unwrap_or("").to_string();
                    let section = |ui: &mut egui::Ui, title: &str| {
                        ui.add_space(10.0);
                        ui.label(egui::RichText::new(title).small().strong().weak());
                        ui.add_space(4.0);
                    };

                    section(ui, "设备身份");
                    egui::Grid::new("device-info-identity")
                        .num_columns(2)
                        .spacing([16.0, 5.0])
                        .show(ui, |ui| {
                            ui.label(egui::RichText::new("device_id").weak());
                            ui.horizontal(|ui| {
                                ui.add(
                                    egui::Label::new(
                                        egui::RichText::new(text("device_id"))
                                            .monospace()
                                            .size(12.5),
                                    )
                                    .wrap(),
                                );
                                let id = text("device_id");
                                if !id.is_empty() {
                                    copy_button(ui, "copy-device-id", "复制", &id, "复制 device_id");
                                }
                            });
                            ui.end_row();
                            kv(ui, "来源", &text("device_id_source"));
                            if !text("device_id_origin").is_empty() {
                                kv(ui, "原始来源", &text("device_id_origin"));
                            }
                            kv(ui, "类型", &text("device_kind"));
                            kv(ui, "gpu_model", &text("gpu_model"));
                            ui.end_row();
                        });

                    section(ui, "FlashHub 上报");
                    let report = &data["flashhub_report"];
                    egui::Grid::new("device-info-report")
                        .num_columns(2)
                        .spacing([16.0, 5.0])
                        .show(ui, |ui| {
                            kv(
                                ui,
                                "gpu_model",
                                report["gpu_model"].as_str().unwrap_or("-"),
                            );
                            kv(
                                ui,
                                "device_name",
                                report["device_name"].as_str().unwrap_or("-"),
                            );
                            kv(
                                ui,
                                "cli_version",
                                report["cli_version"].as_str().unwrap_or("-"),
                            );
                            if let Some(license) = report["license_code"]
                                .as_str()
                                .filter(|s| !s.is_empty())
                            {
                                kv(ui, "License 码", license);
                            }
                            if let Some(hardware) = report["hardware"].as_object() {
                                kv(
                                    ui,
                                    "硬件厂商",
                                    hardware
                                        .get("vendor")
                                        .and_then(|v| v.as_str())
                                        .unwrap_or("-"),
                                );
                                kv(
                                    ui,
                                    "硬件型号",
                                    hardware
                                        .get("model")
                                        .and_then(|v| v.as_str())
                                        .unwrap_or("-"),
                                );
                                if let Some(serial) = hardware
                                    .get("serial")
                                    .and_then(|v| v.as_str())
                                    .filter(|s| !s.is_empty())
                                {
                                    kv(ui, "序列号", serial);
                                }
                            }
                        });

                    section(ui, "运行环境");
                    egui::Grid::new("device-info-host")
                        .num_columns(2)
                        .spacing([16.0, 5.0])
                        .show(ui, |ui| {
                            kv(ui, "主机名", &text("hostname"));
                            kv(
                                ui,
                                "系统",
                                &format!("{} / {}", text("os"), text("arch")),
                            );
                            kv(ui, "内核", &text("kernel"));
                            kv(
                                ui,
                                "WSL",
                                if data["wsl"].as_bool().unwrap_or(false) {
                                    "是"
                                } else {
                                    "否"
                                },
                            );
                            kv(ui, "flashserver", &text("version"));
                        });
                }
                if state.refresh_busy {
                    ui.add_space(8.0);
                    ui.horizontal(|ui| {
                        busy_spinner(ui, 14.0);
                        ui.label("正在刷新设备 ID 并重启服务…");
                    });
                } else if state.refresh_checking {
                    ui.add_space(8.0);
                    ui.horizontal(|ui| {
                        busy_spinner(ui, 14.0);
                        ui.label("正在检查设备 ID 变化…");
                    });
                } else if state.confirm_refresh {
                    ui.add_space(8.0);
                    ui.colored_label(
                        red(ui),
                        "检测到当前环境与记录的设备 ID 不一致。刷新后会生成新的 FlashHub 设备身份：\n• 可能需要重新绑定 License；\n• 旧模型缓存会进入旧设备缓存，需重新加载/同步或清理；\n• FlashServer 服务会重启（仅重启目标服务，不重启 WSL 发行版）。\n确定刷新？",
                    );
                    ui.horizontal(|ui| {
                        if danger_button(ui, "确认刷新设备 ID").clicked() {
                            confirm_refresh = true;
                        }
                        if button(ui, "取消").clicked() {
                            cancel_refresh = true;
                        }
                    });
                }
                if !state.note.is_empty() {
                    ui.add_space(6.0);
                    ui.label(egui::RichText::new(&state.note).weak().small());
                }
                ui.add_space(12.0);
                ui.separator();
                ui.add_space(10.0);
                ui.horizontal(|ui| {
                    if button(ui, "刷新").clicked() {
                        reload = true;
                    }
                    if button(ui, "关闭").clicked() {
                        close = true;
                    }
                    if state.data.is_some()
                        && !state.refresh_busy
                        && !state.refresh_checking
                        && ui
                            .add_enabled_ui(!state.confirm_refresh, |ui| {
                                button(ui, "刷新设备 ID")
                            })
                            .inner
                            .clicked()
                    {
                        preview_start = true;
                    }
                    if let Some(data) = &state.data {
                        let pretty = serde_json::to_string_pretty(data).unwrap_or_default();
                        if !pretty.is_empty() {
                            copy_button_sized(
                                ui,
                                "copy-device-info-json",
                                "复制全部",
                                &pretty,
                                "复制完整设备信息 JSON",
                                false,
                            );
                        }
                    }
                    ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                        ui.label(
                            egui::RichText::new("device_id 仅用于本机诊断，不会发送给模型请求")
                                .weak()
                                .small(),
                        );
                    });
                });
            });
        if preview_start {
            if let Some(state) = self.device_info.as_mut() {
                state.refresh_checking = true;
                state.confirm_refresh = false;
                state.error.clear();
                state.note.clear();
            }
            spawn_preview_device_refresh(self.tx.clone(), ctx.clone());
        }
        if cancel_refresh {
            if let Some(state) = self.device_info.as_mut() {
                state.confirm_refresh = false;
                state.note.clear();
            }
        }
        if confirm_refresh {
            let previous_id = self
                .device_info
                .as_ref()
                .and_then(|state| state.data.as_ref())
                .and_then(|data| data["device_id"].as_str())
                .unwrap_or("")
                .to_string();
            if let Some(state) = self.device_info.as_mut() {
                state.confirm_refresh = false;
                state.refresh_busy = true;
                state.error.clear();
                state.note.clear();
            }
            spawn_refresh_device_id(self.tx.clone(), ctx.clone(), previous_id);
        }
        if reload {
            self.device_info = Some(DeviceInfoState {
                loading: true,
                error: String::new(),
                data: None,
                ..Default::default()
            });
            spawn_device_info(self.tx.clone(), ctx.clone());
        }
        if close {
            self.device_info = None;
        }
    }

    fn show_license_dialog(&mut self, ctx: &egui::Context) {
        let Some(mut state) = self.license_dialog.clone() else {
            return;
        };
        let dark = ctx.style().visuals.dark_mode;
        let mut close = false;
        let mut reload = false;
        let mut save_requested: Option<String> = None;
        let mut clear_requested = false;
        modal_backdrop(ctx, dark, &mut close);
        egui::Window::new("license_dialog")
            .title_bar(false)
            .order(egui::Order::Foreground)
            .frame(dialog_frame(dark))
            .anchor(egui::Align2::CENTER_CENTER, [0.0, 0.0])
            .collapsible(false)
            .resizable(false)
            .max_width(dialog_max_width(ctx))
            .max_height(dialog_max_height(ctx))
            .constrain_to(ctx.screen_rect().shrink(16.0))
            .show(ctx, |ui| {
                ui.set_width(dialog_width(ui.ctx(), 620.0));
                ui.horizontal(|ui| {
                    ui.label(egui::RichText::new("License 设置").size(16.0).strong());
                    ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                        if close_button(ui).clicked() {
                            close = true;
                        }
                    });
                });
                ui.add_space(6.0);
                ui.label(
                    egui::RichText::new(
                        "License 码由 FlashHub 运行时分组在「License 生成与管理」中生成，一码一机；保存后立即重新上报设备信息并优先绑定到该 License 所属分组。",
                    )
                    .weak()
                    .small(),
                );
                ui.add_space(8.0);
                if state.loading {
                    ui.horizontal(|ui| {
                        busy_spinner(ui, 14.0);
                        ui.label("正在读取当前 License…");
                    });
                } else if !state.error.is_empty() {
                    ui.colored_label(red(ui), &state.error);
                    if button(ui, "重试").clicked() {
                        reload = true;
                    }
                } else {
                    ui.label(egui::RichText::new("当前 License").small().strong().weak());
                    ui.add_space(4.0);
                    if state.license_code.is_empty() {
                        ui.label(egui::RichText::new("未设置").weak());
                    } else {
                        ui.horizontal_wrapped(|ui| {
                            ui.add(
                                egui::Label::new(
                                    egui::RichText::new(&state.license_code)
                                        .monospace()
                                        .size(12.5),
                                )
                                .selectable(true)
                                .wrap(),
                            );
                            copy_button(
                                ui,
                                "copy-license-code",
                                "复制",
                                &state.license_code,
                                "复制完整 License 码",
                            );
                        });
                    }
                    ui.add_space(10.0);
                    ui.separator();
                    ui.add_space(8.0);
                    ui.label(
                        egui::RichText::new("设置新 License")
                            .small()
                            .strong()
                            .weak(),
                    );
                    ui.add_space(4.0);
                    let can_edit = !state.saving;
                    ui.add_enabled(
                        can_edit,
                        egui::TextEdit::singleline(&mut state.input)
                            .hint_text("FH-XXXX-XXXX-XXXX-XXXX")
                            .desired_width(360.0),
                    );
                    ui.add_space(6.0);
                    let new_code = state.input.trim().to_string();
                    ui.horizontal(|ui| {
                        if ui
                            .add_enabled(
                                can_edit && !new_code.is_empty(),
                                egui::Button::new("保存并上报"),
                            )
                            .clicked()
                        {
                            save_requested = Some(new_code.clone());
                        }
                        if !state.license_code.is_empty()
                            && ui
                                .add_enabled(can_edit, egui::Button::new("清除 License"))
                                .clicked()
                        {
                            clear_requested = true;
                        }
                        if state.saving {
                            busy_spinner(ui, 14.0);
                            ui.label("正在保存…");
                        }
                    });
                    if let Some((message, ok)) = &state.note {
                        ui.add_space(4.0);
                        ui.colored_label(if *ok { green(ui) } else { red(ui) }, message);
                    }
                }
                ui.add_space(12.0);
                ui.separator();
                ui.add_space(10.0);
                ui.horizontal(|ui| {
                    if button(ui, "刷新").clicked() {
                        reload = true;
                    }
                    if button(ui, "关闭").clicked() {
                        close = true;
                    }
                });
            });
        if reload {
            self.license_dialog = Some(LicenseDialogState {
                loading: true,
                ..Default::default()
            });
            spawn_load_license_dialog(self.tx.clone(), ctx.clone());
            return;
        }
        if let Some(code) = save_requested {
            state.saving = true;
            state.note = None;
            spawn_set_license_code(self.tx.clone(), ctx.clone(), code);
        } else if clear_requested {
            state.saving = true;
            state.note = None;
            spawn_set_license_code(self.tx.clone(), ctx.clone(), String::new());
        }
        if close {
            self.license_dialog = None;
        } else {
            self.license_dialog = Some(state);
        }
    }

    fn show_cache_dialog(&mut self, ctx: &egui::Context) {
        if !self.cache_dialog || self.dialog.is_some() || self.model_detail.is_some() {
            return;
        }
        let dark = ctx.style().visuals.dark_mode;
        let targets = [(
            "cache",
            "共享缓存",
            "下载缓存 / Python 基础解释器 / uv 工具 / 旧设备模型缓存；清理后下次加载会重新下载",
            "~/.flashcli/{cache,python,tools} + 旧设备 bundles/models/runtimes",
        )];
        let mut selected = self.cache_selected.clone();
        let mut close = false;
        let mut confirm = false;
        modal_backdrop(ctx, dark, &mut close);
        egui::Window::new("cache_clean_dialog")
            .title_bar(false)
            .order(egui::Order::Foreground)
            .frame(dialog_frame(dark))
            .anchor(egui::Align2::CENTER_CENTER, [0.0, 0.0])
            .collapsible(false)
            .resizable(false)
            .max_width(dialog_max_width(ctx))
            .max_height(dialog_max_height(ctx))
            .constrain_to(ctx.screen_rect().shrink(16.0))
            .show(ctx, |ui| {
                ui.set_width(dialog_width(ui.ctx(), 540.0));
                ui.horizontal(|ui| {
                    ui.label(egui::RichText::new("清理缓存").size(16.0).strong());
                    ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                        if close_button(ui).clicked() {
                            close = true;
                        }
                    });
                });
                ui.add_space(8.0);
                ui.separator();
                ui.add_space(12.0);
                ui.label("选择要删除的共享缓存：");
                ui.add_space(6.0);
                for &(key, label, description, path) in &targets {
                    let size = if key == "cache" {
                        cache_target_bytes(&self.storage_sizes)
                    } else {
                        self.storage_sizes.get(key).copied().unwrap_or(0.0)
                    };
                    let mut checked = selected.contains(key);
                    ui.horizontal(|ui| {
                        let response = ui.add(egui::Checkbox::new(&mut checked, ""));
                        if response.changed() {
                            if checked {
                                selected.insert(key.to_string());
                            } else {
                                selected.remove(key);
                            }
                        }
                        ui.label(egui::RichText::new(label).strong())
                            .on_hover_text(format!("路径: {path}"));
                        ui.label(egui::RichText::new(description).weak().small());
                        ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                            ui.label(fmt_bytes(size));
                        });
                    });
                }
                ui.add_space(10.0);
                ui.separator();
                ui.add_space(10.0);
                let total: f64 = targets
                    .iter()
                    .filter(|(key, _, _, _)| selected.contains(*key))
                    .map(|(key, _, _, _)| self.storage_sizes.get(*key).copied().unwrap_or(0.0))
                    .sum();
                ui.label(egui::RichText::new(format!("将释放约 {}", fmt_bytes(total))).strong());
                ui.label(
                    egui::RichText::new(
                        "模型 Bundle/权重/运行时不受影响；共享缓存与运行时可能通过硬链接共享文件，实际释放量可能小于显示值。清理后下次加载会重新下载缓存。",
                    )
                    .weak()
                    .small(),
                );
                ui.add_space(12.0);
                ui.separator();
                ui.add_space(10.0);
                ui.horizontal(|ui| {
                    ui.add_space((ui.available_width() - 200.0).max(0.0));
                    if button(ui, "取消").clicked() {
                        close = true;
                    }
                    ui.add_space(8.0);
                    let enabled = !selected.is_empty();
                    let response = ui
                        .add_enabled_ui(enabled, |ui| destructive_button(ui, "清理"))
                        .inner;
                    if response.clicked() {
                        confirm = true;
                    }
                });
            });
        self.cache_selected = selected;
        if close {
            self.cache_dialog = false;
        }
        if confirm && !self.cache_selected.is_empty() {
            let targets: Vec<String> = self.cache_selected.iter().cloned().collect();
            self.cache_dialog = false;
            self.storage_note.clear();
            spawn_storage_clean(self.tx.clone(), ctx.clone(), targets);
        }
    }

    fn show_busy_overlay(&self, ctx: &egui::Context) {
        let Some(label) = &self.op_busy else {
            return;
        };
        let dark = ctx.style().visuals.dark_mode;
        let mut ignored = false;
        modal_backdrop(ctx, dark, &mut ignored);
        egui::Window::new("busy_overlay")
            .title_bar(false)
            .order(egui::Order::Foreground)
            .frame(dialog_frame(dark))
            .anchor(egui::Align2::CENTER_CENTER, [0.0, 0.0])
            .collapsible(false)
            .resizable(false)
            .max_width(dialog_max_width(ctx))
            .max_height(dialog_max_height(ctx))
            .constrain_to(ctx.screen_rect().shrink(16.0))
            .show(ctx, |ui| {
                ui.set_width(dialog_width(ui.ctx(), 300.0));
                ui.horizontal(|ui| {
                    busy_spinner(ui, 18.0);
                    ui.label(egui::RichText::new(label).size(14.0));
                });
            });
    }

    fn show_toast(&self, ctx: &egui::Context) {
        let Some((message, ok, at)) = &self.op_note else {
            return;
        };
        if at.elapsed() > Duration::from_secs(4) {
            return;
        }
        let dark = ctx.style().visuals.dark_mode;
        let color = if *ok {
            if dark {
                egui::Color32::from_rgb(78, 201, 176)
            } else {
                egui::Color32::from_rgb(16, 124, 16)
            }
        } else if dark {
            egui::Color32::from_rgb(244, 135, 113)
        } else {
            egui::Color32::from_rgb(196, 43, 28)
        };
        let font = egui::FontId::proportional(13.0);
        let text_width =
            ctx.fonts(|fonts| fonts.layout_no_wrap(message.clone(), font, color).size().x);
        let max_width = (ctx.screen_rect().width() - 96.0).min(720.0).max(180.0);
        let width = (text_width + 4.0).clamp(180.0, max_width);
        egui::Area::new(egui::Id::new("op_toast"))
            .order(egui::Order::Foreground)
            .anchor(egui::Align2::CENTER_BOTTOM, [0.0, -24.0])
            .interactable(false)
            .show(ctx, |ui| {
                ui.set_max_width(width);
                egui::Frame::NONE
                    .fill(card_fill_dark(dark))
                    .stroke(card_stroke_dark(dark))
                    .corner_radius(6)
                    .inner_margin(egui::Margin::symmetric(14, 8))
                    .show(ui, |ui| {
                        ui.set_width(width);
                        ui.add(
                            egui::Label::new(egui::RichText::new(message).color(color).size(13.0))
                                .wrap(),
                        );
                    });
            });
    }

    /// Confirm an application install. A shell install command only runs when
    /// the user explicitly picks "运行脚本并安装"; the daemon never decides.
    fn show_app_setup_dialog(&mut self, ctx: &egui::Context) {
        let Some(prompt) = self.app_setup.clone() else {
            return;
        };
        let dark = ctx.style().visuals.dark_mode;
        let mut close = false;
        let mut configure_with: Option<Vec<String>> = None;
        let mut checked: Vec<bool> = prompt.scripts.iter().map(|(_, c)| *c).collect();
        modal_backdrop(ctx, dark, &mut close);
        egui::Window::new("app_setup_dialog")
            .title_bar(false)
            .order(egui::Order::Foreground)
            .frame(dialog_frame(dark))
            .anchor(egui::Align2::CENTER_CENTER, [0.0, 0.0])
            .collapsible(false)
            .resizable(false)
            .max_width(dialog_max_width(ctx))
            .max_height(dialog_max_height(ctx))
            .constrain_to(ctx.screen_rect().shrink(16.0))
            .show(ctx, |ui| {
                ui.set_width(dialog_width(ui.ctx(), 560.0));
                ui.horizontal(|ui| {
                    ui.label(
                        egui::RichText::new(if prompt.rerun {
                            "重新配置应用"
                        } else {
                            "配置应用"
                        })
                        .size(16.0)
                        .strong(),
                    );
                    ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                        if close_button(ui).clicked() {
                            close = true;
                        }
                    });
                });
                ui.add_space(8.0);
                ui.separator();
                ui.add_space(12.0);
                ui.label(
                    egui::RichText::new(format!("{} {}", prompt.display_name, prompt.version))
                        .strong(),
                );
                ui.add_space(4.0);
                ui.label(
                    egui::RichText::new(if prompt.rerun {
                        "确认后将按顺序重新执行所选的配置脚本，使配置与当前接入地址一致。"
                    } else {
                        "该应用声明了配置脚本：模型准备完成后会按顺序执行。每次安装/配置都需要确认。"
                    })
                    .small()
                    .weak(),
                );
                ui.add_space(8.0);
                for (i, (script, _)) in prompt.scripts.iter().enumerate() {
                    let hash = if script.sha256.len() > 12 {
                        &script.sha256[..12]
                    } else {
                        script.sha256.as_str()
                    };
                    ui.checkbox(
                        &mut checked[i],
                        format!("{}  {}  (sha256 {}…)", script.key, script.url, hash),
                    );
                }
                ui.add_space(8.0);
                ui.label(
                    egui::RichText::new(
                        "脚本会先下载并校验 sha256，再以当前用户权限执行；失败会写入日志并停止后续脚本。",
                    )
                    .weak()
                    .small(),
                );
                ui.add_space(14.0);
                ui.separator();
                ui.add_space(10.0);
                ui.horizontal(|ui| {
                    ui.add_space((ui.available_width() - 360.0).max(0.0));
                    if button(ui, "取消").clicked() {
                        close = true;
                    }
                    if !prompt.rerun {
                        ui.add_space(8.0);
                        if button(ui, "跳过脚本并继续").clicked() {
                            configure_with = Some(Vec::new());
                        }
                    }
                    ui.add_space(8.0);
                    if ui
                        .add(
                            egui::Button::new(
                                egui::RichText::new(if prompt.rerun {
                                    "执行配置"
                                } else {
                                    "执行并继续"
                                })
                                .color(egui::Color32::WHITE),
                            )
                            .fill(ui.visuals().widgets.active.bg_fill)
                            .min_size(egui::vec2(BUTTON_MIN_SIZE[0], BUTTON_MIN_SIZE[1])),
                        )
                        .clicked()
                    {
                        let keys = prompt
                            .scripts
                            .iter()
                            .zip(&checked)
                            .filter(|(_, run)| **run)
                            .map(|((script, _), _)| script.key.clone())
                            .collect();
                        configure_with = Some(keys);
                    }
                });
            });
        if let Some(p) = self.app_setup.as_mut() {
            for (i, (_, run)) in p.scripts.iter_mut().enumerate() {
                *run = checked.get(i).copied().unwrap_or(true);
            }
        }
        if close {
            self.app_setup = None;
        }
        if let Some(keys) = configure_with {
            self.app_setup = None;
            self.set_app_local_state(&prompt.name, &prompt.version, "configuring");
            spawn_app_action(
                self.tx.clone(),
                ctx.clone(),
                prompt.name,
                prompt.version,
                "setup",
                keys,
            );
        }
    }

    fn show_app_install_dialog(&mut self, ctx: &egui::Context) {
        let Some(prompt) = self.app_install.clone() else {
            return;
        };
        let dark = ctx.style().visuals.dark_mode;
        let danger = egui::Color32::from_rgb(176, 54, 48);
        let shell_command = prompt
            .command
            .as_deref()
            .filter(|c| !is_url_command(c))
            .map(|c| c.to_string());
        let url_command = prompt
            .command
            .as_deref()
            .filter(|c| is_url_command(c))
            .map(|c| c.to_string());
        let installer = url_command.as_deref().map(installer_kind);
        let mut close = false;
        let mut choice: Option<AppInstallAction> = None;
        modal_backdrop(ctx, dark, &mut close);
        egui::Window::new("app_install_dialog")
            .title_bar(false)
            .order(egui::Order::Foreground)
            .frame(dialog_frame(dark))
            .anchor(egui::Align2::CENTER_CENTER, [0.0, 0.0])
            .collapsible(false)
            .resizable(false)
            .max_width(dialog_max_width(ctx))
            .max_height(dialog_max_height(ctx))
            .constrain_to(ctx.screen_rect().shrink(16.0))
            .show(ctx, |ui| {
                ui.set_width(dialog_width(ui.ctx(), 560.0));
                ui.horizontal(|ui| {
                    ui.label(egui::RichText::new("安装应用").size(16.0).strong());
                    ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                        if close_button(ui).clicked() {
                            close = true;
                        }
                    });
                });
                ui.add_space(8.0);
                ui.separator();
                ui.add_space(12.0);
                ui.label(
                    egui::RichText::new(format!(
                        "{} {}",
                        prompt.display_name,
                        if prompt.version.is_empty() {
                            "".to_string()
                        } else {
                            format!("({})", prompt.version)
                        }
                    ))
                    .strong(),
                );
                ui.add_space(4.0);
                ui.label(egui::RichText::new("将下载并准备以下默认模型：").weak().small());
                if prompt.bundles.is_empty() {
                    ui.label(egui::RichText::new("  (manifest 未声明默认模型)").small().weak());
                }
                for bundle in &prompt.bundles {
                    ui.label(egui::RichText::new(format!("  · {bundle}")).monospace().small());
                }
                if let Some(command) = &shell_command {
                    ui.add_space(12.0);
                    ui.label(
                        egui::RichText::new("该应用需要执行安装脚本")
                            .strong()
                            .color(danger),
                    );
                    ui.add_space(4.0);
                    egui::Frame::NONE
                        .fill(if dark {
                            egui::Color32::from_rgb(48, 40, 40)
                        } else {
                            egui::Color32::from_rgb(250, 242, 240)
                        })
                        .corner_radius(6)
                        .inner_margin(egui::Margin::same(10))
                        .show(ui, |ui| {
                            ui.label(egui::RichText::new(command).monospace().small());
                        });
                    ui.add_space(6.0);
                    ui.label(
                        egui::RichText::new(
                            "脚本会以当前用户权限执行，可以修改系统文件或写入应用目录。\n只在信任该应用来源时继续；也可以跳过脚本，仅安装并准备模型（不启动）。",
                        )
                        .weak()
                        .small(),
                    );
                } else if let Some(url) = &url_command {
                    ui.add_space(12.0);
                    let runnable = installer.map(installer_is_runnable).unwrap_or(false);
                    ui.label(
                        egui::RichText::new(if runnable {
                            "该应用通过安装程序安装"
                        } else {
                            "该应用的下载页"
                        })
                        .strong(),
                    );
                    ui.add_space(4.0);
                    ui.label(egui::RichText::new(url).monospace().small());
                    ui.add_space(6.0);
                    ui.label(
                        egui::RichText::new(if runnable {
                            if cfg!(windows) {
                                "将下载安装程序并以当前用户权限运行（可能弹出 UAC）。\n只在信任该应用来源时继续；也可以跳过，仅安装并准备模型（不启动）。"
                            } else {
                                "将下载安装程序并在本机运行（AppImage 直接运行；deb/rpm 会请求管理员授权）。\n只在信任该应用来源时继续；也可以跳过，仅安装并准备模型（不启动）。"
                            }
                        } else {
                            "将在浏览器中打开下载页；flashcli 不会自动下载。\n也可以跳过，仅安装并准备模型（不启动）。"
                        })
                        .weak()
                        .small(),
                    );
                } else {
                    ui.add_space(12.0);
                    ui.label(
                        egui::RichText::new("该应用在当前平台不需要安装脚本，将直接安装并准备模型（不启动）。")
                            .weak()
                            .small(),
                    );
                }
                if prompt.force {
                    ui.add_space(8.0);
                    ui.label(
                        egui::RichText::new("应用已安装：将重新执行安装流程并准备模型（不自动启动）。")
                            .weak()
                            .small(),
                    );
                }
                ui.add_space(14.0);
                ui.separator();
                ui.add_space(10.0);
                ui.horizontal(|ui| {
                    ui.add_space((ui.available_width() - 340.0).max(0.0));
                    if button(ui, "取消").clicked() {
                        close = true;
                    }
                    ui.add_space(8.0);
                    let skip_label = if shell_command.is_some() {
                        "跳过脚本安装"
                    } else if url_command.is_some() {
                        "跳过，仅准备模型"
                    } else {
                        ""
                    };
                    if !skip_label.is_empty() && button(ui, skip_label).clicked() {
                        choice = Some(AppInstallAction::Skip);
                    }
                    ui.add_space(8.0);
                    let runnable = installer.map(installer_is_runnable).unwrap_or(false);
                    let (label, fill) = if shell_command.is_some() {
                        ("运行脚本并安装", danger)
                    } else if runnable {
                        ("下载并安装", danger)
                    } else if url_command.is_some() {
                        ("打开下载页", ui.visuals().widgets.active.bg_fill)
                    } else {
                        ("开始安装", ui.visuals().widgets.active.bg_fill)
                    };
                    if ui
                        .add(
                            egui::Button::new(egui::RichText::new(label).color(egui::Color32::WHITE))
                                .fill(fill)
                                .min_size(egui::vec2(BUTTON_MIN_SIZE[0], BUTTON_MIN_SIZE[1])),
                        )
                        .clicked()
                    {
                        choice = Some(match (&shell_command, &url_command, installer) {
                            (Some(command), _, _) => AppInstallAction::RunScript(command.clone()),
                            (None, Some(url), Some(kind)) if installer_is_runnable(kind) => {
                                AppInstallAction::Installer {
                                    url: url.clone(),
                                    kind,
                                }
                            }
                            (None, Some(url), _) => {
                                // A plain download page: open it instead of
                                // fetching anything, then prepare the models.
                                if let Err(err) = open_external(url) {
                                    self.op_note = Some((
                                        format!("无法打开浏览器: {err}"),
                                        false,
                                        Instant::now(),
                                    ));
                                }
                                AppInstallAction::Skip
                            }
                            _ => AppInstallAction::Skip,
                        });
                    }
                });
            });
        if close {
            self.app_install = None;
        }
        if let Some(action) = choice {
            self.app_install = None;
            let key = app_reference(&prompt.name, &prompt.version);
            // Show the install progress immediately; the status card is only
            // rendered for installed applications.
            self.set_app_local_state(&prompt.name, &prompt.version, "installing");
            self.app_jobs.insert(
                key,
                AppJobState {
                    job_id: String::new(),
                    verb: "安装".to_string(),
                    phase: "安装应用".to_string(),
                    percent: None,
                    running: true,
                    log: String::new(),
                    model: prompt.bundles.first().cloned(),
                },
            );
            spawn_app_install(
                self.tx.clone(),
                ctx.clone(),
                prompt.name,
                prompt.version,
                action,
                prompt.force,
            );
        }
    }

    /// Confirm removing an application (models stop first; caches are optional).
    fn show_app_uninstall_dialog(&mut self, ctx: &egui::Context) {
        let Some(prompt) = self.app_uninstall.clone() else {
            return;
        };
        let dark = ctx.style().visuals.dark_mode;
        let mut close = false;
        let mut purge = prompt.purge_models;
        let mut confirm = false;
        modal_backdrop(ctx, dark, &mut close);
        egui::Window::new("app_uninstall_dialog")
            .title_bar(false)
            .order(egui::Order::Foreground)
            .frame(dialog_frame(dark))
            .anchor(egui::Align2::CENTER_CENTER, [0.0, 0.0])
            .collapsible(false)
            .resizable(false)
            .max_width(dialog_max_width(ctx))
            .max_height(dialog_max_height(ctx))
            .constrain_to(ctx.screen_rect().shrink(16.0))
            .show(ctx, |ui| {
                ui.set_width(dialog_width(ui.ctx(), 500.0));
                ui.horizontal(|ui| {
                    ui.label(egui::RichText::new("卸载应用").size(16.0).strong());
                    ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                        if close_button(ui).clicked() {
                            close = true;
                        }
                    });
                });
                ui.add_space(8.0);
                ui.separator();
                ui.add_space(12.0);
                ui.label(
                    egui::RichText::new(format!(
                        "卸载 {}？应用状态和配置会被移除，模型缓存默认保留。",
                        prompt.display_name
                    ))
                    .strong(),
                );
                ui.add_space(6.0);
                ui.checkbox(&mut purge, "同时删除模型缓存（重新安装时需要重新下载）");
                ui.add_space(10.0);
                ui.label(
                    egui::RichText::new("默认保留模型缓存；应用自身的安装文件不会被卸载。")
                        .weak()
                        .small(),
                );
                ui.add_space(14.0);
                ui.separator();
                ui.add_space(10.0);
                ui.horizontal(|ui| {
                    ui.add_space((ui.available_width() - 200.0).max(0.0));
                    if button(ui, "取消").clicked() {
                        close = true;
                    }
                    ui.add_space(8.0);
                    if destructive_button(ui, "卸载").clicked() {
                        confirm = true;
                    }
                });
            });
        // Persist the checkbox so the next frame starts from the user's choice
        // (the dialog is rebuilt from a clone every frame).
        if let Some(prompt) = self.app_uninstall.as_mut() {
            prompt.purge_models = purge;
        }
        if close {
            self.app_uninstall = None;
        }
        if confirm {
            self.app_uninstall = None;
            self.app_jobs
                .remove(&app_reference(&prompt.name, &prompt.version));
            spawn_app_uninstall(
                self.tx.clone(),
                ctx.clone(),
                prompt.name,
                prompt.version,
                purge,
            );
        }
    }

    /// Full install/prepare log for one application.
    fn show_app_log_dialog(&mut self, ctx: &egui::Context) {
        let Some((title, log)) = self.app_log_dialog.clone() else {
            return;
        };
        let dark = ctx.style().visuals.dark_mode;
        let mut close = false;
        modal_backdrop(ctx, dark, &mut close);
        egui::Window::new("app_log_dialog")
            .title_bar(false)
            .order(egui::Order::Foreground)
            .frame(dialog_frame(dark))
            .anchor(egui::Align2::CENTER_CENTER, [0.0, 0.0])
            .collapsible(false)
            .resizable(false)
            .max_width(dialog_max_width(ctx))
            .max_height(dialog_max_height(ctx))
            .constrain_to(ctx.screen_rect().shrink(16.0))
            .show(ctx, |ui| {
                ui.set_width(dialog_width(ui.ctx(), 760.0));
                ui.horizontal(|ui| {
                    ui.label(egui::RichText::new(&title).size(16.0).strong());
                    ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                        if close_button(ui).clicked() {
                            close = true;
                        }
                    });
                });
                ui.add_space(6.0);
                ui.separator();
                ui.add_space(8.0);
                egui::ScrollArea::vertical()
                    .id_salt("app-log-scroll")
                    .max_height(460.0)
                    .auto_shrink([false, true])
                    .stick_to_bottom(true)
                    .show(ui, |ui| {
                        if log.is_empty() {
                            ui.label(egui::RichText::new("（暂无日志）").weak());
                        } else {
                            ui.add(
                                egui::Label::new(
                                    egui::RichText::new(&log).monospace().small(),
                                )
                                .wrap(),
                            );
                        }
                    });
                ui.add_space(8.0);
                ui.separator();
                ui.add_space(8.0);
                ui.horizontal(|ui| {
                    ui.add_space((ui.available_width() - 200.0).max(0.0));
                    copy_button_sized(ui, "copy-app-log", "复制", &log, "", false);
                    ui.add_space(8.0);
                    if button(ui, "关闭").clicked() {
                        close = true;
                    }
                });
            });
        if close {
            self.app_log_dialog = None;
        }
    }

    /// Open the live request-test log immediately and start the probe.
    fn begin_probe(&mut self, ctx: &egui::Context, model: String) {
        let body = probe_body(&model);
        self.use_model = None;
        self.probe_dialog = Some(ProbeResult {
            reference: model.clone(),
            ok: None,
            running: true,
            started_at: Instant::now(),
            log: format_probe_request(&api_base(), &model, &body),
        });
        self.load_status = format!("正在请求 {model} …");
        self.load_status_at = Some(Instant::now());
        spawn_gateway_probe(self.tx.clone(), ctx.clone(), model, body);
    }

    /// Live transcript of the current 请求测试 (request, response, timing).
    fn show_probe_dialog(&mut self, ctx: &egui::Context) {
        let Some(probe) = self.probe_dialog.clone() else {
            return;
        };
        let dark = ctx.style().visuals.dark_mode;
        let mut close = false;
        modal_backdrop(ctx, dark, &mut close);
        egui::Window::new("probe_log_dialog")
            .title_bar(false)
            .order(egui::Order::Foreground)
            .frame(dialog_frame(dark))
            .anchor(egui::Align2::CENTER_CENTER, [0.0, 0.0])
            .collapsible(false)
            .resizable(false)
            .max_width(dialog_max_width(ctx))
            .max_height(dialog_max_height(ctx))
            .constrain_to(ctx.screen_rect().shrink(16.0))
            .show(ctx, |ui| {
                ui.set_width(dialog_width(ui.ctx(), 820.0));
                ui.horizontal(|ui| {
                    ui.label(egui::RichText::new("请求日志").size(16.0).strong());
                    if probe.running {
                        busy_spinner(ui, 12.0);
                        ui.label(
                            egui::RichText::new(format!(
                                "请求中… {:.1}s",
                                probe.started_at.elapsed().as_secs_f64()
                            ))
                            .strong(),
                        );
                        ctx.request_repaint_after(Duration::from_millis(100));
                    } else {
                        let ok = probe.ok.unwrap_or(false);
                        ui.label(
                            egui::RichText::new(if ok { "成功" } else { "失败" })
                                .strong()
                                .color(if ok { green(ui) } else { red(ui) }),
                        );
                    }
                    ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                        if close_button(ui).clicked() {
                            close = true;
                        }
                    });
                });
                ui.label(
                    egui::RichText::new(&probe.reference)
                        .monospace()
                        .weak()
                        .small(),
                );
                ui.add_space(6.0);
                ui.separator();
                ui.add_space(8.0);
                egui::ScrollArea::vertical()
                    .id_salt("probe-log-scroll")
                    .max_height(460.0)
                    .auto_shrink([false, true])
                    .stick_to_bottom(true)
                    .show(ui, |ui| {
                        ui.add(
                            egui::Label::new(
                                egui::RichText::new(&probe.log).monospace().small(),
                            )
                            .wrap()
                            .selectable(true),
                        );
                    });
                ui.add_space(8.0);
                ui.separator();
                ui.add_space(8.0);
                ui.horizontal(|ui| {
                    ui.add_space((ui.available_width() - 200.0).max(0.0));
                    copy_button_sized(ui, "copy-probe-log", "复制", &probe.log, "", false);
                    ui.add_space(8.0);
                    if button(ui, "关闭").clicked() {
                        close = true;
                    }
                });
            });
        if close {
            self.probe_dialog = None;
        }
    }

    fn show_dialog(&mut self, ctx: &egui::Context) {
        let Some(dialog) = self.dialog.as_ref() else {
            return;
        };
        let title = dialog.title.clone();
        let message = dialog.message.clone();
        let destructive = matches!(
            dialog.action,
            Pending::StopService
                | Pending::DisableAutostart
                | Pending::Unload(_)
                | Pending::Clean(_)
        );
        let dark = ctx.style().visuals.dark_mode;
        let mut close = false;
        let mut confirm: Option<bool> = None;
        let unload = matches!(dialog.action, Pending::Unload(_));
        modal_backdrop(ctx, dark, &mut close);
        egui::Window::new("confirm_dialog")
            .title_bar(false)
            .order(egui::Order::Foreground)
            .frame(dialog_frame(dark))
            .anchor(egui::Align2::CENTER_CENTER, [0.0, 0.0])
            .collapsible(false)
            .resizable(false)
            .max_width(dialog_max_width(ctx))
            .max_height(dialog_max_height(ctx))
            .constrain_to(ctx.screen_rect().shrink(16.0))
            .show(ctx, |ui| {
                ui.set_width(dialog_width(ui.ctx(), 440.0));
                ui.horizontal(|ui| {
                    ui.label(egui::RichText::new(&title).size(16.0).strong());
                    ui.with_layout(egui::Layout::right_to_left(egui::Align::Center), |ui| {
                        if close_button(ui).clicked() {
                            close = true;
                        }
                    });
                });
                ui.add_space(8.0);
                ui.separator();
                ui.add_space(12.0);
                ui.label(&message);
                ui.add_space(16.0);
                ui.separator();
                ui.add_space(10.0);
                ui.horizontal(|ui| {
                    ui.add_space((ui.available_width() - 320.0).max(0.0));
                    if button(ui, "取消").clicked() {
                        close = true;
                    }
                    ui.add_space(8.0);
                    if unload {
                        if primary_button(ui, "等待空闲后卸载").clicked() {
                            confirm = Some(false);
                        }
                        ui.add_space(8.0);
                        if destructive_button(ui, "强制卸载").clicked() {
                            confirm = Some(true);
                        }
                    } else {
                        let response = if destructive {
                            destructive_button(ui, "确认")
                        } else {
                            primary_button(ui, "确认")
                        };
                        if response.clicked() {
                            confirm = Some(false);
                        }
                    }
                });
            });
        if close {
            self.dialog = None;
        }
        if let Some(force) = confirm {
            let dialog = self.dialog.take().unwrap();
            match dialog.action {
                Pending::StopService => {
                    spawn_action(
                        self.tx.clone(),
                        ctx.clone(),
                        Action::Stop {
                            stop_wsl: self.stop_wsl,
                        },
                    );
                }
                Pending::DisableAutostart => {
                    spawn_action(
                        self.tx.clone(),
                        ctx.clone(),
                        Action::DisableAutostart {
                            keep_stopped: self.system.is_none(),
                        },
                    );
                }
                Pending::Unload(name) => {
                    spawn_unload(self.tx.clone(), ctx.clone(), name, force);
                }
                Pending::Clean(refs) => {
                    spawn_clean(self.tx.clone(), ctx.clone(), refs);
                }
                Pending::ApplyWsl => {
                    if let Some(cfg) = self.wsl_pending.take() {
                        self.op_busy = Some("正在重启 WSL…".into());
                        self.system = None;
                        let ports = self.wsl_pending_ports.clone();
                        spawn_apply_wsl(self.tx.clone(), ctx.clone(), cfg, true, ports);
                    }
                }
            }
        }
    }
}

impl eframe::App for App {
    fn update(&mut self, ctx: &egui::Context, _frame: &mut eframe::Frame) {
        // Some Windows/Wayland drivers can leave the OS cursor hidden after a
        // DPI or window change. Nothing in this app hides it, so explicitly keep
        // it visible while the pointer is over the window.
        if ctx.input(|i| i.pointer.has_pointer()) {
            ctx.send_viewport_cmd(egui::ViewportCommand::CursorVisible(true));
        }
        self.drain_events(ctx);
        self.poll_transitional_app(ctx);
        if self.health_at.elapsed() >= Duration::from_secs(5) {
            self.health_at = Instant::now();
            spawn_health(self.tx.clone(), ctx.clone());
        }
        if !self.closing && ctx.input(|i| i.viewport().close_requested()) {
            self.closing = true;
        }
        ctx.request_repaint_after(Duration::from_millis(1000));
        if ctx.input(|i| i.modifiers.command && i.key_pressed(egui::Key::T)) {
            let dark = !self.dark;
            self.set_theme(ctx, dark);
        }
        if self.tab == Tab::Logs && !self.logs_busy {
            let due = if let Some(reference) = self.logs_ref.as_deref() {
                // Serve logs are files. Only keep refreshing while the model is
                // active; a stopped model has no log to poll and would otherwise
                // log a 404 every second.
                let active = self
                    .models
                    .iter()
                    .any(|m| m.name == reference && m.active());
                self.logs_at
                    .map(|t| active && t.elapsed() >= Duration::from_secs(1))
                    .unwrap_or(true)
            } else {
                // Service log: one initial load, then live WebSocket lines.
                self.logs_at.is_none()
            };
            if due {
                self.logs_busy = true;
                spawn_logs(
                    self.tx.clone(),
                    ctx.clone(),
                    self.logs_since,
                    self.logs_ref.clone(),
                );
            }
        }
        let dark = ctx.style().visuals.dark_mode;

        egui::SidePanel::left("nav")
            .resizable(false)
            .exact_width(200.0)
            .frame(
                egui::Frame::NONE
                    .fill(side_fill(dark))
                    .inner_margin(egui::Margin::symmetric(10, 8)),
            )
            .show(ctx, |ui| {
                ui.add_space(8.0);
                for tab in [Tab::Apps, Tab::Models, Tab::Overview, Tab::Logs, Tab::Settings] {
                    if nav_item(ui, self.tab == tab, tab.label()).clicked() {
                        self.tab = tab;
                        if tab == Tab::Logs {
                            self.logs_busy = true;
                            spawn_logs(
                                self.tx.clone(),
                                ctx.clone(),
                                self.logs_since,
                                self.logs_ref.clone(),
                            );
                        }
                        if tab == Tab::Apps && !self.apps_loaded && !self.apps_loading {
                            self.reload_apps(ctx);
                        }
                        if tab == Tab::Models {
                            // The WebSocket models snapshot is throttled to
                            // 30 s (cache walk cost); entering the page must
                            // show the current cache state.
                            spawn_models_refresh(self.tx.clone(), ctx.clone());
                        }
                        if tab == Tab::Settings
                            && (self.idle_stop_seconds.is_empty() || self.max_loaded.is_empty())
                        {
                            spawn_settings(self.tx.clone(), ctx.clone());
                        }
                    }
                    ui.add_space(2.0);
                }
                ui.with_layout(egui::Layout::bottom_up(egui::Align::LEFT), |ui| {
                    ui.label(
                        egui::RichText::new(format!("v{}", env!("CARGO_PKG_VERSION")))
                            .weak()
                            .small(),
                    );
                    if let Some(sys) = &self.system {
                        ui.label(
                            egui::RichText::new(format!(
                                "运行时长 {}",
                                fmt_uptime(sys["uptime_seconds"].as_f64().unwrap_or(0.0))
                            ))
                            .weak()
                            .small(),
                        );
                    }
                    let (color, text) = if self.system.is_some() {
                        (green(ui), "运行中")
                    } else {
                        (red(ui), "已停止")
                    };
                    ui.horizontal(|ui| {
                        ui.colored_label(color, "●");
                        ui.label(text);
                    });
                });
            });

        egui::TopBottomPanel::bottom("status")
            .frame(
                egui::Frame::NONE
                    .fill(status_fill(dark))
                    .inner_margin(egui::Margin::symmetric(14, 5)),
            )
            .show(ctx, |ui| {
                ui.horizontal(|ui| {
                    let Some(sys) = &self.system else {
                        ui.label(
                            egui::RichText::new("服务未运行 · 无遥测数据")
                                .weak()
                                .small(),
                        );
                        return;
                    };
                    let gpu = &sys["gpu"][0];
                    let util = gpu["utilization_gpu_pct"].as_f64().unwrap_or(0.0) as f32;
                    let total = gpu["memory_total_bytes"].as_f64().unwrap_or(0.0);
                    let used = gpu["memory_used_bytes"].as_f64().unwrap_or(0.0);
                    let vram = if total > 0.0 {
                        (used / total * 100.0) as f32
                    } else {
                        0.0
                    };
                    let cpu = &sys["cpu"];
                    let cpu_pct = cpu["usage_pct"].as_f64().unwrap_or(0.0) as f32;
                    let mem_total = cpu["mem_total_bytes"].as_f64().unwrap_or(0.0);
                    let mem_used = cpu["mem_used_bytes"].as_f64().unwrap_or(0.0);
                    let mem_pct = if mem_total > 0.0 {
                        (mem_used / mem_total * 100.0) as f32
                    } else {
                        0.0
                    };
                    flat_metric(ui, "GPU", util, egui::Color32::from_rgb(55, 148, 255));
                    ui.add_space(16.0);
                    flat_metric(ui, "显存", vram, egui::Color32::from_rgb(78, 201, 176));
                    ui.add_space(16.0);
                    flat_metric(ui, "CPU", cpu_pct, egui::Color32::from_rgb(215, 186, 125));
                    ui.add_space(16.0);
                    flat_metric(ui, "内存", mem_pct, egui::Color32::from_rgb(197, 134, 192));
                });
            });

        let frame = egui::Frame::central_panel(&ctx.style()).inner_margin(egui::Margin::same(12));
        egui::CentralPanel::default().frame(frame).show(ctx, |ui| {
            ui.add_space(4.0);
            match self.tab {
                Tab::Overview => self.overview(ui),
                Tab::Models => self.models_page(ui),
                Tab::Apps => self.apps_page(ui),
                Tab::Logs => self.logs_page(ui),
                Tab::Settings => self.settings_page(ui),
            }
        });

        self.show_use_dialog(ctx);
        self.show_device_info_dialog(ctx);
        self.show_license_dialog(ctx);
        self.show_cache_dialog(ctx);
        self.show_options_dialog(ctx);
        self.show_app_install_dialog(ctx);
        self.show_app_setup_dialog(ctx);
        self.show_app_uninstall_dialog(ctx);
        self.show_app_log_dialog(ctx);
        self.show_probe_dialog(ctx);
        self.show_data_access_onboarding(ctx);
        self.show_dialog(ctx);
        self.show_busy_overlay(ctx);
        self.show_toast(ctx);
        if self.op_busy.is_some() {
            ctx.request_repaint_after(Duration::from_millis(100));
        }
    }
}

// ---------- widgets ----------

fn card_fill_dark(dark: bool) -> egui::Color32 {
    if dark {
        egui::Color32::from_rgb(33, 33, 36)
    } else {
        egui::Color32::WHITE
    }
}

fn card_stroke_dark(dark: bool) -> egui::Stroke {
    if dark {
        egui::Stroke::new(1.0_f32, egui::Color32::from_rgb(52, 52, 58))
    } else {
        egui::Stroke::new(1.0_f32, egui::Color32::from_rgb(222, 225, 230))
    }
}

fn card_fill(ui: &egui::Ui) -> egui::Color32 {
    card_fill_dark(ui.visuals().dark_mode)
}

fn card_stroke(ui: &egui::Ui) -> egui::Stroke {
    card_stroke_dark(ui.visuals().dark_mode)
}

fn side_fill(dark: bool) -> egui::Color32 {
    if dark {
        egui::Color32::from_rgb(19, 19, 21)
    } else {
        egui::Color32::from_rgb(236, 238, 241)
    }
}

fn status_fill(dark: bool) -> egui::Color32 {
    if dark {
        egui::Color32::from_rgb(21, 21, 23)
    } else {
        egui::Color32::from_rgb(239, 241, 244)
    }
}

fn card_frame(ui: &egui::Ui) -> egui::Frame {
    egui::Frame::NONE
        .fill(card_fill(ui))
        .stroke(card_stroke(ui))
        .corner_radius(6)
        .inner_margin(egui::Margin::symmetric(14, 12))
}

/// Dialogs are anchored at the center with a fixed design width, so a small
/// main window used to clip their content. Clamp to the viewport and scroll
/// vertically instead.
/// Capped-cost spinner. `egui::Spinner` calls `request_repaint()` every frame,
/// which pins the desktop at vsync (and keeps the GPU busy) whenever an
/// operation is running. This draws a smooth rotating arc at ~30 FPS: enough to
/// look fluid, but far fewer frames than a 60-240 Hz display.
fn busy_spinner(ui: &mut egui::Ui, size: f32) {
    let (rect, _) = ui.allocate_exact_size(egui::vec2(size, size), egui::Sense::hover());
    ui.ctx().request_repaint_after(Duration::from_millis(33));
    if !ui.is_rect_visible(rect) {
        return;
    }
    let color = ui.visuals().strong_text_color();
    let radius = (rect.height() / 2.0) - 2.0;
    let points = 20;
    let time = ui.input(|i| i.time);
    let start = time * std::f64::consts::TAU * 0.8;
    let end = start + 240f64.to_radians() * (time * 1.5).sin();
    let points: Vec<egui::Pos2> = (0..points)
        .map(|i| {
            let angle = egui::emath::lerp(start..=end, i as f64 / points as f64);
            let (sin, cos) = angle.sin_cos();
            rect.center() + radius * egui::vec2(cos as f32, sin as f32)
        })
        .collect();
    ui.painter()
        .add(egui::Shape::line(points, egui::Stroke::new(3.0_f32, color)));
}

fn dialog_max_width(ctx: &egui::Context) -> f32 {
    (ctx.screen_rect().width() - 32.0).max(280.0)
}

fn dialog_max_height(ctx: &egui::Context) -> f32 {
    (ctx.screen_rect().height() - 32.0).max(240.0)
}

fn dialog_width(ctx: &egui::Context, desired: f32) -> f32 {
    desired.min(dialog_max_width(ctx)).max(280.0)
}

fn dialog_frame(dark: bool) -> egui::Frame {
    egui::Frame::NONE
        .fill(card_fill_dark(dark))
        .stroke(card_stroke_dark(dark))
        .corner_radius(8)
        .inner_margin(egui::Margin::symmetric(18, 16))
        .shadow(egui::epaint::Shadow {
            offset: [0, 10],
            blur: 28,
            spread: 0,
            color: egui::Color32::from_black_alpha(if dark { 130 } else { 45 }),
        })
}

fn modal_backdrop(ctx: &egui::Context, dark: bool, close: &mut bool) {
    let screen = ctx.screen_rect();
    egui::Area::new(egui::Id::new("modal_backdrop"))
        .order(egui::Order::Middle)
        .fixed_pos(screen.min)
        .interactable(true)
        .show(ctx, |ui| {
            let (rect, response) = ui.allocate_exact_size(screen.size(), egui::Sense::click());
            ui.painter().rect_filled(
                rect,
                0.0,
                egui::Color32::from_black_alpha(if dark { 110 } else { 60 }),
            );
            if response.clicked() {
                *close = true;
            }
        });
}

fn panel(ui: &mut egui::Ui, title: &str, add: impl FnOnce(&mut egui::Ui)) {
    card_frame(ui).show(ui, |ui| {
        let width = ui.available_width();
        if width.is_finite() {
            ui.set_width(width);
        }
        ui.label(egui::RichText::new(title).small().strong().weak());
        ui.add_space(6.0);
        add(ui);
    });
}

fn pair(ui: &mut egui::Ui, label: &str, value: &str) {
    ui.label(egui::RichText::new(label).weak().small());
    ui.label(egui::RichText::new(value).size(13.0));
}

fn legend(ui: &mut egui::Ui, color: egui::Color32, text: &str) {
    ui.colored_label(color, "●");
    ui.label(egui::RichText::new(text).weak().small());
    ui.add_space(10.0);
}

fn stat(ui: &mut egui::Ui, label: &str, value: &str) {
    ui.label(egui::RichText::new(label).weak().small());
    ui.label(egui::RichText::new(value).small());
    ui.add_space(14.0);
}

fn size_text(ready: bool, bytes: f64) -> String {
    if ready {
        fmt_bytes(bytes)
    } else {
        "缺失".to_string()
    }
}

/// Height of a top-down stack of text lines, including the spacing between
/// them. The heights are measured from the same galleys the cell renders
/// (see [`label_layout_height`]), so the block is sized exactly as laid out.
fn stacked_lines_height(ui: &egui::Ui, line_heights: &[f32]) -> f32 {
    let spacing = ui.spacing().item_spacing.y;
    line_heights.iter().sum::<f32>() + spacing * line_heights.len().saturating_sub(1) as f32
}

/// Lay out a top-down block of text lines centered inside a table cell.
///
/// Table cells use `Layout::left_to_right(Align::Center)`, which centers leaf
/// widgets but not nested `Ui`s: `ui.vertical` creates a full-height child
/// whose top-down layout starts at the cell top, so a multi-line cell sticks
/// to the row top while its single-line neighbours are centered. Allocating a
/// block of exactly the measured line height lets the cell layout center the
/// whole block instead.
fn centered_lines<R>(
    ui: &mut egui::Ui,
    line_heights: &[f32],
    add_contents: impl FnOnce(&mut egui::Ui) -> R,
) -> R {
    let height = stacked_lines_height(ui, line_heights);
    let width = ui.available_width();
    ui.allocate_ui_with_layout(
        egui::vec2(width, height),
        egui::Layout::top_down(egui::Align::Min),
        add_contents,
    )
    .inner
}

/// Rendered height of a label using `text`: the actual galley layout egui
/// uses for the cell, including fallback CJK font line metrics. `wrap_mode`
/// and `wrap_width` must match the label the cell renders.
fn label_layout_height(
    ui: &egui::Ui,
    text: egui::RichText,
    wrap_width: f32,
    wrap_mode: egui::TextWrapMode,
) -> f32 {
    egui::WidgetText::from(text)
        .into_galley(
            ui,
            Some(wrap_mode),
            wrap_width,
            egui::FontSelection::Default,
        )
        .size()
        .y
}

/// Height the local models table uses per row: the existing compact height,
/// widened only if the tallest two-line cells (monospace model name plus a
/// small bundle note, or the weight value plus a small "shared" note) need
/// more room with padding above and below.
fn local_row_height(ui: &egui::Ui) -> f32 {
    const MIN_ROW_HEIGHT: f32 = 46.0;
    let line = |text: egui::RichText| {
        label_layout_height(ui, text, f32::INFINITY, egui::TextWrapMode::Extend)
    };
    let model = line(egui::RichText::new("模型 demo/model:1.0.0").monospace());
    let note = line(
        egui::RichText::new("flashcli-bundle/demo:1.0.0")
            .monospace()
            .small(),
    );
    let weight = line(egui::RichText::new("12.3 GiB"));
    let shared_note = line(egui::RichText::new("共享").small().weak());
    let two_lines = stacked_lines_height(ui, &[model, note])
        .max(stacked_lines_height(ui, &[weight, shared_note]));
    MIN_ROW_HEIGHT.max(two_lines + 2.0 * ui.spacing().item_spacing.y)
}

/// Width of the local models 合计 column: enough for the largest shown byte
/// value plus the single-line over-capacity marker.
const LOCAL_TOTAL_COLUMN_WIDTH: f32 = 96.0;

/// Width of the FlashHub catalog version column.
const HUB_VERSION_COLUMN_WIDTH: f32 = 160.0;

/// `Column::exact` cells clip, and egui_extras turns that into `Truncate` on
/// the cell style. The version column is exact, so its labels are single-line
/// elided; measure them the same way when sizing rows outside the cell.
const HUB_VERSION_WRAP_MODE: egui::TextWrapMode = egui::TextWrapMode::Truncate;

/// Height a FlashHub catalog row needs: the compact minimum, or its measured
/// version block (up to three lines) plus padding above and below.
fn hub_row_height(ui: &egui::Ui, r: &HubRepo) -> f32 {
    const MIN_ROW_HEIGHT: f32 = 50.0;
    let lines = hub_version_line_heights(ui, r, HUB_VERSION_COLUMN_WIDTH, HUB_VERSION_WRAP_MODE);
    let block = stacked_lines_height(ui, &lines);
    MIN_ROW_HEIGHT.max(block + 2.0 * ui.spacing().item_spacing.y)
}

/// Vertically centered group of table row action buttons.
fn centered_action_row<R>(ui: &mut egui::Ui, add_contents: impl FnOnce(&mut egui::Ui) -> R) -> R {
    ui.horizontal_centered(add_contents).inner
}

/// Wrap mode a label gets inside [`centered_lines`]. `centered_lines` creates
/// a top-down child, which wraps by default; but a table cell whose column
/// clips (`Column::exact`) already set `Truncate` on the style, and that
/// inherited mode wins. Measure labels with this mode so their heights match
/// what is actually rendered.
fn block_wrap_mode(ui: &egui::Ui) -> egui::TextWrapMode {
    ui.style().wrap_mode.unwrap_or(egui::TextWrapMode::Wrap)
}

/// Model name plus optional bundle reference, centered as one block. Returns
/// true when the name label was clicked (open model details).
fn model_name_cell(ui: &mut egui::Ui, m: &ModelRow) -> bool {
    let has_ref = !m.bundle_ref.is_empty() && m.bundle_ref != m.name;
    let width = ui.available_width();
    let mut lines = vec![label_layout_height(
        ui,
        egui::RichText::new(&m.name).monospace(),
        width,
        egui::TextWrapMode::Truncate,
    )];
    if has_ref {
        let note = egui::RichText::new(&m.bundle_ref)
            .monospace()
            .weak()
            .small();
        lines.push(label_layout_height(
            ui,
            note,
            width,
            egui::TextWrapMode::Wrap,
        ));
    }
    centered_lines(ui, &lines, |ui| {
        let response = ui
            .add(
                egui::Label::new(egui::RichText::new(&m.name).monospace())
                    .truncate()
                    .sense(egui::Sense::click()),
            )
            .on_hover_text(format!("模型 ID: {}\nBundle ref: {}", m.name, m.bundle_ref));
        if has_ref {
            ui.label(
                egui::RichText::new(&m.bundle_ref)
                    .monospace()
                    .weak()
                    .small(),
            );
        }
        response.clicked()
    })
}

/// 合计 cell: the byte total stays a single centered line. An over-capacity
/// runtime cache adds a compact red marker on that same line, with the full
/// explanation and numbers in its hover tooltip.
fn total_cell(ui: &mut egui::Ui, m: &ModelRow) {
    ui.label(fmt_bytes(m.total_bytes()));
    if m.runtime_cache_over_capacity {
        ui.label(egui::RichText::new("超限").color(red(ui)).small())
            .on_hover_text(format!(
                "运行时缓存超限\n运行时缓存 {} / 声明容量 {}",
                fmt_bytes(m.runtime_cache_bytes),
                fmt_bytes(m.runtime_cache_capacity_bytes)
            ));
    }
}

/// Download/update metadata line of a FlashHub catalog row, or an empty
/// string when there is nothing to show.
fn hub_version_meta(r: &HubRepo) -> String {
    let mut meta: Vec<String> = Vec::new();
    if r.downloads > 0 {
        meta.push(format!("{} 次下载", r.downloads));
    }
    if !r.updated.is_empty() {
        meta.push(format!("更新 {}", r.updated));
    }
    meta.join(" · ")
}

/// Line heights of the FlashHub version block, in render order: version (or
/// the version-count/placeholder line), optional version count, optional
/// download/update metadata. Measured at `width` with the cell's wrap mode.
fn hub_version_line_heights(
    ui: &egui::Ui,
    r: &HubRepo,
    width: f32,
    wrap_mode: egui::TextWrapMode,
) -> Vec<f32> {
    let meta = hub_version_meta(r);
    let mut lines = Vec::new();
    if r.version.is_empty() {
        let text = if r.versions > 0 {
            format!("{} 个版本", r.versions)
        } else {
            "—".to_string()
        };
        lines.push(label_layout_height(
            ui,
            egui::RichText::new(text).monospace(),
            width,
            wrap_mode,
        ));
    } else {
        lines.push(label_layout_height(
            ui,
            egui::RichText::new(&r.version).monospace(),
            width,
            wrap_mode,
        ));
        lines.push(label_layout_height(
            ui,
            egui::RichText::new(format!("共 {} 个版本", r.versions))
                .weak()
                .small(),
            width,
            wrap_mode,
        ));
    }
    if !meta.is_empty() {
        lines.push(label_layout_height(
            ui,
            egui::RichText::new(&meta).weak().small(),
            width,
            wrap_mode,
        ));
    }
    lines
}

/// FlashHub version cell: version, version count and download/update metadata
/// as one vertically centered block of up to three lines.
fn hub_version_cell(ui: &mut egui::Ui, r: &HubRepo) {
    let width = ui.available_width();
    let meta = hub_version_meta(r);
    let lines = hub_version_line_heights(ui, r, width, block_wrap_mode(ui));
    centered_lines(ui, &lines, |ui| {
        if r.version.is_empty() {
            if r.versions > 0 {
                ui.monospace(format!("{} 个版本", r.versions));
            } else {
                ui.monospace("—");
            }
        } else {
            ui.monospace(&r.version);
            ui.label(
                egui::RichText::new(format!("共 {} 个版本", r.versions))
                    .weak()
                    .small(),
            );
        }
        if !meta.is_empty() {
            ui.label(egui::RichText::new(&meta).weak().small());
        }
    });
}

fn size_cell(ui: &mut egui::Ui, ready: bool, bytes: f64) {
    if ready {
        ui.label(fmt_bytes(bytes));
    } else {
        ui.label(egui::RichText::new("缺失").color(red(ui)).small());
    }
}

fn runtime_cell(ui: &mut egui::Ui, model: &ModelRow) {
    if model.runtime_id.is_empty() {
        ui.label(egui::RichText::new("—").weak().small())
            .on_hover_text("该模型没有独立运行时目录");
    } else if model.runtime_bytes > 0.0 {
        ui.label(fmt_bytes(model.runtime_bytes))
            .on_hover_text(format!("运行时: {}\n按 bundle/版本独立", model.runtime_id));
    } else {
        ui.label(egui::RichText::new("未安装").weak().small())
            .on_hover_text(format!("运行时: {}\n加载时会创建", model.runtime_id));
    }
}

fn weights_cell(ui: &mut egui::Ui, model: &ModelRow, shared: bool) {
    if !model.weights_ready {
        ui.label(egui::RichText::new("缺失").color(red(ui)).small());
        return;
    }
    let width = ui.available_width();
    let wrap_mode = block_wrap_mode(ui);
    let mut lines = vec![label_layout_height(
        ui,
        egui::RichText::new(fmt_bytes(model.weights_bytes)),
        width,
        wrap_mode,
    )];
    if shared {
        lines.push(label_layout_height(
            ui,
            egui::RichText::new("共享").small().weak(),
            width,
            wrap_mode,
        ));
    }
    centered_lines(ui, &lines, |ui| {
        ui.label(fmt_bytes(model.weights_bytes));
        if shared {
            ui.label(egui::RichText::new("共享").small().weak())
                .on_hover_text("多个模型共用同一 source/repo@revision 权重目录");
        }
    });
}

fn kv(ui: &mut egui::Ui, key: &str, value: &str) {
    ui.label(egui::RichText::new(key).weak());
    ui.label(value);
    ui.end_row();
}

fn kv_wrap(ui: &mut egui::Ui, key: &str, value: &str) {
    ui.label(egui::RichText::new(key).weak());
    ui.add(egui::Label::new(value).wrap());
    ui.end_row();
}

fn nav_item(ui: &mut egui::Ui, selected: bool, text: &str) -> egui::Response {
    let width = ui.available_width();
    let (rect, response) = ui.allocate_exact_size(egui::vec2(width, 30.0), egui::Sense::click());
    if ui.is_rect_visible(rect) {
        let visuals = ui.visuals().clone();
        let bg = if selected {
            visuals.selection.bg_fill
        } else if response.is_pointer_button_down_on() {
            visuals.widgets.active.bg_fill
        } else if response.hovered() {
            visuals.widgets.hovered.bg_fill
        } else {
            egui::Color32::TRANSPARENT
        };
        if bg != egui::Color32::TRANSPARENT {
            ui.painter().rect_filled(rect, 3.0, bg);
        }
        let color = if selected {
            egui::Color32::WHITE
        } else {
            visuals.text_color()
        };
        ui.painter().text(
            rect.left_center() + egui::vec2(12.0, 0.0),
            egui::Align2::LEFT_CENTER,
            text,
            egui::FontId::proportional(13.0),
            color,
        );
    }
    response.widget_info(|| {
        egui::WidgetInfo::selected(egui::WidgetType::SelectableLabel, true, selected, text)
    });
    response
}

fn flat_metric(ui: &mut egui::Ui, label: &str, pct: f32, color: egui::Color32) {
    ui.label(egui::RichText::new(label).weak().small());
    let (rect, _) = ui.allocate_exact_size(egui::vec2(90.0, 6.0), egui::Sense::hover());
    let track = if ui.visuals().dark_mode {
        egui::Color32::from_rgb(58, 58, 62)
    } else {
        egui::Color32::from_rgb(222, 224, 228)
    };
    let painter = ui.painter();
    painter.rect_filled(rect, 3.0, track);
    let pct = pct.clamp(0.0, 100.0);
    if pct > 0.0 {
        let fill = egui::Rect::from_min_size(
            rect.min,
            egui::vec2(rect.width() * pct / 100.0, rect.height()),
        );
        painter.rect_filled(fill, 3.0, color);
    }
    ui.label(
        egui::RichText::new(format!("{pct:>3.0}%"))
            .small()
            .monospace(),
    );
}

fn progress_width(ui: &egui::Ui) -> f32 {
    let w = ui.available_width().min(360.0);
    if w.is_finite() && w > 1.0 {
        w
    } else {
        200.0
    }
}

fn plot(
    ui: &mut egui::Ui,
    id: &str,
    height: f32,
    series: &[(&str, &Vec<[f64; 2]>, egui::Color32)],
) {
    use egui_plot::{Line, Plot, PlotPoints};
    Plot::new(id)
        .height(height)
        .include_y(0.0)
        .include_y(100.0)
        .allow_drag(false)
        .allow_zoom(false)
        .allow_scroll(false)
        .label_formatter(|name, point| format!("{name}: {:.0}%", point.y))
        .y_axis_formatter(|mark, _| format!("{:.0}%", mark.value))
        .show(ui, |plot_ui| {
            for (name, points, color) in series {
                let pts: PlotPoints = points.iter().copied().collect();
                plot_ui.line(Line::new(pts).name(*name).color(*color));
            }
        });
}

const BUTTON_MIN_SIZE: [f32; 2] = [88.0, 28.0];
const COMPACT_BUTTON_MIN_SIZE: [f32; 2] = [64.0, 28.0];
const CLOSE_BUTTON_SIZE: [f32; 2] = [28.0, 28.0];

fn button(ui: &mut egui::Ui, text: &str) -> egui::Response {
    ui.add(egui::Button::new(text).min_size(egui::vec2(BUTTON_MIN_SIZE[0], BUTTON_MIN_SIZE[1])))
}

fn compact_button(ui: &mut egui::Ui, text: &str) -> egui::Response {
    ui.add(
        egui::Button::new(text)
            .min_size(egui::vec2(COMPACT_BUTTON_MIN_SIZE[0], COMPACT_BUTTON_MIN_SIZE[1])),
    )
}

fn compact_danger_button(ui: &mut egui::Ui, text: &str) -> egui::Response {
    ui.add(
        egui::Button::new(egui::RichText::new(text).color(red(ui))).min_size(egui::vec2(
            COMPACT_BUTTON_MIN_SIZE[0],
            COMPACT_BUTTON_MIN_SIZE[1],
        )),
    )
}

/// Dialog close button. Kept compact but with the same height as action buttons.
fn close_button(ui: &mut egui::Ui) -> egui::Response {
    ui.add(
        egui::Button::new(egui::RichText::new("×").size(18.0))
            .min_size(egui::vec2(CLOSE_BUTTON_SIZE[0], CLOSE_BUTTON_SIZE[1])),
    )
}

/// Copy button with a transient "已复制" label, so every copy is acknowledged.
fn copy_button(ui: &mut egui::Ui, key: &str, label: &str, text: &str, hover: &str) -> bool {
    copy_button_sized(ui, key, label, text, hover, true)
}

/// Copy button using the standard (not small) button size.
fn copy_button_sized(
    ui: &mut egui::Ui,
    key: &str,
    label: &str,
    text: &str,
    hover: &str,
    small: bool,
) -> bool {
    if small {
        copy_button_custom(ui, key, label, text, hover, [0.0, 0.0], 0.0)
    } else {
        copy_button_custom(
            ui,
            key,
            label,
            text,
            hover,
            BUTTON_MIN_SIZE,
            0.0,
        )
    }
}

/// Copy button with an explicit row size and label font size (0 = default).
fn copy_button_custom(
    ui: &mut egui::Ui,
    key: &str,
    label: &str,
    text: &str,
    hover: &str,
    size: [f32; 2],
    font_size: f32,
) -> bool {
    let now = ui.input(|i| i.time);
    let id = egui::Id::new(("copy-feedback", key));
    let copied_at = ui.ctx().data(|d| d.get_temp::<f64>(id));
    let show_done = copied_at.map(|t| now - t < 1.5).unwrap_or(false);
    let shown = if show_done { "已复制" } else { label };
    let response = if size == [0.0, 0.0] {
        ui.small_button(shown)
    } else {
        let text = if font_size > 0.0 {
            egui::RichText::new(shown).size(font_size)
        } else {
            egui::RichText::new(shown)
        };
        ui.add(
            egui::Button::new(text).min_size(egui::vec2(size[0], size[1])),
        )
    };
    let response = if hover.is_empty() {
        response
    } else {
        response.on_hover_text(hover)
    };
    let clicked = response.clicked();
    if clicked {
        ui.ctx().copy_text(text.to_string());
        ui.ctx().data_mut(|d| d.insert_temp(id, now));
    }
    if clicked || show_done {
        ui.ctx().request_repaint_after(Duration::from_millis(100));
    }
    clicked
}

fn primary_button(ui: &mut egui::Ui, text: &str) -> egui::Response {
    ui.add(
        egui::Button::new(egui::RichText::new(text).color(egui::Color32::WHITE))
            .fill(accent(ui))
            .min_size(egui::vec2(BUTTON_MIN_SIZE[0], BUTTON_MIN_SIZE[1])),
    )
}

fn danger_button(ui: &mut egui::Ui, text: &str) -> egui::Response {
    ui.add(
        egui::Button::new(egui::RichText::new(text).color(red(ui)))
            .min_size(egui::vec2(BUTTON_MIN_SIZE[0], BUTTON_MIN_SIZE[1])),
    )
}

fn destructive_button(ui: &mut egui::Ui, text: &str) -> egui::Response {
    ui.add(
        egui::Button::new(egui::RichText::new(text).color(egui::Color32::WHITE))
            .fill(egui::Color32::from_rgb(176, 54, 48))
            .min_size(egui::vec2(BUTTON_MIN_SIZE[0], BUTTON_MIN_SIZE[1])),
    )
}

fn chip(ui: &mut egui::Ui, text: &str, color: egui::Color32) {
    egui::Frame::NONE
        .fill(color.gamma_multiply(0.18))
        .corner_radius(6)
        .inner_margin(egui::Margin::symmetric(9, 3))
        .show(ui, |ui| {
            ui.label(egui::RichText::new(text).color(color).small().strong());
        });
}

/// Fixed size shared by every action button in a table row, so 复制/预加载/卸载/详情
/// always line up.
const TABLE_BUTTON: [f32; 2] = [76.0, 26.0];

fn table_button(ui: &mut egui::Ui, text: &str) -> egui::Response {
    ui.add_sized(
        TABLE_BUTTON,
        egui::Button::new(egui::RichText::new(text).size(12.5)),
    )
}

/// Destructive table action (卸载): red fill with white text.
fn table_danger_button(ui: &mut egui::Ui, text: &str) -> egui::Response {
    ui.add_sized(
        TABLE_BUTTON,
        egui::Button::new(egui::RichText::new(text).size(12.5).color(egui::Color32::WHITE))
            .fill(egui::Color32::from_rgb(176, 54, 48)),
    )
}

/// Copy button at the exact table-row size.
fn table_copy_button(
    ui: &mut egui::Ui,
    key: &str,
    label: &str,
    text: &str,
    hover: &str,
) -> bool {
    copy_button_custom(ui, key, label, text, hover, TABLE_BUTTON, 12.5)
}

/// Open a URL in the browser. UI acceptance tests point
/// `FLASHCLI_DESKTOP_TEST_LINKS` at a file so the click is real but no browser
/// window is launched; production behavior is unchanged.
fn open_external(url: &str) -> Result<(), String> {
    if let Some(path) = std::env::var_os("FLASHCLI_DESKTOP_TEST_LINKS") {
        use std::io::Write;
        let mut file = std::fs::OpenOptions::new()
            .create(true)
            .append(true)
            .open(&path)
            .map_err(|err| err.to_string())?;
        writeln!(file, "{url}").map_err(|err| err.to_string())?;
        return Ok(());
    }
    webbrowser::open(url).map_err(|err| err.to_string())
}

/// Pick the log export destination. UI acceptance tests point
/// `FLASHCLI_DESKTOP_TEST_EXPORT_DIR` at a temp directory so the native file
/// dialog is skipped while the real export job still runs.
fn export_log_path(default_name: &str) -> Option<std::path::PathBuf> {
    if let Some(dir) = std::env::var_os("FLASHCLI_DESKTOP_TEST_EXPORT_DIR") {
        return Some(std::path::PathBuf::from(dir).join(default_name));
    }
    rfd::FileDialog::new()
        .set_title("保存完整日志")
        .set_file_name(default_name)
        .add_filter("日志", &["log", "txt"])
        .save_file()
}

fn accent(ui: &egui::Ui) -> egui::Color32 {
    if ui.visuals().dark_mode {
        egui::Color32::from_rgb(55, 148, 255)
    } else {
        egui::Color32::from_rgb(26, 115, 232)
    }
}

fn green(ui: &egui::Ui) -> egui::Color32 {
    if ui.visuals().dark_mode {
        egui::Color32::from_rgb(78, 201, 176)
    } else {
        egui::Color32::from_rgb(16, 124, 16)
    }
}

fn red(ui: &egui::Ui) -> egui::Color32 {
    if ui.visuals().dark_mode {
        egui::Color32::from_rgb(244, 135, 113)
    } else {
        egui::Color32::from_rgb(196, 43, 28)
    }
}

// ---------- data ----------

fn parse_models(v: &Value, system: Option<&Value>) -> Vec<ModelRow> {
    let mut loaded: HashMap<String, (String, i64, String)> = HashMap::new();
    // `/api/v1/models` returns a fresh `loaded` array; fall back to the system
    // snapshot for older payloads that only carried it under /system.
    let loaded_items = v["loaded"]
        .as_array()
        .or_else(|| system.and_then(|s| s["loaded"].as_array()));
    if let Some(items) = loaded_items {
        for m in items {
            if let Some(name) = m["model"].as_str() {
                loaded.insert(
                    name.to_string(),
                    (
                        m["endpoint"].as_str().unwrap_or("").to_string(),
                        m["pid"].as_i64().unwrap_or(0),
                        m["loaded_at"].as_str().unwrap_or("").to_string(),
                    ),
                );
            }
        }
    }
    v["models"]
        .as_array()
        .map(|items| {
            items
                .iter()
                .map(|m| {
                    let name = m["model"].as_str().unwrap_or("").to_string();
                    let info = loaded.get(&name).cloned();
                    let resident_state = m["resident"].as_str().unwrap_or("");
                    let resident_loaded = matches!(resident_state, "ready" | "busy");
                    ModelRow {
                        name,
                        requested: m["requested"].as_str().unwrap_or("").to_string(),
                        bundle_ref: m["bundle_ref"].as_str().unwrap_or("").to_string(),
                        model_name: m["weights_repo"].as_str().unwrap_or("").to_string(),
                        weights_source: m["weights_source"].as_str().unwrap_or("").to_string(),
                        weights_revision: m["weights_revision"].as_str().unwrap_or("").to_string(),
                        bundle_ready: m["bundle_cached"].as_bool().unwrap_or(false),
                        weights_ready: m["weights_cached"].as_bool().unwrap_or(false),
                        serve: m["serve"].as_bool().unwrap_or(false),
                        bundle_bytes: m["bundle_bytes"].as_f64().unwrap_or(0.0),
                        runtime_id: m["runtime_id"].as_str().unwrap_or("").to_string(),
                        runtime_bytes: m["runtime_bytes"].as_f64().unwrap_or(0.0),
                        weights_bytes: m["weights_bytes"].as_f64().unwrap_or(0.0),
                        weights_key: m["weights_key"].as_str().unwrap_or("").to_string(),
                        runtime_cache_bytes: m["runtime_cache_bytes"].as_f64().unwrap_or(0.0),
                        runtime_cache_capacity_bytes: m["runtime_cache_capacity_bytes"]
                            .as_f64()
                            .unwrap_or(0.0),
                        runtime_cache_over_capacity: m["runtime_cache_over_capacity"]
                            .as_bool()
                            .unwrap_or(false),
                        loaded: info.is_some() || resident_loaded,
                        endpoint: info.as_ref().map(|i| i.0.clone()).unwrap_or_default(),
                        pid: info.as_ref().map(|i| i.1).unwrap_or(0),
                        loaded_at: info.as_ref().map(|i| i.2.clone()).unwrap_or_default(),
                        capabilities: m["capabilities"].as_array().map(|items| {
                            items
                                .iter()
                                .filter_map(|c| c.as_str().map(str::to_string))
                                .collect()
                        }),
                        owned_by: m["owned_by"].as_str().unwrap_or("").to_string(),
                        variant: m["variant"].as_str().unwrap_or("").to_string(),
                        cache_key: m["cache_key"].as_str().unwrap_or("").to_string(),
                        directory: m["directory"].as_str().unwrap_or("").to_string(),
                        last_used: m["last_used"].as_str().unwrap_or("").to_string(),
                        preload: m["preload"].as_str().unwrap_or("").to_string(),
                        resident: resident_state.to_string(),
                        active_requests: m["active_requests"].as_i64().unwrap_or(0),
                    }
                })
                .collect()
        })
        .unwrap_or_default()
}

fn parse_catalog(v: &Value) -> (Vec<HubRepo>, i64, i64) {
    let total = v["total"].as_i64().unwrap_or(0);
    let organization_id = v["organization_id"].as_i64().unwrap_or(0);
    let repos = v["repos"]
        .as_array()
        .map(|items| {
            items
                .iter()
                .map(|r| HubRepo {
                    namespace: r["namespace"].as_str().unwrap_or("").to_string(),
                    name: r["name"].as_str().unwrap_or("").to_string(),
                    model_name: r["model_name"].as_str().unwrap_or("").to_string(),
                    platform: r["platform"]["display_name"]
                        .as_str()
                        .filter(|s| !s.is_empty())
                        .or_else(|| r["platform"]["name"].as_str())
                        .unwrap_or("")
                        .to_string(),
                    tags: r["tags"]
                        .as_array()
                        .map(|tags| {
                            tags.iter()
                                .filter_map(|t| t["name"].as_str().map(str::to_string))
                                .collect()
                        })
                        .unwrap_or_default(),
                    version: r["version"].as_str().unwrap_or("").to_string(),
                    versions: r["version_count"].as_i64().unwrap_or(0),
                    downloads: r["downloads"].as_i64().unwrap_or(0),
                    updated: short_date(r["updated_at"].as_str().unwrap_or("")),
                    hardware: r["gpu_models"]
                        .as_array()
                        .map(|items| {
                            items
                                .iter()
                                .filter_map(|g| g["name"].as_str().map(str::to_string))
                                .collect()
                        })
                        .unwrap_or_default(),
                })
                .collect()
        })
        .unwrap_or_default();
    (repos, total, organization_id)
}

fn parse_storage(v: &Value) -> (Vec<(String, String)>, f64, HashMap<String, f64>) {
    let mut total = 0.0;
    let mut sizes = HashMap::new();
    let rows = v["areas"]
        .as_array()
        .map(|items| {
            items
                .iter()
                .map(|a| {
                    let bytes = a["bytes"].as_f64().unwrap_or(0.0);
                    // Rollup rows are already included in another area; show
                    // them but never add them to the total.
                    if !a["rollup"].as_bool().unwrap_or(false) {
                        total += bytes;
                    }
                    let raw = a["name"].as_str().unwrap_or("");
                    sizes.insert(raw.to_string(), bytes);
                    (storage_label(raw).to_string(), fmt_bytes(bytes))
                })
                .collect()
        })
        .unwrap_or_default();
    (rows, total, sizes)
}

// cache_target_bytes is the size shown for the `cache` cleanup target: the
// tooling areas plus the old-device/unidentifiable model cache that the same
// request removes.
fn cache_target_bytes(sizes: &HashMap<String, f64>) -> f64 {
    ["cache", "python", "tools", "stale_models"]
        .iter()
        .map(|key| sizes.get(*key).copied().unwrap_or(0.0))
        .sum()
}

fn storage_label(name: &str) -> &str {
    match name {
        "bundles" => "Bundle",
        "models" => "权重",
        "runtimes" => "模型运行时",
        "cache" => "共享缓存",
        "stale_models" => "旧设备模型缓存",
        "runtime_cache" => "运行时缓存",
        "tools" => "工具",
        "python" => "Python",
        other => other,
    }
}

fn push_point(points: &mut Vec<[f64; 2]>, x: f64, y: f32) {
    points.push([x, y as f64]);
    if points.len() > 600 {
        points.remove(0);
    }
}

// ---------- threads ----------

fn start_ws(tx: Sender<Event>, ctx: egui::Context) {
    std::thread::spawn(move || {
        let mut reconnect_fails = 0;
        loop {
            let ws_url = if let Some(rest) = api_base().strip_prefix("http://") {
                format!("ws://{rest}/api/v1/ws")
            } else if let Some(rest) = api_base().strip_prefix("https://") {
                format!("wss://{rest}/api/v1/ws")
            } else {
                format!("{}/api/v1/ws", api_base())
            };
            match ewebsock::connect(ws_url, ewebsock::Options::default()) {
                Ok((_sender, receiver)) => {
                    reconnect_fails = 0;
                    loop {
                        let mut closed = false;
                        while let Some(event) = receiver.try_recv() {
                            match event {
                                ewebsock::WsEvent::Message(ewebsock::WsMessage::Text(text)) => {
                                    if let Ok(v) = serde_json::from_str::<Value>(&text) {
                                        match v["type"].as_str().unwrap_or("") {
                                            "system" => {
                                                let _ = tx.send(Event::System(v["data"].clone()));
                                            }
                                            "models" => {
                                                let _ = tx.send(Event::Models(v["data"].clone()));
                                            }
                                            "storage" => {
                                                let _ = tx.send(Event::Storage(v["data"].clone()));
                                            }
                                            "mirror" => {
                                                let _ = tx.send(Event::Mirror(v["data"].clone()));
                                            }
                                            "logs" => {
                                                let lines = v["data"]["lines"]
                                                    .as_array()
                                                    .map(|items| {
                                                        items
                                                            .iter()
                                                            .filter_map(|l| l.as_str())
                                                            .map(str::to_string)
                                                            .collect()
                                                    })
                                                    .unwrap_or_default();
                                                let _ = tx.send(Event::LogLines(lines));
                                            }
                                            "job" => {
                                                let data = &v["data"];
                                                let kind =
                                                    data["type"].as_str().unwrap_or("").to_string();
                                                // App install/prepare progress is polled by
                                                // follow_app_job; feeding it here would also
                                                // drive the model-loading progress bar.
                                                if kind.starts_with("app-") {
                                                    ctx.request_repaint();
                                                    continue;
                                                }
                                                let verb = match kind.as_str() {
                                                    "preload" => "加载",
                                                    _ => "准备",
                                                };
                                                let _ = tx.send(Event::Job(JobEvent {
                                                    phase: data["event"]["phase"]
                                                        .as_str()
                                                        .unwrap_or("")
                                                        .to_string(),
                                                    message: data["event"]["message"]
                                                        .as_str()
                                                        .unwrap_or("")
                                                        .to_string(),
                                                    state: data["state"]
                                                        .as_str()
                                                        .unwrap_or("")
                                                        .to_string(),
                                                    verb: verb.to_string(),
                                                    reference: data["model"]
                                                        .as_str()
                                                        .unwrap_or("")
                                                        .to_string(),
                                                    authoritative: false,
                                                }));
                                            }
                                            _ => {}
                                        }
                                        ctx.request_repaint();
                                    }
                                }
                                ewebsock::WsEvent::Closed | ewebsock::WsEvent::Error(_) => {
                                    closed = true;
                                    break;
                                }
                                _ => {}
                            }
                        }
                        if closed {
                            break;
                        }
                        std::thread::sleep(Duration::from_millis(100));
                    }
                }
                Err(_) => {
                    reconnect_fails += 1;
                    if reconnect_fails >= 3 {
                        let _ = tx.send(Event::ServiceDown);
                    }
                    let _ = tx.send(Event::Status(String::new()));
                    std::thread::sleep(Duration::from_secs(2));
                }
            }
        }
    });
}

#[derive(Clone, Copy)]
enum Action {
    Start,
    Stop { stop_wsl: bool },
    EnableAutostart,
    DisableAutostart { keep_stopped: bool },
}

impl Action {
    fn label(self) -> &'static str {
        match self {
            Action::Start => "正在启动服务…",
            Action::Stop { .. } => "正在停止服务…",
            Action::EnableAutostart => "正在启用开机启动…",
            Action::DisableAutostart { .. } => "正在禁用开机启动…",
        }
    }
}

fn spawn_action(tx: Sender<Event>, ctx: egui::Context, action: Action) {
    std::thread::spawn(move || {
        let _ = tx.send(Event::OpBusy(action.label().into()));
        ctx.request_repaint();
        let autostart = match action {
            Action::EnableAutostart => Some(true),
            Action::DisableAutostart { .. } => Some(false),
            _ => None,
        };
        let result = match action {
            Action::Start => match start_service() {
                Ok(message) => {
                    let mut ready = false;
                    for _ in 0..16 {
                        if let Some(v) = get_json("/api/v1/system") {
                            let _ = tx.send(Event::System(v));
                            ready = true;
                            break;
                        }
                        std::thread::sleep(Duration::from_millis(500));
                    }
                    if ready {
                        Ok(message)
                    } else {
                        Err("服务启动命令已执行，但健康检查超时".into())
                    }
                }
                Err(err) => Err(err),
            },
            Action::Stop { stop_wsl } => match stop_service(stop_wsl) {
                Ok(message) => {
                    let _ = tx.send(Event::ServiceDown);
                    Ok(message)
                }
                Err(err) => Err(err),
            },
            Action::EnableAutostart => set_autostart(true),
            Action::DisableAutostart { keep_stopped } => match set_autostart(false) {
                Ok(message) => {
                    if keep_stopped {
                        if let Err(err) = stop_service(false) {
                            Err(format!("{message}；停止服务失败：{err}"))
                        } else {
                            let _ = tx.send(Event::ServiceDown);
                            Ok(message)
                        }
                    } else {
                        Ok(message)
                    }
                }
                Err(err) => Err(err),
            },
        };
        if result.is_ok() {
            if let Some(state) = autostart {
                let _ = tx.send(Event::Autostart(state));
            }
            if matches!(
                action,
                Action::EnableAutostart | Action::DisableAutostart { .. }
            ) {
                if let Some(v) = get_json("/api/v1/system") {
                    let _ = tx.send(Event::System(v));
                }
            }
        }
        let ok = result.is_ok();
        let _ = tx.send(Event::OpDone(result));
        ctx.request_repaint();
        if ok && !matches!(action, Action::Stop { .. }) {
            if let Some(v) = get_json("/api/v1/models") {
                let _ = tx.send(Event::Models(v));
            }
            if let Some(v) = get_json("/api/v1/storage") {
                let _ = tx.send(Event::Storage(v));
            }
            ctx.request_repaint();
        }
    });
}

/// Endpoint for a running app/model job. Empty ids are ignored.
fn cancel_endpoint(id: &str) -> Option<String> {
    if id.is_empty() {
        return None;
    }
    Some(format!("/api/v1/jobs/{id}/cancel"))
}

/// Ask the daemon to cancel a running app/model job. The job poller receives
/// the terminal (failed/canceled) state and updates the UI.
fn cancel_job(id: &str) {
    let Some(path) = cancel_endpoint(id) else {
        return;
    };
    std::thread::spawn(move || {
        let _ = post_json_timeout(&path, &serde_json::json!({}), 10);
    });
}

fn spawn_job(
    tx: Sender<Event>,
    ctx: egui::Context,
    ref_str: String,
    force: bool,
    verb: &'static str,
    repo: Option<String>,
    refresh: bool,
) {
    std::thread::spawn(move || {
        let event_ref = ref_str.clone();
        let _ = tx.send(Event::Job(JobEvent {
            phase: "prepare".into(),
            message: format!("提交{verb}任务"),
            state: "running".into(),
            verb: verb.to_string(),
            reference: event_ref.clone(),
            authoritative: true,
        }));
        let mut body = serde_json::json!({
            "model": ref_str,
            "force": force,
        });
        if refresh {
            body["refresh"] = serde_json::json!(true);
        }
        if let Some(repo) = repo {
            body["repo"] = serde_json::json!(repo);
        }
        match post_json("/api/v1/models/preload", &body) {
            Ok(v) => {
                // A refreshed model id may resolve to a new version; follow the
                // reported model id so the UI highlights the pulled model.
                let resolved = v["model"].as_str().unwrap_or("").trim().to_string();
                let event_ref = if resolved.is_empty() {
                    event_ref
                } else {
                    resolved
                };
                let job = v["job_id"].as_str().unwrap_or("");
                if job.is_empty() {
                    let _ = tx.send(Event::Job(JobEvent {
                        phase: "done".into(),
                        message: String::new(),
                        state: "done".into(),
                        verb: verb.to_string(),
                        reference: event_ref,
                        authoritative: true,
                    }));
                } else {
                    follow_model_job(tx.clone(), ctx.clone(), job.to_string(), verb, event_ref);
                }
            }
            Err(e) => {
                let _ = tx.send(Event::Job(JobEvent {
                    phase: "failed".into(),
                    message: e,
                    state: "failed".into(),
                    verb: verb.to_string(),
                    reference: event_ref,
                    authoritative: true,
                }));
            }
        }
        ctx.request_repaint();
    });
}

/// Follow a model preload/pull job over HTTP. The WebSocket job feed can miss
/// the terminal event (or not be connected), which used to leave the desktop
/// showing "下载中" forever. Polling is authoritative, and a stalled job fails
/// with a visible timeout instead of spinning indefinitely.
fn follow_model_job(
    tx: Sender<Event>,
    ctx: egui::Context,
    job_id: String,
    verb: &'static str,
    reference: String,
) {
    std::thread::spawn(move || {
        let _ = tx.send(Event::ModelJobId(job_id.clone()));
        const STALL_TIMEOUT: Duration = Duration::from_secs(300);
        const TOTAL_TIMEOUT: Duration = Duration::from_secs(7200);
        let started = Instant::now();
        let mut last_event = 0usize;
        let mut last_progress = Instant::now();
        loop {
            let Some(job) = get_json_timeout(&format!("/api/v1/jobs/{job_id}"), 20) else {
                let _ = tx.send(Event::Job(JobEvent {
                    phase: "failed".into(),
                    message: "任务状态读取失败（flashserver 可能已停止）".into(),
                    state: "failed".into(),
                    verb: verb.to_string(),
                    reference: reference.clone(),
                    authoritative: true,
                }));
                ctx.request_repaint();
                return;
            };
            let events = job["events"].as_array().cloned().unwrap_or_default();
            if events.len() > last_event {
                last_event = events.len();
                last_progress = Instant::now();
            }
            let last = events.last();
            let phase = last
                .and_then(|ev| ev["phase"].as_str())
                .unwrap_or("")
                .to_string();
            let message = last
                .and_then(|ev| ev["message"].as_str())
                .unwrap_or("")
                .to_string();
            let state = job["state"].as_str().unwrap_or("");
            let done = state == "done" || state == "failed" || state == "canceled";
            let _ = tx.send(Event::Job(JobEvent {
                phase: phase.clone(),
                message: message.clone(),
                state: if done { state.to_string() } else { "running".to_string() },
                verb: verb.to_string(),
                reference: reference.clone(),
                authoritative: true,
            }));
            ctx.request_repaint();
            if done {
                return;
            }
            if last_progress.elapsed() > STALL_TIMEOUT {
                let _ = tx.send(Event::Job(JobEvent {
                    phase: "failed".into(),
                    message: format!("任务超时：{} 秒没有新进展", STALL_TIMEOUT.as_secs()),
                    state: "failed".into(),
                    verb: verb.to_string(),
                    reference: reference.clone(),
                    authoritative: true,
                }));
                ctx.request_repaint();
                return;
            }
            if started.elapsed() > TOTAL_TIMEOUT {
                let _ = tx.send(Event::Job(JobEvent {
                    phase: "failed".into(),
                    message: format!("任务超时：超过 {} 分钟", TOTAL_TIMEOUT.as_secs() / 60),
                    state: "failed".into(),
                    verb: verb.to_string(),
                    reference: reference.clone(),
                    authoritative: true,
                }));
                ctx.request_repaint();
                return;
            }
            std::thread::sleep(Duration::from_millis(500));
        }
    });
}


fn app_os_key() -> &'static str {
    match std::env::consts::OS {
        "macos" => "darwin",
        other => other,
    }
}

fn app_arch_key() -> &'static str {
    match std::env::consts::ARCH {
        "x86_64" => "x86_64",
        "aarch64" => "arm64",
        other => other,
    }
}

/// Merge one job event. A new action (verb change or a job that had finished)
/// must not keep the previous verb/log: stop-then-start used to show 正在停止
/// while the start was already running.
fn apply_job_event(job: &mut AppJobState, verb: &str, line: &str, running: bool) {
    if !job.running || job.verb != verb {
        job.verb = verb.to_string();
        job.phase = default_app_job_phase(verb);
        job.percent = None;
        job.log.clear();
    }
    if !line.is_empty() {
        append_app_log(&mut job.log, line);
        // A new stage starts with its own progress; the previous stage's
        // percentage (e.g. a finished download) must not stay at 100%.
        let phase = app_job_phase(line, &job.phase);
        if phase != job.phase {
            job.phase = phase;
            job.percent = None;
        }
        if let Some(pct) = parse_pct(line) {
            job.percent = Some(pct);
        }
    }
    job.running = running;
}

fn app_setup_scripts(manifest: &Value) -> Vec<AppSetupScript> {
    manifest["setup"]["scripts"]
        .as_array()
        .map(|scripts| {
            scripts
                .iter()
                .filter_map(|script| {
                    let key = script["key"].as_str().filter(|s| !s.is_empty())?;
                    let url = script["url"].as_str().filter(|s| !s.is_empty())?;
                    Some(AppSetupScript {
                        key: key.to_string(),
                        url: url.to_string(),
                        sha256: script["sha256"].as_str().unwrap_or("").to_string(),
                    })
                })
                .collect()
        })
        .unwrap_or_default()
}

/// Last start/install output kept on the daemon app state. A restored app has
/// no desktop job, so the detail pane falls back to this.
fn app_last_log(detail: &Value) -> Vec<String> {
    detail["local"]["last_log"]
        .as_array()
        .map(|items| {
            items
                .iter()
                .filter_map(|v| v.as_str())
                .map(display_text)
                .collect()
        })
        .unwrap_or_default()
}

fn client_home() -> String {
    std::env::var("USERPROFILE")
        .or_else(|_| std::env::var("HOME"))
        .unwrap_or_default()
}

fn display_path(path: &str) -> String {
    display_text(path)
}

/// Abbreviate the current OS user's home prefix for human-facing desktop
/// text. Raw logs and API values keep full paths; diagnostic export continues
/// to fetch the original log from the daemon.
fn display_text(text: &str) -> String {
    shorten_user_home_paths(text, &client_home(), cfg!(windows))
}

/// Pure core of desktop display-path shortening. `windows` is explicit so
/// tests can cover both path families on either host.
fn shorten_user_home_paths(text: &str, home: &str, windows: bool) -> String {
    let mut normalized = home.trim().to_string();
    while normalized.len() > 1
        && (normalized.ends_with('/') || (windows && normalized.ends_with('\\')))
        && !(windows && normalized.len() <= 3)
    {
        normalized.pop();
    }
    if normalized.is_empty()
        || normalized == "/"
        || (windows && (normalized.len() <= 3 || normalized.ends_with(':')))
    {
        return text.to_string();
    }
    let mut needles = if windows {
        vec![
            normalized.replace('/', "\\"),
            normalized.replace('\\', "/"),
        ]
    } else {
        vec![normalized]
    };
    needles.sort_by(|a, b| b.len().cmp(&a.len()));
    needles.dedup();

    let bytes = text.as_bytes();
    let mut out = String::with_capacity(text.len());
    let mut index = 0;
    let mut changed = false;
    while index < bytes.len() {
        let mut matched: Option<&str> = None;
        for needle in &needles {
            let end = index + needle.len();
            if end <= bytes.len()
                && display_fold_eq(&bytes[index..end], needle.as_bytes(), windows)
                && display_boundary_before(text, index, windows)
                && display_boundary_after(text, end, windows)
            {
                matched = Some(needle);
                break;
            }
        }
        if let Some(needle) = matched {
            out.push('~');
            index += needle.len();
            changed = true;
            continue;
        }
        let ch = text[index..].chars().next().unwrap_or('\u{fffd}');
        let size = ch.len_utf8();
        out.push_str(&text[index..index + size]);
        index += size;
    }
    if changed { out } else { text.to_string() }
}

fn display_fold_eq(a: &[u8], b: &[u8], windows: bool) -> bool {
    a.len() == b.len()
        && a.iter().zip(b).all(|(&left, &right)| {
            if windows {
                left.to_ascii_lowercase() == right.to_ascii_lowercase()
            } else {
                left == right
            }
        })
}

fn display_boundary_before(text: &str, index: usize, windows: bool) -> bool {
    if index == 0 {
        return true;
    }
    let prev = text[..index].chars().next_back().unwrap_or('\0');
    if prev.is_alphanumeric() || matches!(prev, '_' | '-' | '.' | '/') {
        return false;
    }
    !(windows && prev == '\\')
}

fn display_boundary_after(text: &str, index: usize, windows: bool) -> bool {
    if index >= text.len() {
        return true;
    }
    let next = text[index..].chars().next().unwrap_or('\0');
    if next == '/' || (windows && next == '\\') {
        return true;
    }
    !(next.is_alphanumeric() || matches!(next, '_' | '-' | '.'))
}

fn install_command(manifest: &Value) -> Option<String> {
    let key = app_platform_command_key(manifest)?;
    manifest["install"]["commands"][key.as_str()]
        .as_str()
        .map(|s| s.to_string())
}

/// The `install.commands` key the host uses for this build (`os/arch` then `os`).
fn app_platform_command_key(manifest: &Value) -> Option<String> {
    let commands = manifest["install"]["commands"].as_object()?;
    let os = app_os_key();
    let arch = app_arch_key();
    let exact = format!("{os}/{arch}");
    if commands.contains_key(&exact) {
        Some(exact)
    } else if commands.contains_key(os) {
        Some(os.to_string())
    } else {
        None
    }
}

/// Every declared install command, sorted by platform key (current one is
/// highlighted by the UI via `app_platform_command_key`).
fn app_install_commands(manifest: &Value) -> Vec<(String, String)> {
    let mut out: Vec<(String, String)> = manifest["install"]["commands"]
        .as_object()
        .map(|commands| {
            commands
                .iter()
                .filter_map(|(key, value)| value.as_str().map(|cmd| (key.clone(), cmd.to_string())))
                .collect()
        })
        .unwrap_or_default();
    out.sort_by(|a, b| a.0.cmp(&b.0));
    out
}

/// `https://…/cover.png` from a list row or manifest; empty values are ignored.
fn app_cover_url(app: &Value) -> Option<String> {
    app["cover_url"]
        .as_str()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
}

/// Return cover URLs that should be fetched for this app list. Ready textures
/// and in-flight downloads are reused on normal list updates; a failed URL is
/// retried on the next refresh, and a full/manual refresh re-fetches every URL.
fn cover_urls_to_fetch(
    apps: &[Value],
    covers: &HashMap<String, AppCover>,
    force: bool,
) -> Vec<String> {
    let mut wanted = Vec::new();
    let mut seen = HashSet::new();
    for app in apps {
        if let Some(url) = app_cover_url(app) {
            if !seen.insert(url.clone()) {
                continue;
            }
            if force {
                wanted.push(url);
                continue;
            }
            match covers.get(&url) {
                Some(AppCover::Loading) | Some(AppCover::Ready(_)) => {}
                Some(AppCover::Failed) | None => wanted.push(url),
            }
        }
    }
    wanted
}

fn csv_list(value: &Value) -> String {
    value
        .as_array()
        .map(|list| {
            list.iter()
                .filter_map(|item| item.as_str())
                .collect::<Vec<_>>()
                .join(", ")
        })
        .unwrap_or_default()
}

/// Key of an app row from the list response: `name:version`.
fn app_list_key(app: &Value) -> String {
    app_reference(
        app["name"].as_str().unwrap_or(""),
        app["version"].as_str().unwrap_or(""),
    )
}

/// Default model id of an application list row. The current API sends `model`;
/// older servers only send the legacy `bundle` key, which still carries the
/// model id under the current contract.
fn app_list_model(app: &Value) -> Option<String> {
    app["model_bundles"]
        .as_array()
        .and_then(|bundles| {
            bundles
                .iter()
                .find(|b| b["is_default"].as_bool().unwrap_or(false))
                .or_else(|| bundles.first())
        })
        .and_then(|b| b["model"].as_str().or_else(|| b["bundle"].as_str()))
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(str::to_string)
}

/// Unique non-empty `domain` values from a list response in a stable order:
/// the known product categories first, then any extras alphabetically.
fn app_domains(list: &[Value]) -> Vec<String> {
    const ORDER: [&str; 3] = ["通用Agent", "专用Agent", "音视频制作"];
    let mut seen: Vec<String> = Vec::new();
    for app in list {
        // Older flashserver builds expose `domain`; current FlashHub uses
        // `category` and the server normalizes it, but accept both.
        let raw = app["domain"]
            .as_str()
            .or_else(|| app["category"].as_str());
        if let Some(domain) = raw.map(str::trim).filter(|s| !s.is_empty()) {
            if !seen.iter().any(|known| known == domain) {
                seen.push(domain.to_string());
            }
        }
    }
    let mut known: Vec<String> = ORDER
        .iter()
        .filter(|name| seen.iter().any(|domain| domain == *name))
        .map(|name| name.to_string())
        .collect();
    let mut extras: Vec<String> = seen
        .into_iter()
        .filter(|domain| !ORDER.contains(&domain.as_str()))
        .collect();
    extras.sort_by(|a, b| a.to_lowercase().cmp(&b.to_lowercase()));
    known.extend(extras);
    known
}

/// True when the manifest's platform command is a download page, not a script.
fn is_url_command(command: &str) -> bool {
    let c = command.trim().to_ascii_lowercase();
    c.starts_with("http://") || c.starts_with("https://")
}

/// True when `supported.os` / `supported.arch` include this build's platform.
fn app_platform_supported(manifest: &Value) -> bool {
    let listed = |key: &str, want: &str| {
        manifest["supported"][key]
            .as_array()
            .map(|list| list.iter().any(|v| v.as_str() == Some(want)))
            .unwrap_or(false)
    };
    listed("os", app_os_key()) && listed("arch", app_arch_key())
}

const APP_CARD_WIDTH: f32 = 160.0;
const APP_CARD_COVER_HEIGHT: f32 = 80.0;
const APP_CARD_PADDING: f32 = 8.0;
const APP_COVER_TEXTURE_PX: u32 = 256;

/// One application card: cover, name, version · domain, installed badge.
fn app_card(
    ui: &mut egui::Ui,
    app: &Value,
    selected: bool,
    cover: Option<&egui::TextureHandle>,
    job: Option<&AppJobState>,
) -> egui::Response {
    let dark = ui.visuals().dark_mode;
    let fill = if selected {
        if dark {
            egui::Color32::from_rgb(34, 52, 68)
        } else {
            egui::Color32::from_rgb(232, 242, 252)
        }
    } else if dark {
        egui::Color32::from_rgb(30, 32, 36)
    } else {
        egui::Color32::from_rgb(250, 250, 252)
    };
    let stroke = if selected {
        egui::Stroke::new(1.0_f32, accent(ui))
    } else if dark {
        egui::Stroke::new(1.0_f32, egui::Color32::from_rgb(52, 56, 62))
    } else {
        egui::Stroke::new(1.0_f32, egui::Color32::from_rgb(222, 226, 232))
    };
    let name = app["display_name"]
        .as_str()
        .filter(|s| !s.is_empty())
        .or_else(|| app["name"].as_str())
        .unwrap_or("?");
    let description = app["description"]
        .as_str()
        .filter(|s| !s.is_empty())
        .unwrap_or("");
    let installed = app["installed"].as_bool().unwrap_or(false);
    let inner_width = APP_CARD_WIDTH - APP_CARD_PADDING * 2.0;
    let inner = egui::Frame::NONE
        .fill(fill)
        .stroke(stroke)
        .corner_radius(6)
        .inner_margin(egui::Margin::same(APP_CARD_PADDING as i8))
        .show(ui, |ui| {
            ui.set_width(inner_width);
            ui.vertical(|ui| {
                ui.set_width(inner_width);
                app_cover_widget(ui, cover, inner_width, APP_CARD_COVER_HEIGHT, name);
                ui.add_space(4.0);
                ui.horizontal(|ui| {
                    ui.add(
                        egui::Label::new(egui::RichText::new(name).strong().size(12.0))
                            .truncate(),
                    );
                    if job.map(|j| j.running).unwrap_or(false) {
                        ui.label(egui::RichText::new("安装中").size(10.0).color(accent(ui)));
                    } else if installed {
                        ui.label(egui::RichText::new("已安装").size(10.0).color(green(ui)));
                    }
                });
                let version = app["version"].as_str().unwrap_or("");
                let domain = app["domain"]
                    .as_str()
                    .or_else(|| app["category"].as_str())
                    .unwrap_or("");
                let line = if domain.is_empty() {
                    version.to_string()
                } else {
                    format!("{version} · {domain}")
                };
                ui.add(
                    egui::Label::new(egui::RichText::new(line).size(10.0).weak()).truncate(),
                );
                match job.filter(|j| j.running) {
                    Some(job) => {
                        let pct = job
                            .percent
                            .map(|p| format!(" {p:.0}%"))
                            .unwrap_or_default();
                        ui.add(
                            egui::Label::new(
                                egui::RichText::new(format!(
                                    "{} · {}{}",
                                    job.verb, job.phase, pct
                                ))
                                .size(10.0)
                                .color(accent(ui)),
                            )
                            .truncate(),
                        );
                        let bar = match job.percent {
                            Some(pct) => egui::ProgressBar::new((pct / 100.0).clamp(0.0, 1.0))
                                .desired_height(3.0)
                                .fill(accent(ui)),
                            None => egui::ProgressBar::new(0.0)
                                .desired_height(3.0)
                                .fill(accent(ui))
                                .animate(true),
                        };
                        ui.add(bar);
                    }
                    None => {
                        if !description.is_empty() {
                            ui.add(
                                egui::Label::new(
                                    egui::RichText::new(description).size(10.0).weak(),
                                )
                                .truncate(),
                            );
                        }
                    }
                }
            });
        });
    let response = inner.response.interact(egui::Sense::click());
    if description.is_empty() {
        response.on_hover_cursor(egui::CursorIcon::PointingHand)
    } else {
        response
            .on_hover_cursor(egui::CursorIcon::PointingHand)
            .on_hover_text(description)
    }
}

/// Cover image scaled to fit the slot (aspect ratio kept, whole image visible)
/// on a muted tile, or a placeholder with the app's first character.
fn app_cover_widget(
    ui: &mut egui::Ui,
    cover: Option<&egui::TextureHandle>,
    width: f32,
    height: f32,
    fallback: &str,
) {
    let (slot, _) = ui.allocate_exact_size(egui::vec2(width, height), egui::Sense::hover());
    ui.painter()
        .rect_filled(slot, 4, ui.visuals().faint_bg_color);
    match cover {
        Some(texture) => {
            let original = texture.size_vec2();
            let scale = (width / original.x).min(height / original.y);
            let display = original * scale;
            let rect = egui::Rect::from_center_size(slot.center(), display);
            ui.put(
                rect,
                egui::Image::new(egui::load::SizedTexture::new(texture.id(), display))
                    .corner_radius(4),
            );
        }
        None => {
            let initial: String = fallback.chars().next().map(|c| c.to_string()).unwrap_or_default();
            ui.painter().text(
                slot.center(),
                egui::Align2::CENTER_CENTER,
                initial,
                egui::FontId::proportional(height.min(width) * 0.4),
                ui.visuals().weak_text_color(),
            );
        }
    }
}

fn app_section(ui: &mut egui::Ui, title: &str) {
    ui.add_space(10.0);
    ui.separator();
    ui.label(egui::RichText::new(title).strong());
    ui.add_space(2.0);
}

fn app_field(ui: &mut egui::Ui, key: &str, value: &str) {
    if value.trim().is_empty() {
        return;
    }
    ui.horizontal_wrapped(|ui| {
        ui.label(egui::RichText::new(key).small().weak());
        ui.label(egui::RichText::new(value).small());
    });
}

fn app_mono(ui: &mut egui::Ui, value: &str) {
    ui.add(egui::Label::new(egui::RichText::new(value).monospace().small()).wrap());
}


/// Model ids the install will prepare (every `default: true` entry).
fn default_app_bundles(manifest: &Value) -> Vec<String> {
    manifest["model"]["bundles"]
        .as_array()
        .map(|list| {
            list.iter()
                .filter(|b| b["default"].as_bool().unwrap_or(false))
                .filter_map(|b| {
                    b["model"]
                        .as_str()
                        .or_else(|| b["bundle"].as_str())
                        .map(|s| s.to_string())
                })
                .collect()
        })
        .unwrap_or_default()
}

/// Install request body for the daemon.
///
/// The application is installed on the client OS, so the desktop runs the
/// command itself and tells the daemon `client` (already handled) or `skip`
/// (do not run it). The daemon gets the client platform for the manifest check
/// and only installs the application and prepares its models.
fn app_install_body(version: &str, ran_script: bool, force: bool) -> Value {
    serde_json::json!({
        "version": version,
        "install_command": if ran_script { "client" } else { "skip" },
        "client_os": app_os_key(),
        "client_arch": app_arch_key(),
        "force": force,
    })
}

/// Human label + colour for an app state (shown next to the app key).
fn app_state_badge(state: &str, ui: &egui::Ui) -> Option<(&'static str, egui::Color32)> {
    Some(match state {
        "ready" => ("已配置", green(ui)),
        "prepared" => ("已安装", ui.visuals().weak_text_color()),
        "failed" => ("失败", red(ui)),
        "canceled" => ("已取消", ui.visuals().weak_text_color()),
        "preparing" => ("准备中…", accent(ui)),
        "configuring" => ("配置中…", accent(ui)),
        "installing" => ("安装中…", accent(ui)),
        _ => return None,
    })
}

/// Replace the `local` block of an app detail with fresh state (None = not
/// installed).
fn merge_detail_local(detail: &mut Value, state: Option<Value>) {
    let local = state.unwrap_or_else(|| Value::Object(Default::default()));
    if let Some(obj) = detail.as_object_mut() {
        obj.insert("local".to_string(), local);
    }
}

/// Update one app row in the list overlay.
fn merge_list_state(app: &mut Value, installed: bool, state: &str) {
    if let Some(obj) = app.as_object_mut() {
        obj.insert("installed".to_string(), Value::Bool(installed));
        obj.insert("state".to_string(), Value::String(state.to_string()));
    }
}

/// Job reference in the same shape the daemon reports: `name[:version]`.
fn app_reference(name: &str, version: &str) -> String {
    if version.is_empty() {
        name.to_string()
    } else {
        format!("{name}:{version}")
    }
}

/// Append a job log line, ignoring the duplicate the poller re-reads.
fn append_app_log(log: &mut String, line: &str) {
    let shortened = display_text(line);
    let line = shortened.trim_end();
    if line.is_empty() {
        return;
    }
    if log.lines().last() == Some(line) {
        return;
    }
    log.push_str(line);
    log.push('\n');
    const MAX_LINES: usize = 300;
    let lines = log.lines().count();
    if lines > MAX_LINES {
        let skip = lines - MAX_LINES;
        let rest: Vec<&str> = log.lines().skip(skip).collect();
        *log = rest.join("\n");
        log.push('\n');
    }
}

/// The last `count` log lines, for the detail pane.
fn app_log_tail(log: &str, count: usize) -> Vec<String> {
    let all: Vec<&str> = log.lines().filter(|l| !l.trim().is_empty()).collect();
    let start = all.len().saturating_sub(count);
    all[start..].iter().map(|l| l.to_string()).collect()
}

/// Filter the log view by a case-insensitive substring. Returns the visible
/// text plus (total lines, matched lines); an empty query keeps every line.
fn log_lines_matching(text: &str, query: &str) -> (String, usize, usize) {
    let all: Vec<&str> = text.lines().collect();
    let total = all.len();
    let needle = query.trim().to_lowercase();
    if needle.is_empty() {
        return (text.to_string(), total, total);
    }
    let matched: Vec<&str> = all
        .into_iter()
        .filter(|line| line.to_lowercase().contains(&needle))
        .collect();
    (matched.join("\n"), total, matched.len())
}

/// Install phase for a progress line (keeps the previous phase when the line
/// carries no step information).
/// Status line above the app grid: name the application action first, then the
/// current sub-step (for example "正在准备 Grok CLI 应用 · 模型 xxx 准备中").
fn app_job_status_text(job: &AppJobState, label: &str, pct: &str) -> String {
    let action = match job.verb.as_str() {
        "准备模型" => "准备",
        "应用配置" => "配置",
        _ => "安装",
    };
    format!(
        "正在{action} {label} 应用 · {}{pct}",
        app_job_subitem(job)
    )
}

fn app_job_subitem(job: &AppJobState) -> String {
    // Only a model id from daemon state is shown. Log text is not parsed for
    // identity: an older daemon may still put an internal bundle ref there.
    let model = job.model.clone();
    let preparing = match &model {
        Some(id) => format!("模型 {id} 准备中"),
        None => "准备模型".to_string(),
    };
    match job.verb.as_str() {
        "准备模型" => preparing,
        "应用配置" => "应用配置".to_string(),
        _ => match job.phase.as_str() {
            "准备模型" => preparing,
            "校验完整性" => "校验完整性".to_string(),
            "安装应用" => "安装应用".to_string(),
            "完成" => "完成".to_string(),
            other => other.to_string(),
        },
    }
}

fn app_job_phase(line: &str, current: &str) -> String {    let lower = line.to_ascii_lowercase();
    if line.starts_with("Application:")
        || lower.contains("install command")
        || line.contains("安装程序")
        || line.starts_with("$ ")
    {
        "安装应用".to_string()
    } else if lower.contains("preparing model") || line.contains("准备模型") {
        "准备模型".to_string()
    } else if lower.contains("verifying") || lower.contains("assembling") || lower.contains("sha256") {
        "校验完整性".to_string()
    } else if lower.contains("installed ") || lower.contains("connection:") {
        "完成".to_string()
    } else {
        current.to_string()
    }
}

fn default_app_job_phase(verb: &str) -> String {
    match verb {
        "准备模型" => "准备模型",
        "应用配置" => "应用配置",
        _ => "安装应用",
    }
    .to_string()
}

fn transitional_verb(state: &str) -> Option<&'static str> {
    match state {
        "preparing" => Some("准备"),
        "installing" => Some("安装"),
        "configuring" => Some("配置"),
        _ => None,
    }
}

fn app_model_ref(detail: &Value) -> Option<String> {
    detail["local"]["models"]
        .as_array()
        .and_then(|models| {
            models.iter().find_map(|model| {
                model["model"]
                    .as_str()
                    .filter(|s| !s.is_empty())
                    .map(|s| s.to_string())
            })
        })
        .or_else(|| {
            detail["manifest"]["model"]["bundles"]
                .as_array()
                .and_then(|bundles| {
                    bundles
                        .iter()
                        .find(|b| b["default"].as_bool().unwrap_or(false))
                        .or_else(|| bundles.first())
                })
                .and_then(|b| {
                    b["model"]
                        .as_str()
                        .or_else(|| b["bundle"].as_str())
                        .map(|s| s.to_string())
                })
        })
}

fn app_identity(detail: &Value) -> (String, String) {
    let manifest = &detail["manifest"];
    let name = detail["name"]
        .as_str()
        .filter(|s| !s.is_empty())
        .or_else(|| manifest["name"].as_str())
        .unwrap_or("")
        .to_string();
    let version = detail["version"]
        .as_str()
        .filter(|s| !s.is_empty())
        .or_else(|| manifest["version"].as_str())
        .unwrap_or("")
        .to_string();
    (name, version)
}

/// Download one cover; the UI thread decodes and uploads it as a texture.
fn spawn_app_cover(tx: Sender<Event>, ctx: egui::Context, epoch: u64, url: String) {
    std::thread::spawn(move || {
        let agent = agent_builder()
            .timeout(Duration::from_secs(20))
            .build();
        let bytes = match agent
            .get(&url)
            .set("Cache-Control", "no-cache")
            .set("Pragma", "no-cache")
            .call()
        {
            Ok(resp) => {
                let mut buf = Vec::new();
                let mut reader = resp.into_reader();
                match std::io::Read::read_to_end(&mut reader, &mut buf) {
                    Ok(_) => Some(buf),
                    Err(err) => {
                        eprintln!("flashcli-desktop: failed reading cover {url}: {err}");
                        None
                    }
                }
            }
            Err(err) => {
                eprintln!("flashcli-desktop: failed downloading cover {url}: {err}");
                None
            }
        };
        let _ = tx.send(Event::AppCover(url, epoch, bytes));
        ctx.request_repaint();
    });
}

fn decode_cover(ctx: &egui::Context, url: &str, bytes: &[u8]) -> Option<egui::TextureHandle> {
    let image = image::load_from_memory(bytes).ok()?;
    let thumb = image
        .thumbnail(APP_COVER_TEXTURE_PX, APP_COVER_TEXTURE_PX)
        .to_rgba8();
    let size = [thumb.width() as usize, thumb.height() as usize];
    let pixels = egui::ColorImage::from_rgba_unmultiplied(size, thumb.as_raw());
    Some(ctx.load_texture(url.to_string(), pixels, egui::TextureOptions::LINEAR))
}

fn spawn_apps(
    tx: Sender<Event>,
    ctx: egui::Context,
    search: String,
    domain: String,
    req: u64,
) {
    std::thread::spawn(move || {
        let mut params = vec![("page_size", "100".to_string())];
        if !search.trim().is_empty() {
            params.push(("search", search.trim().to_string()));
        }
        if !domain.trim().is_empty() {
            params.push(("domain", domain.trim().to_string()));
        }
        match get_json_query("/api/v1/apps", &params) {
            Some(v) => {
                let list = v["apps"].as_array().cloned().unwrap_or_default();
                let _ = tx.send(Event::Apps(list, req));
            }
            None => {
                let _ = tx.send(Event::AppsError(
                    "无法获取应用列表：请确认 flashserver 正在运行".to_string(),
                    req,
                ));
            }
        }
        ctx.request_repaint();
    });
}

/// Fetch `/api/v1/apps/{name}/status` (local only) and update the detail.
fn spawn_app_state(
    tx: Sender<Event>,
    ctx: egui::Context,
    name: String,
    version: String,
) {
    std::thread::spawn(move || {
        let key = app_reference(&name, &version);
        let mut path = format!("/api/v1/apps/{name}/status");
        if !version.is_empty() {
            path.push_str(&format!("?version={version}"));
        }
        let url = format!("{}{}", api_base(), path);
        let agent = agent_builder()
            .timeout(Duration::from_secs(20))
            .build();
        match agent.get(&url).call() {
            Ok(resp) => {
                if let Ok(v) = resp.into_json::<Value>() {
                    let _ = tx.send(Event::AppLocal {
                        key,
                        state: Some(v),
                    });
                }
            }
            Err(ureq::Error::Status(404, _)) => {
                // Uninstalled: clear the local state.
                let _ = tx.send(Event::AppLocal { key, state: None });
            }
            Err(_) => {}
        }
        ctx.request_repaint();
    });
}

fn spawn_app_detail(
    tx: Sender<Event>,
    ctx: egui::Context,
    name: String,
    version: String,
) {
    std::thread::spawn(move || {
        let path = if version.is_empty() {
            format!("/api/v1/apps/{name}")
        } else {
            format!("/api/v1/apps/{name}?version={version}")
        };
        match get_json(&path) {
            Some(v) => {
                let _ = tx.send(Event::AppDetail(v));
            }
            None => {
                let _ = tx.send(Event::AppDetailError("无法获取应用详情".to_string()));
            }
        }
        ctx.request_repaint();
    });
}

fn spawn_app_action(
    tx: Sender<Event>,
    ctx: egui::Context,
    name: String,
    version: String,
    action: &'static str,
    setup_scripts: Vec<String>,
) {
    let reference = app_reference(&name, &version);
    let verb = action_label(action).to_string();
    // The application lifecycle is install -> prepare models -> run setup.
    // There is no start/stop step: the gateway scheduler owns resident models.
    let _ = tx.send(Event::AppJob {
        verb: verb.clone(),
        reference: reference.clone(),
        line: String::new(),
        running: true,
    });
    std::thread::spawn(move || {
        let path = format!("/api/v1/apps/{name}/setup?async=1");
        let body = serde_json::json!({
            "setup_scripts": setup_scripts,
            "client_home": client_home(),
        });
        match post_json_timeout(&path, &body, 180) {
            Ok(v) => {
                if let Some(job_id) = v["job_id"].as_str().filter(|id| !id.is_empty()) {
                    follow_app_job(
                        tx.clone(),
                        ctx.clone(),
                        job_id.to_string(),
                        verb,
                        reference,
                    );
                    return;
                }
                let message = v["state"]
                    .as_str()
                    .map(|s| s.to_string())
                    .unwrap_or_else(|| "完成".to_string());
                let _ = tx.send(Event::AppAction(verb, Ok(message)));
            }
            Err(err) => {
                let _ = tx.send(Event::AppJob {
                    verb: verb.clone(),
                    reference: reference.clone(),
                    line: format!("失败: {err}"),
                    running: false,
                });
                let _ = tx.send(Event::AppAction(verb, Err(err)));
            }
        }
        ctx.request_repaint();
    });
}

/// `force` re-runs an already installed app; `run_script` records the user's
/// explicit decision in the confirmation dialog.
fn spawn_app_install(
    tx: Sender<Event>,
    ctx: egui::Context,
    name: String,
    version: String,
    action: AppInstallAction,
    force: bool,
) {
    std::thread::spawn(move || {
        let verb = "安装".to_string();
        let reference = app_reference(&name, &version);
        let fail = |err: String| {
            // Close the job (so the pane stops spinning) and keep the reason in
            // the log, not only in the transient toast.
            let _ = tx.send(Event::AppJob {
                verb: verb.clone(),
                reference: reference.clone(),
                line: format!("失败: {err}"),
                running: false,
            });
            let _ = tx.send(Event::AppAction(verb.clone(), Err(err)));
            ctx.request_repaint();
        };
        // The application lives on the client OS (for example a Windows exe),
        // while the models stay in WSL. Install it here, then let the daemon
        // prepare/start the models with install_command=client.
        let handled = match &action {
            AppInstallAction::Skip => false,
            AppInstallAction::RunScript(command) => {
                let _ = tx.send(Event::AppJob {
                    verb: verb.clone(),
                    reference: reference.clone(),
                    line: format!("$ {command}"),
                    running: true,
                });
                if let Err(err) = run_local_command(&tx, &ctx, &verb, &reference, command) {
                    fail(err);
                    return;
                }
                true
            }
            AppInstallAction::Installer { url, kind } => {
                if let Err(err) =
                    download_and_run_installer(&tx, &ctx, &verb, &reference, url, *kind)
                {
                    fail(err);
                    return;
                }
                true
            }
        };
        let path = format!("/api/v1/apps/{name}/install");
        let body = app_install_body(&version, handled, force);
        match post_json_timeout(&path, &body, 120) {
            Ok(v) => match v["job_id"].as_str().filter(|id| !id.is_empty()) {
                Some(job_id) => {
                    follow_app_job(tx.clone(), ctx.clone(), job_id.to_string(), verb, reference);
                }
                None => {
                    let _ = tx.send(Event::AppAction(verb, Ok("完成".to_string())));
                }
            },
            Err(err) => fail(err),
        }
        ctx.request_repaint();
    });
}

/// Download an installer URL and run it, reporting progress into the job log.
fn download_and_run_installer(
    tx: &Sender<Event>,
    ctx: &egui::Context,
    verb: &str,
    reference: &str,
    url: &str,
    kind: InstallerKind,
) -> Result<(), String> {
    use std::io::{Read, Write};

    if !installer_supported_here(kind) {
        return Err("该安装包不适用于当前操作系统".to_string());
    }

    let file_name = installer_file_name(url, kind);
    let dir = std::env::temp_dir().join("flashcli-apps");
    std::fs::create_dir_all(&dir).map_err(|e| format!("无法创建临时目录: {e}"))?;
    let dest = dir.join(&file_name);

    let log = |line: String| {
        let _ = tx.send(Event::AppJob {
            verb: verb.to_string(),
            reference: reference.to_string(),
            line,
            running: true,
        });
        ctx.request_repaint();
    };
    let cached = std::fs::metadata(&dest)
        .ok()
        .map(|m| m.len())
        .filter(|n| *n > 0);
    if let Some(size) = cached {
        // A cancelled/failed run leaves the installer behind; do not download
        // it again (the installer verifies its own integrity).
        log(format!(
            "复用已下载的安装程序（{}）：{}",
            fmt_bytes(size as f64),
            dest.display()
        ));
    } else {
        log(format!("下载安装程序 {url}"));

        let host = url
            .split("://")
            .nth(1)
            .and_then(|rest| rest.split('/').next())
            .unwrap_or(url);
        let agent = agent_builder()
            .timeout_connect(Duration::from_secs(20))
            .timeout_read(Duration::from_secs(60))
            .timeout_write(Duration::from_secs(60))
            .build();
        // One retry: large installer downloads often fail on a flaky connection.
        let mut response = None;
        for attempt in 0..2 {
            match agent.get(url).call() {
                Ok(resp) => {
                    response = Some(resp);
                    break;
                }
                Err(ureq::Error::Status(code, _)) => {
                    return Err(format!("下载失败（{host}）：HTTP {code}"));
                }
                Err(err) => {
                    if attempt == 1 {
                        return Err(format!(
                            "下载失败（{host}）：{err}。可稍后重试，或复制链接手动下载。"
                        ));
                    }
                    log(format!("下载中断（{err}），正在重试…"));
                    std::thread::sleep(Duration::from_secs(2));
                }
            }
        }
        let response = response.ok_or_else(|| format!("下载失败（{host}）"))?;
        let total: Option<u64> = response
            .header("Content-Length")
            .and_then(|v| v.parse().ok());
        let mut reader = response.into_reader();
        // Write to a .part file first so an interrupted download never looks
        // like a complete installer.
        let part = dir.join(format!("{file_name}.part"));
        let _ = std::fs::remove_file(&part);
        let mut file =
            std::fs::File::create(&part).map_err(|e| format!("无法写入 {file_name}: {e}"))?;
        let mut buf = vec![0_u8; 64 * 1024];
        let mut written: u64 = 0;
        let mut last_pct: Option<i64> = None;
        let mut last_log = std::time::Instant::now();
        let mut last_bytes: u64 = 0;
        loop {
            let read = reader
                .read(&mut buf)
                .map_err(|e| format!("下载中断（{host}）：{e}。可重试，或复制链接手动下载。"))?;
            if read == 0 {
                break;
            }
            file.write_all(&buf[..read])
                .map_err(|e| format!("写入失败: {e}"))?;
            written += read as u64;
            let pct = total
                .filter(|t| *t > 0)
                .map(|t| ((written * 100 / t).min(100)) as i64);
            // Update every 1% or every 2 s (a big installer can take minutes and
            // a stalled percentage should still show the transfer moving).
            let advanced = matches!((pct, last_pct), (Some(now), Some(prev)) if now > prev);
            let due = last_log.elapsed() >= Duration::from_secs(2);
            if advanced || due {
                let secs = last_log.elapsed().as_secs_f64().max(0.001);
                let speed = (written.saturating_sub(last_bytes)) as f64 / secs;
                let line = match (pct, total) {
                    (Some(pct), Some(total)) => format!(
                        "下载中 {pct}%（{} / {}，{}/s）",
                        fmt_bytes(written as f64),
                        fmt_bytes(total as f64),
                        fmt_bytes(speed)
                    ),
                    _ => {
                        format!("下载中 {}（{}/s）", fmt_bytes(written as f64), fmt_bytes(speed))
                    }
                };
                log(line);
                last_pct = pct;
                last_bytes = written;
                last_log = std::time::Instant::now();
            }
        }
        drop(file);
        std::fs::rename(&part, &dest).map_err(|e| format!("保存安装程序失败: {e}"))?;
        log(format!(
            "已下载 {}（{}）",
            dest.display(),
            fmt_bytes(written as f64)
        ));
    }

    #[cfg(unix)]
    use std::os::unix::fs::PermissionsExt;
    let status = match kind {
        InstallerKind::Exe => {
            if !cfg!(windows) {
                return Err("该安装程序只能在 Windows 上运行".to_string());
            }
            std::process::Command::new(&dest)
                .status()
                .map_err(|e| format!("无法运行安装程序: {e}"))?
        }
        InstallerKind::Msi => {
            if !cfg!(windows) {
                return Err("该安装程序只能在 Windows 上运行".to_string());
            }
            std::process::Command::new("msiexec")
                .arg("/i")
                .arg(&dest)
                .status()
                .map_err(|e| format!("无法运行 msiexec: {e}"))?
        }
        InstallerKind::Dmg | InstallerKind::Pkg => {
            if !cfg!(target_os = "macos") {
                return Err("该安装包只能在 macOS 上运行".to_string());
            }
            std::process::Command::new("open")
                .arg(&dest)
                .status()
                .map_err(|e| format!("无法打开安装包: {e}"))?
        }
        InstallerKind::AppImage => {
            if !cfg!(target_os = "linux") {
                return Err("AppImage 只能在 Linux 上运行".to_string());
            }
            #[cfg(unix)]
            {
                let mut perms = std::fs::metadata(&dest)
                    .map_err(|e| format!("无法读取安装程序: {e}"))?
                    .permissions();
                perms.set_mode(perms.mode() | 0o111);
                std::fs::set_permissions(&dest, perms)
                    .map_err(|e| format!("无法设置可执行权限: {e}"))?;
            }
            std::process::Command::new(&dest)
                .status()
                .map_err(|e| format!("无法运行安装程序: {e}"))?
        }
        InstallerKind::Deb => {
            if !cfg!(target_os = "linux") {
                return Err("该安装包只能在 Linux 上运行".to_string());
            }
            std::process::Command::new("pkexec")
                .args(["apt-get", "install", "-y", "--no-install-recommends"])
                .arg(&dest)
                .status()
                .map_err(|e| format!("无法运行 pkexec（请安装 polkit）: {e}"))?
        }
        InstallerKind::Rpm => {
            if !cfg!(target_os = "linux") {
                return Err("该安装包只能在 Linux 上运行".to_string());
            }
            std::process::Command::new("pkexec")
                .args(["rpm", "-Uvh"])
                .arg(&dest)
                .status()
                .map_err(|e| format!("无法运行 pkexec（请安装 polkit）: {e}"))?
        }
        InstallerKind::Page => return Err("不是安装程序".to_string()),
    };
    if !status.success() {
        return Err(match status.code() {
            Some(code) => format!("安装程序退出码 {code}"),
            None => "安装程序被终止".to_string(),
        });
    }
    log("安装程序已结束".to_string());
    Ok(())
}

/// Shell that runs an install command on the client OS.
fn local_command(command: &str) -> (String, Vec<String>) {
    if cfg!(windows) {
        (
            "powershell".to_string(),
            vec![
                "-NoProfile".to_string(),
                "-ExecutionPolicy".to_string(),
                "Bypass".to_string(),
                "-Command".to_string(),
                command.to_string(),
            ],
        )
    } else {
        ("sh".to_string(), vec!["-c".to_string(), command.to_string()])
    }
}

/// Run the install command locally, streaming its output into the app job log.
fn run_local_command(
    tx: &Sender<Event>,
    ctx: &egui::Context,
    verb: &str,
    reference: &str,
    command: &str,
) -> Result<(), String> {
    use std::io::{BufRead, BufReader};
    use std::process::{Command, Stdio};

    let (program, args) = local_command(command);
    let mut cmd = Command::new(&program);
    cmd.args(&args)
        .stdout(Stdio::piped())
        .stderr(Stdio::piped());
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        // 0x08000000 = CREATE_NO_WINDOW: no console flash for the GUI client.
        cmd.creation_flags(0x0800_0000);
    }
    let mut child = cmd
        .spawn()
        .map_err(|e| format!("无法启动 {program}: {e}"))?;

    let mut readers = Vec::new();
    if let Some(stdout) = child.stdout.take() {
        let tx = tx.clone();
        let ctx = ctx.clone();
        let verb = verb.to_string();
        let reference = reference.to_string();
        readers.push(std::thread::spawn(move || {
            let mut seen = Vec::new();
            for line in BufReader::new(stdout).lines().map_while(Result::ok) {
                seen.push(line.clone());
                let _ = tx.send(Event::AppJob {
                    verb: verb.clone(),
                    reference: reference.clone(),
                    line,
                    running: true,
                });
                ctx.request_repaint();
            }
            seen
        }));
    }
    if let Some(stderr) = child.stderr.take() {
        let tx = tx.clone();
        let ctx = ctx.clone();
        let verb = verb.to_string();
        let reference = reference.to_string();
        readers.push(std::thread::spawn(move || {
            let mut seen = Vec::new();
            for line in BufReader::new(stderr).lines().map_while(Result::ok) {
                seen.push(line.clone());
                let _ = tx.send(Event::AppJob {
                    verb: verb.clone(),
                    reference: reference.clone(),
                    line,
                    running: true,
                });
                ctx.request_repaint();
            }
            seen
        }));
    }
    let mut output = Vec::new();
    for reader in readers {
        if let Ok(lines) = reader.join() {
            output.extend(lines);
        }
    }
    if output.len() > 20 {
        output = output.split_off(output.len() - 20);
    }
    let status = child
        .wait()
        .map_err(|e| format!("安装脚本状态读取失败: {e}"))?;
    if status.success() {
        return Ok(());
    }
    let Some(code) = status.code() else {
        return Err("安装脚本被终止".to_string());
    };
    let reason = if code == 127 {
        "exit 127：命令未找到".to_string()
    } else {
        format!("exit {code}")
    };
    let mut message = format!("安装脚本失败（{reason}）\n命令：{command}");
    if !output.is_empty() {
        message.push_str("\n输出：\n");
        message.push_str(&output.join("\n"));
    }
    Err(message)
}

fn spawn_app_uninstall(
    tx: Sender<Event>,
    ctx: egui::Context,
    name: String,
    version: String,
    purge_models: bool,
) {
    std::thread::spawn(move || {
        let mut path = format!("/api/v1/apps/{name}");
        let mut params: Vec<String> = Vec::new();
        if !version.is_empty() {
            params.push(format!("version={version}"));
        }
        if purge_models {
            params.push("purge_models=1".to_string());
        }
        if !params.is_empty() {
            path.push('?');
            path.push_str(&params.join("&"));
        }
        let verb = "卸载".to_string();
        let result = match delete_json(&path) {
            Ok(_) => Ok("已卸载".to_string()),
            Err(err) => Err(err),
        };
        let _ = tx.send(Event::AppAction(verb, result));
        ctx.request_repaint();
    });
}

/// Follow an install/prepare job over HTTP and stream its lines to the detail
/// pane. WebSocket job events are not used for app jobs (they would also drive
/// the model-loading progress bar).
fn follow_app_job(
    tx: Sender<Event>,
    ctx: egui::Context,
    job_id: String,
    verb: String,
    reference: String,
) {
    std::thread::spawn(move || {
        let _ = tx.send(Event::AppJobId {
            reference: reference.clone(),
            id: job_id.clone(),
        });
        let mut seen = 0usize;
        loop {
            let Some(job) = get_json_timeout(&format!("/api/v1/jobs/{job_id}"), 20) else {
                let _ = tx.send(Event::AppAction(
                    verb,
                    Err("任务状态读取失败（flashserver 可能已停止）".to_string()),
                ));
                ctx.request_repaint();
                return;
            };
            let events = job["events"].as_array().cloned().unwrap_or_default();
            for ev in events.iter().skip(seen) {
                let message = ev["message"].as_str().unwrap_or("");
                if !message.is_empty() {
                    let _ = tx.send(Event::AppJob {
                        verb: verb.clone(),
                        reference: reference.clone(),
                        line: message.to_string(),
                        running: true,
                    });
                }
            }
            seen = events.len();
            let state = job["state"].as_str().unwrap_or("");
            let done = state == "done" || state == "failed" || state == "canceled";
            let _ = tx.send(Event::AppJob {
                verb: verb.clone(),
                reference: reference.clone(),
                line: String::new(),
                running: !done,
            });
            ctx.request_repaint();
            if done {
                let result = match state {
                    "done" => Ok(format!("{verb}完成")),
                    "canceled" => Ok(format!("{verb}已取消")),
                    _ => Err(job["error"]
                        .as_str()
                        .filter(|e| !e.is_empty())
                        .unwrap_or("任务失败")
                        .to_string()),
                };
                // Keep the failure reason in the log too.
                if let Err(err) = &result {
                    let _ = tx.send(Event::AppJob {
                        verb: verb.clone(),
                        reference: reference.clone(),
                        line: format!("失败: {err}"),
                        running: false,
                    });
                }
                let _ = tx.send(Event::AppAction(verb, result));
                ctx.request_repaint();
                return;
            }
            std::thread::sleep(Duration::from_millis(400));
        }
    });
}

fn action_label(action: &str) -> &'static str {
    match action {
        "prepare" => "准备模型",
        "setup" => "应用配置",
        _ => "操作",
    }
}

fn spawn_catalog(tx: Sender<Event>, ctx: egui::Context, query: String, tag: Option<i64>) {
    std::thread::spawn(move || {
        let mut params = vec![
            ("page_size", "100".to_string()),
            ("sort", "updated".to_string()),
        ];
        if !query.is_empty() {
            params.push(("q", query));
        }
        if let Some(tag) = tag {
            params.push(("tag", tag.to_string()));
        }
        match get_json_query("/api/v1/catalog", &params) {
            Some(v) if v["repos"].is_array() || v["repos"].is_null() => {
                let (repos, total, _organization_id) = parse_catalog(&v);
                let _ = tx.send(Event::Catalog { repos, total });
            }
            Some(v) => {
                let _ = tx.send(Event::HubError(
                    v["error"]
                        .as_str()
                        .unwrap_or("FlashHub 请求失败")
                        .to_string(),
                ));
            }
            None => {
                let _ = tx.send(Event::HubError(
                    "无法连接 FlashHub，请检查网络或代理设置".to_string(),
                ));
            }
        }
        ctx.request_repaint();
    });
}

fn spawn_hub_detail(
    tx: Sender<Event>,
    ctx: egui::Context,
    key: String,
    model_path: String,
) {
    std::thread::spawn(move || {
        let path = format!("/api/v1/catalog/{model_path}");
        let result = match get_json_query(&path, &[("repo", key.clone())]) {
            Some(v) => Ok(v),
            None => Err("无法获取模型详情，请检查网络或代理设置".to_string()),
        };
        let _ = tx.send(Event::HubDetail { key, result });
        ctx.request_repaint();
    });
}

fn spawn_catalog_tags(tx: Sender<Event>, ctx: egui::Context) {
    std::thread::spawn(move || {
        let tags = get_json_timeout("/api/v1/catalog/tags", 20)
            .map(|v| {
                v["tags"]
                    .as_array()
                    .map(|items| {
                        items
                            .iter()
                            .filter_map(|t| {
                                Some((t["id"].as_i64()?, t["name"].as_str()?.to_string()))
                            })
                            .collect()
                    })
                    .unwrap_or_default()
            })
            .unwrap_or_default();
        let _ = tx.send(Event::CatalogTags(tags));
        ctx.request_repaint();
    });
}

/// Formats the clean API result. Skip reasons come from the daemon (`loaded`,
/// `busy`, `preloading`, or a resolver error) instead of a generic label.
fn format_clean_result(v: &Value) -> String {
    let freed = v["freed_bytes"].as_f64().unwrap_or(0.0);
    let results = v["results"].as_array().cloned().unwrap_or_default();
    let removed = results
        .iter()
        .filter(|r| r["removed"].as_bool().unwrap_or(false))
        .count();
    let skipped: Vec<&Value> = results
        .iter()
        .filter(|r| !r["skipped"].as_str().unwrap_or("").is_empty())
        .collect();
    let mut note = format!("已清理 {removed} 个模型，释放 {}", fmt_bytes(freed));
    if !skipped.is_empty() {
        let reasons: Vec<String> = skipped
            .iter()
            .map(|r| {
                let reason = match r["skipped"].as_str().unwrap_or("") {
                    "loaded" => "已启动",
                    "busy" => "推理中",
                    "preloading" => "正在预加载",
                    other => other,
                };
                let name = r["model"].as_str().filter(|s| !s.is_empty()).unwrap_or("");
                if name.is_empty() {
                    reason.to_string()
                } else {
                    format!("{name}: {reason}")
                }
            })
            .collect();
        note.push_str(&format!(
            "；跳过 {} 个（{}）",
            skipped.len(),
            reasons.join("、")
        ));
    }
    note
}

fn spawn_clean(tx: Sender<Event>, ctx: egui::Context, refs: Vec<String>) {
    std::thread::spawn(move || {
        let body = serde_json::json!({ "models": refs });
        let note = match post_json("/api/v1/models/clean", &body) {
            Ok(v) => format_clean_result(&v),
            Err(e) => format!("清理失败：{e}"),
        };
        let _ = tx.send(Event::CleanNote(note));
        if let Some(v) = get_json("/api/v1/models") {
            let _ = tx.send(Event::Models(v));
        }
        ctx.request_repaint();
    });
}

fn spawn_storage_clean(tx: Sender<Event>, ctx: egui::Context, targets: Vec<String>) {
    std::thread::spawn(move || {
        let body = serde_json::json!({ "targets": targets });
        let note = match post_json("/api/v1/storage/clean", &body) {
            Ok(v) => {
                let freed = v["freed_bytes"].as_f64().unwrap_or(0.0);
                format!("共享缓存已清理，释放 {}", fmt_bytes(freed))
            }
            Err(e) => format!("清理缓存失败：{e}"),
        };
        let _ = tx.send(Event::StorageNote(note));
        if let Some(v) = get_json("/api/v1/storage") {
            let _ = tx.send(Event::Storage(v));
        }
        ctx.request_repaint();
    });
}

fn spawn_set_mirror(tx: Sender<Event>, ctx: egui::Context, enabled: bool) {
    std::thread::spawn(move || {
        let body = serde_json::json!({ "mirror": { "enabled": enabled } });
        let mut last_error = String::new();
        for attempt in 0..6 {
            match patch_json_timeout("/api/v1/settings", &body, 15) {
                Ok(v) => {
                    let _ = tx.send(Event::Mirror(v["mirror"].clone()));
                    let _ = tx.send(Event::OpDone(Ok(if enabled {
                        "已启用国内镜像".into()
                    } else {
                        "已禁用国内镜像".into()
                    })));
                    ctx.request_repaint();
                    return;
                }
                Err(e) => {
                    last_error = e;
                    if attempt < 5 {
                        std::thread::sleep(Duration::from_secs(2));
                    }
                }
            }
        }
        let _ = tx.send(Event::OpDone(Err(format!(
            "镜像设置失败（已重试 6 次）：{last_error}"
        ))));
        ctx.request_repaint();
    });
}

fn spawn_settings(tx: Sender<Event>, ctx: egui::Context) {
    std::thread::spawn(move || {
        if let Some(v) = get_json("/api/v1/settings") {
            let _ = tx.send(Event::Settings(v));
        }
        ctx.request_repaint();
    });
}

fn spawn_patch_scheduler(
    tx: Sender<Event>,
    ctx: egui::Context,
    idle_seconds: u64,
    max_loaded: u32,
) {
    std::thread::spawn(move || {
        let body = serde_json::json!({
            "scheduler": {"idle_stop_seconds": idle_seconds, "max_loaded": max_loaded}
        });
        let result = patch_json_timeout("/api/v1/settings", &body, 20);
        let _ = tx.send(Event::SchedulerSaved(result));
        ctx.request_repaint();
    });
}

fn spawn_set_license_code(tx: Sender<Event>, ctx: egui::Context, code: String) {
    std::thread::spawn(move || {
        let requested = code.trim().to_string();
        let body = license_settings_body(&requested);
        let result = patch_json_timeout("/api/v1/settings", &body, 20);
        let _ = tx.send(Event::LicenseSaved { requested, result });
        ctx.request_repaint();
    });
}

fn license_settings_body(code: &str) -> Value {
    serde_json::json!({ "flashhub": { "license_code": code.trim() } })
}

fn parse_license_code(v: &Value) -> String {
    v["flashhub_report"]["license_code"]
        .as_str()
        .unwrap_or("")
        .trim()
        .to_string()
}

fn parse_idle_stop(v: &Value) -> String {
    v["scheduler"]["idle_stop_seconds"]
        .as_i64()
        .unwrap_or(600)
        .to_string()
}

fn parse_max_loaded(v: &Value) -> String {
    v["scheduler"]["max_loaded"]
        .as_i64()
        .unwrap_or(0)
        .to_string()
}

fn spawn_health(tx: Sender<Event>, ctx: egui::Context) {
    std::thread::spawn(move || {
        let up = get_json_timeout("/health", 2).is_some();
        let _ = tx.send(Event::Health(up));
        ctx.request_repaint();
    });
}

fn spawn_device_info(tx: Sender<Event>, ctx: egui::Context) {
    std::thread::spawn(move || {
        let result = fetch_device_info();
        let _ = tx.send(Event::DeviceInfo(result));
        ctx.request_repaint();
    });
}

fn spawn_preview_device_refresh(tx: Sender<Event>, ctx: egui::Context) {
    std::thread::spawn(move || {
        let result = (|| -> Result<bool, String> {
            let value = agent_call("GET", "/v1/runtime/refresh-device-id", None, 120)
                .map_err(|err| format!("检查设备 ID 变化失败：{}", err.hint()))?;
            value["changed"]
                .as_bool()
                .ok_or_else(|| "控制代理返回了无效的设备 ID 刷新预览".to_string())
        })();
        let _ = tx.send(Event::DeviceRefreshPreview(result));
        ctx.request_repaint();
    });
}

fn spawn_refresh_device_id(tx: Sender<Event>, ctx: egui::Context, previous_id: String) {
    std::thread::spawn(move || {
        let result = (|| -> Result<Value, String> {
            agent_call(
                "POST",
                "/v1/runtime/refresh-device-id",
                Some(&serde_json::json!({})),
                120,
            )
            .map_err(|err| format!("刷新设备 ID 失败：{}", err.hint()))?;
            let mut last = String::new();
            for _ in 0..30 {
                match fetch_device_info() {
                    Ok(value) => return Ok(value),
                    Err(err) => {
                        last = err;
                        std::thread::sleep(Duration::from_millis(500));
                    }
                }
            }
            Err(format!("设备 ID 已刷新，但读取新的设备信息失败：{last}"))
        })();
        let _ = tx.send(Event::DeviceRefresh {
            previous_id,
            result,
        });
        ctx.request_repaint();
    });
}

fn device_id_changed(previous_id: &str, data: &Value) -> bool {
    data["device_id"]
        .as_str()
        .is_some_and(|id| !id.is_empty() && id != previous_id)
}

fn fetch_device_info() -> Result<Value, String> {
    let agent = agent_builder()
        .timeout(Duration::from_secs(10))
        .build();
    match agent
        .get(&format!("{}/api/v1/device-info", api_base()))
        .call()
    {
        Ok(resp) => resp
            .into_json::<Value>()
            .map_err(|e| format!("解析设备信息失败：{e}")),
        Err(ureq::Error::Status(code, resp)) => {
            let detail = resp
                .into_string()
                .ok()
                .map(|text| text.trim().to_string())
                .filter(|text| !text.is_empty());
            Err(match (code, detail) {
                (403, Some(detail)) => format!("设备信息仅允许本机访问（HTTP 403）：{detail}"),
                (_, Some(detail)) => format!("读取设备信息失败（HTTP {code}）：{detail}"),
                (_, None) => format!("读取设备信息失败（HTTP {code}）"),
            })
        }
        Err(err) => Err(format!("无法连接 flashserver：{err}")),
    }
}

fn spawn_load_license_dialog(tx: Sender<Event>, ctx: egui::Context) {
    std::thread::spawn(move || {
        let result = fetch_device_info().map(|value| parse_license_code(&value));
        let _ = tx.send(Event::LicenseLoaded(result));
        ctx.request_repaint();
    });
}

fn spawn_models_refresh(tx: Sender<Event>, ctx: egui::Context) {
    std::thread::spawn(move || {
        if let Some(models) = get_json("/api/v1/models") {
            let _ = tx.send(Event::Models(models));
        }
        ctx.request_repaint();
    });
}

fn spawn_system_refresh(tx: Sender<Event>, ctx: egui::Context) {
    std::thread::spawn(move || {
        if let Some(sys) = get_json("/api/v1/system") {
            let _ = tx.send(Event::System(sys));
        }
        if let Some(models) = get_json("/api/v1/models") {
            let _ = tx.send(Event::Models(models));
        }
        ctx.request_repaint();
    });
}

fn spawn_unload(tx: Sender<Event>, ctx: egui::Context, ref_str: String, force: bool) {
    std::thread::spawn(move || {
        let body = unload_body(&ref_str, force);
        let status = match post_json("/api/v1/models/unload", &body) {
            Ok(_) => "已卸载".to_string(),
            Err(e) if force => format!("卸载失败：{e}"),
            Err(e) => format!("卸载失败（等待超时或模型仍在推理）：{e}"),
        };
        let _ = tx.send(Event::Status(status));
        ctx.request_repaint();
    });
}

/// Builds the unload request. The graceful path waits for active leases before
/// stopping; the forced path cancels them and stops the resident immediately.
fn unload_body(ref_str: &str, force: bool) -> Value {
    if force {
        serde_json::json!({ "model": ref_str, "force": true })
    } else {
        serde_json::json!({ "model": ref_str, "wait_seconds": 30 })
    }
}

fn spawn_logs(
    tx: Sender<Event>,
    ctx: egui::Context,
    since: Option<u64>,
    model_ref: Option<String>,
) {
    std::thread::spawn(move || {
        let mut params = vec![("lines", "300".to_string())];
        if let Some(ref model) = model_ref {
            params.push(("kind", "model".to_string()));
            params.push(("model", model.clone()));
        } else {
            params.push(("kind", "server".to_string()));
            if let Some(since) = since {
                params.push(("since", since.to_string()));
            }
        }
        let text = get_json_query("/api/v1/logs", &params).map(|v| {
            v["lines"]
                .as_array()
                .map(|lines| {
                    lines
                        .iter()
                        .filter_map(|l| l.as_str())
                        .collect::<Vec<_>>()
                        .join("\n")
                })
                .unwrap_or_default()
        });
        let _ = tx.send(Event::Logs(text));
        ctx.request_repaint();
    });
}

fn spawn_export_logs(
    tx: Sender<Event>,
    ctx: egui::Context,
    path: PathBuf,
    model_ref: Option<String>,
) {
    std::thread::spawn(move || {
        let result = (|| -> Result<(), String> {
            let agent = agent_builder()
                .timeout(Duration::from_secs(120))
                .build();
            let mut request = agent.get(&format!("{}/api/v1/logs/download", api_base()));
            request = match &model_ref {
                Some(model) => request.query("kind", "model").query("model", model),
                None => request.query("kind", "server"),
            };
            let resp = request.call().map_err(|e| e.to_string())?;
            let mut reader = resp.into_reader();
            let mut file = std::fs::File::create(&path).map_err(|e| e.to_string())?;
            std::io::copy(&mut reader, &mut file).map_err(|e| e.to_string())?;
            Ok(())
        })();
        let note = match result {
            Ok(()) => format!("已保存到 {}", path.display()),
            Err(err) => format!("保存失败：{err}"),
        };
        let _ = tx.send(Event::LogsNote(note));
        ctx.request_repaint();
    });
}

fn now_epoch() -> u64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_secs())
        .unwrap_or(0)
}

// ---------- HTTP / service ----------

/// Sort resolved addresses IPv4-first while keeping every IPv6 address for
/// IPv6-only hosts and as a fallback when no IPv4 endpoint accepts. `ureq` tries
/// the returned addresses in order, so a broken IPv6 route can no longer stall
/// a dual-stack request for the full timeout.
fn prefer_ipv4_addrs(addrs: Vec<SocketAddr>) -> Vec<SocketAddr> {
    let (mut v4, v6): (Vec<_>, Vec<_>) = addrs.into_iter().partition(|addr| addr.is_ipv4());
    v4.extend(v6);
    v4
}

fn resolve_prefer_ipv4(netloc: &str) -> std::io::Result<Vec<SocketAddr>> {
    let addrs: Vec<SocketAddr> = netloc.to_socket_addrs()?.collect();
    Ok(prefer_ipv4_addrs(addrs))
}

/// Shared `ureq` builder: every desktop HTTP client prefers IPv4 and still
/// falls back to IPv6. Local daemon/agent loopback addresses are unaffected.
fn agent_builder() -> ureq::AgentBuilder {
    ureq::AgentBuilder::new().resolver(resolve_prefer_ipv4)
}

fn agent() -> ureq::Agent {
    agent_builder()
        .timeout(Duration::from_secs(3))
        .build()
}

fn get_json(path: &str) -> Option<Value> {
    agent()
        .get(&format!("{}{}", api_base(), path))
        .call()
        .ok()?
        .into_json()
        .ok()
}

fn get_json_query(path: &str, params: &[(&str, String)]) -> Option<Value> {
    let mut request = agent_builder()
        .timeout(Duration::from_secs(20))
        .build()
        .get(&format!("{}{}", api_base(), path));
    for (key, value) in params {
        request = request.query(key, value);
    }
    request.call().ok()?.into_json().ok()
}

fn get_json_timeout(path: &str, secs: u64) -> Option<Value> {
    agent_builder()
        .timeout(Duration::from_secs(secs))
        .build()
        .get(&format!("{}{}", api_base(), path))
        .call()
        .ok()?
        .into_json()
        .ok()
}

fn post_json(path: &str, body: &Value) -> Result<Value, String> {
    post_json_timeout(path, body, 60)
}

fn put_json_timeout(path: &str, body: &Value, secs: u64) -> Result<Value, String> {
    let agent = agent_builder()
        .timeout(Duration::from_secs(secs))
        .build();
    match agent
        .put(&format!("{}{}", api_base(), path))
        .send_json(body)
    {
        Ok(resp) => resp.into_json::<Value>().map_err(|e| e.to_string()),
        Err(ureq::Error::Status(_, resp)) => Err(http_error_message(resp)),
        Err(e) => Err(e.to_string()),
    }
}

fn patch_json_timeout(path: &str, body: &Value, secs: u64) -> Result<Value, String> {
    let agent = agent_builder()
        .timeout(Duration::from_secs(secs))
        .build();
    match agent
        .patch(&format!("{}{}", api_base(), path))
        .send_json(body)
    {
        Ok(resp) => resp.into_json::<Value>().map_err(|e| e.to_string()),
        Err(ureq::Error::Status(_, resp)) => Err(http_error_message(resp)),
        Err(e) => Err(e.to_string()),
    }
}

fn post_json_timeout(path: &str, body: &Value, secs: u64) -> Result<Value, String> {
    let agent = agent_builder()
        .timeout(Duration::from_secs(secs))
        .build();
    match agent
        .post(&format!("{}{}", api_base(), path))
        .send_json(body)
    {
        Ok(resp) => resp.into_json::<Value>().map_err(|e| e.to_string()),
        Err(ureq::Error::Status(_, resp)) => Err(http_error_message(resp)),
        Err(e) => Err(e.to_string()),
    }
}

// Prefer the daemon's JSON `error` text over the raw body in toasts.
fn http_error_message(resp: ureq::Response) -> String {
    let text = resp.into_string().unwrap_or_default();
    if let Ok(v) = serde_json::from_str::<Value>(&text) {
        if let Some(err) = v["error"].as_str().filter(|e| !e.is_empty()) {
            return err.to_string();
        }
    }
    if text.is_empty() {
        "请求失败".to_string()
    } else {
        text
    }
}

fn delete_json(path: &str) -> Result<Value, String> {
    let agent = agent_builder()
        .timeout(Duration::from_secs(60))
        .build();
    match agent.delete(&format!("{}{}", api_base(), path)).call() {
        Ok(resp) => resp.into_json::<Value>().map_err(|e| e.to_string()),
        Err(ureq::Error::Status(_, resp)) => Err(http_error_message(resp)),
        Err(e) => Err(e.to_string()),
    }
}

fn spawn_model_options(tx: Sender<Event>, ctx: egui::Context, reference: String) {    std::thread::spawn(move || {
        let result = get_json_query("/api/v1/models/options", &[("model", reference.clone())])
            .ok_or_else(|| "读取启动参数失败：服务不可用".to_string());
        let _ = tx.send(Event::ModelOptions { reference, result });
        ctx.request_repaint();
    });
}

fn spawn_save_model_options(
    tx: Sender<Event>,
    ctx: egui::Context,
    reference: String,
    host: String,
    port: u16,
    options: HashMap<String, String>,
) {
    std::thread::spawn(move || {
        let body = serde_json::json!({
            "model": reference.clone(),
            "host": host,
            "port": port,
            "options": options,
        });
        let result = put_json_timeout("/api/v1/models/options", &body, 20);
        let _ = tx.send(Event::ModelOptionsSaved { reference, result });
        ctx.request_repaint();
    });
}

fn probe_body(model: &str) -> serde_json::Value {
    serde_json::json!({
        "model": model,
        "messages": [{ "role": "user", "content": "ping" }],
        "max_tokens": 8,
    })
}

/// Initial request-test log (method/URL, headers, model, request body).
fn format_probe_request(base: &str, reference: &str, body: &serde_json::Value) -> String {
    let url = format!("{}/v1/chat/completions", base.trim_end_matches('/'));
    let request = serde_json::to_string_pretty(body).unwrap_or_default();
    format!(
        "POST {url}\nContent-Type: application/json\n\n模型: {reference}\n\n请求体:\n{request}\n\n"
    )
}

/// Append the response/error and elapsed time to the live log.
fn format_probe_response(
    result: &Result<serde_json::Value, String>,
    elapsed: Duration,
) -> (bool, String) {
    match result {
        Ok(v) => {
            let response = serde_json::to_string_pretty(v).unwrap_or_default();
            (
                true,
                format!(
                    "响应: HTTP 200\n{response}\n\n耗时: {:.2}s",
                    elapsed.as_secs_f64()
                ),
            )
        }
        Err(error) => {
            let hint = if error.contains("resource_exhausted") || error.contains("no_placement") {
                "\n提示：显存不足。关闭占用显存的程序，或调低 flashserver 的 vram_headroom_mib 后重试。"
            } else {
                ""
            };
            (
                false,
                format!(
                    "响应: 失败\n{error}{hint}\n\n耗时: {:.2}s",
                    elapsed.as_secs_f64()
                ),
            )
        }
    }
}

/// Complete transcript (unit-test helper; the live log is built in two parts).
#[cfg(test)]
fn format_probe_log(
    base: &str,
    reference: &str,
    body: &serde_json::Value,
    result: &Result<serde_json::Value, String>,
    elapsed: Duration,
) -> (bool, String) {
    let initial = format_probe_request(base, reference, body);
    let (ok, response) = format_probe_response(result, elapsed);
    (ok, initial + &response)
}

// Sends one tiny chat completion through the OpenAI gateway. Inference goes
// through /v1, so the scheduler owns loading and the model stays resident.
fn spawn_gateway_probe(
    tx: Sender<Event>,
    ctx: egui::Context,
    model: String,
    body: serde_json::Value,
) {
    std::thread::spawn(move || {
        let _ = tx.send(Event::ProbeUpdate {
            reference: model.clone(),
            line: "请求已发送，等待响应…".to_string(),
        });
        ctx.request_repaint();
        let started = Instant::now();
        let result = post_json_timeout("/v1/chat/completions", &body, 180);
        let elapsed = started.elapsed();
        let (ok, response) = format_probe_response(&result, elapsed);
        let _ = tx.send(Event::ProbeDone {
            reference: model,
            ok,
            response,
        });
        ctx.request_repaint();
    });
}

#[cfg(windows)]
fn wsl_distro() -> String {
    if let Some(path) = state_dir().map(|dir| dir.join("distro.txt")) {
        if let Ok(text) = std::fs::read_to_string(path) {
            let name = text.trim();
            if !name.is_empty() {
                return name.to_string();
            }
        }
    }
    "Ubuntu".to_string()
}

/// WSL is Windows-only; the native Linux build never uses a distro name.
#[cfg(not(windows))]
fn wsl_distro() -> String {
    "Ubuntu".to_string()
}

#[cfg(windows)]
fn run_wsl(args: &[&str]) -> Result<(), String> {
    let distro = wsl_distro();
    let mut cmd = std::process::Command::new("wsl.exe");
    cmd.args(["-d", distro.as_str(), "-u", "root", "--"]).args(args);
    hide(&mut cmd);
    let out = cmd.output().map_err(|e| e.to_string())?;
    if out.status.success() {
        Ok(())
    } else {
        Err(String::from_utf8_lossy(&out.stderr).trim().to_string())
    }
}

#[cfg(windows)]
fn spawn_keepalive() {
    let distro = wsl_distro();
    let mut cmd = std::process::Command::new("wsl.exe");
    cmd.args(["-d", distro.as_str(), "-u", "root", "--", "sleep", "infinity"]);
    hide(&mut cmd);
    let _ = cmd.spawn();
}

#[cfg(windows)]
fn hide(cmd: &mut std::process::Command) {
    use std::os::windows::process::CommandExt;
    cmd.creation_flags(0x08000000);
}

// ---------- local control agent ----------

/// Endpoint file written by flashserver-agent. The token rotates on every Agent
/// restart, so it is read fresh for each operation instead of being cached.
#[derive(Clone, Debug, Deserialize)]
struct AgentEndpoint {
    control_url: String,
    token: String,
    #[serde(default)]
    #[allow(dead_code)]
    version: String,
    #[serde(default)]
    backend: Option<String>,
    #[serde(default)]
    schema: i64,
}

#[cfg(windows)]
fn native_runtime_mode() -> bool {
    if let Some(dir) = state_dir() {
        if dir.join("config.json").is_file() {
            return true;
        }
    }
    read_agent_endpoint()
        .map(|endpoint| endpoint.backend.as_deref() == Some("native"))
        .unwrap_or(false)
}

#[cfg(not(windows))]
fn native_runtime_mode() -> bool {
    false
}

#[cfg(windows)]
fn wsl_runtime_mode() -> bool {
    !native_runtime_mode()
}

#[cfg(not(windows))]
fn wsl_runtime_mode() -> bool {
    false
}

#[derive(Clone, Debug)]
enum AgentError {
    Missing,
    Permission,
    Invalid(String),
    Unavailable(String),
    Unauthorized,
    Unsupported,
    Busy(String),
    NotInstalled(String),
    Incompatible(String),
    Timeout,
    Failed(String),
}

impl AgentError {
    fn retryable(&self) -> bool {
        matches!(self, AgentError::Unavailable(_) | AgentError::Unauthorized)
    }

    /// Whether falling back to systemctl/setup can still work. Busy and
    /// NotInstalled are deliberate answers, not transport failures; starting a
    /// second operation while one is running would make things worse.
    fn fallback_allowed(&self) -> bool {
        matches!(
            self,
            AgentError::Missing
                | AgentError::Permission
                | AgentError::Invalid(_)
                | AgentError::Unavailable(_)
                | AgentError::Unauthorized
                | AgentError::Unsupported
                | AgentError::Timeout
        )
    }

    fn hint(&self) -> String {
        match self {
            AgentError::Missing => "未找到本地控制代理（flashserver-agent）".into(),
            AgentError::Permission => {
                "当前用户无权读取控制代理文件；请执行 sudo usermod -aG flashcli $USER 后重新登录"
                    .into()
            }
            AgentError::Invalid(detail) => format!("控制代理文件无效：{detail}"),
            AgentError::Unavailable(detail) => format!("控制代理不可达：{detail}"),
            AgentError::Unauthorized => "控制代理 token 已失效".into(),
            AgentError::Unsupported => "控制代理不支持该操作".into(),
            AgentError::Busy(detail) => format!("另一个服务操作正在进行：{detail}"),
            AgentError::NotInstalled(detail) => format!("运行时未安装：{detail}"),
            AgentError::Incompatible(detail) => format!("运行时不兼容：{detail}"),
            AgentError::Timeout => "控制代理响应超时".into(),
            AgentError::Failed(detail) => detail.clone(),
        }
    }
}

fn agent_control_paths() -> Vec<PathBuf> {
    #[cfg(windows)]
    {
        state_dir()
            .map(|dir| dir.join("agent").join("control.json"))
            .into_iter()
            .collect()
    }
    #[cfg(not(windows))]
    {
        let mut paths = vec![PathBuf::from("/run/flashcli/control.json")];
        let base = std::env::var_os("XDG_CONFIG_HOME")
            .map(PathBuf::from)
            .or_else(|| std::env::var_os("HOME").map(|home| PathBuf::from(home).join(".config")));
        if let Some(base) = base {
            paths.push(base.join("flashcli").join("control.json"));
        }
        paths
    }
}

fn parse_agent_endpoint(raw: &str) -> Result<AgentEndpoint, AgentError> {
    let endpoint: AgentEndpoint =
        serde_json::from_str(raw).map_err(|e| AgentError::Invalid(e.to_string()))?;
    if endpoint.schema != 1 {
        return Err(AgentError::Invalid(format!(
            "不支持的控制协议版本 {}",
            endpoint.schema
        )));
    }
    let url = endpoint.control_url.trim_end_matches('/');
    let loopback = url.starts_with("http://127.0.0.1:")
        || url.starts_with("http://localhost:")
        || url.starts_with("http://[::1]:");
    if !loopback {
        return Err(AgentError::Invalid(
            "控制地址不是回环地址，拒绝连接".into(),
        ));
    }
    if endpoint.token.trim().is_empty() {
        return Err(AgentError::Invalid("控制代理 token 为空".into()));
    }
    Ok(endpoint)
}

fn read_agent_endpoint() -> Result<AgentEndpoint, AgentError> {
    let mut last = AgentError::Missing;
    let mut permission_denied = false;
    for path in agent_control_paths() {
        match std::fs::read_to_string(&path) {
            Ok(text) => return parse_agent_endpoint(&text),
            Err(err) if err.kind() == std::io::ErrorKind::NotFound => {}
            Err(err) if err.kind() == std::io::ErrorKind::PermissionDenied => {
                permission_denied = true;
            }
            Err(err) => last = AgentError::Unavailable(err.to_string()),
        }
    }
    if permission_denied {
        return Err(AgentError::Permission);
    }
    Err(last)
}

fn classify_agent_error(status: u16, body: &str) -> AgentError {
    let parsed: Value = serde_json::from_str(body).unwrap_or(Value::Null);
    let code = parsed["error"]["code"].as_str().unwrap_or("");
    let message = parsed["error"]["message"]
        .as_str()
        .unwrap_or(body)
        .trim()
        .to_string();
    match code {
        "UNAUTHORIZED" => AgentError::Unauthorized,
        "BUSY" => AgentError::Busy(message),
        "NOT_INSTALLED" => AgentError::NotInstalled(message),
        "INCOMPATIBLE" => AgentError::Incompatible(message),
        "AUTOSTART_UNSUPPORTED" | "INSTALL_UNSUPPORTED" | "REFRESH_UNSUPPORTED" => {
            AgentError::Unsupported
        }
        "TIMEOUT" => AgentError::Timeout,
        _ if status == 401 => AgentError::Unauthorized,
        _ if status == 404 || status == 405 => AgentError::Unsupported,
        _ => AgentError::Failed(if message.is_empty() {
            format!("控制代理返回 HTTP {status}")
        } else {
            message
        }),
    }
}

fn agent_request(
    endpoint: &AgentEndpoint,
    method: &str,
    path: &str,
    body: Option<&Value>,
    secs: u64,
) -> Result<Value, AgentError> {
    let client = agent_builder()
        .timeout(Duration::from_secs(secs))
        .build();
    let url = format!("{}{}", endpoint.control_url.trim_end_matches('/'), path);
    let mut request = match method {
        "GET" => client.get(&url),
        "POST" => client.post(&url),
        _ => return Err(AgentError::Failed(format!("unsupported method {method}"))),
    };
    request = request.set("Authorization", &format!("Bearer {}", endpoint.token));
    let result = match body {
        Some(body) => request.send_json(body.clone()),
        None => request.call(),
    };
    match result {
        Ok(resp) => resp
            .into_json::<Value>()
            .map_err(|e| AgentError::Failed(e.to_string())),
        Err(ureq::Error::Status(status, resp)) => {
            let text = resp.into_string().unwrap_or_default();
            Err(classify_agent_error(status, &text))
        }
        Err(ureq::Error::Transport(err)) => Err(AgentError::Unavailable(err.to_string())),
    }
}

/// Read the endpoint fresh and retry briefly when the Agent restarted underneath
/// us (new random port + token). A status probe is short; a start can wait for
/// the Agent's 30s health window.
fn agent_call(
    method: &str,
    path: &str,
    body: Option<&Value>,
    secs: u64,
) -> Result<Value, AgentError> {
    let mut last = AgentError::Missing;
    for attempt in 0..4 {
        let endpoint = match read_agent_endpoint() {
            Ok(endpoint) => endpoint,
            Err(err) => {
                last = err;
                break;
            }
        };
        match agent_request(&endpoint, method, path, body, secs) {
            Ok(value) => return Ok(value),
            Err(err) => {
                let retry = err.retryable();
                last = err;
                if attempt < 3 && retry {
                    std::thread::sleep(Duration::from_millis(700));
                    continue;
                }
                break;
            }
        }
    }
    Err(last)
}

fn wait_api_health(seconds: u64) -> bool {
    for _ in 0..seconds {
        if api_healthy() {
            return true;
        }
        std::thread::sleep(Duration::from_secs(1));
    }
    false
}

fn start_service_via_agent() -> Result<String, AgentError> {
    let value = agent_call(
        "POST",
        "/v1/runtime/start",
        Some(&serde_json::json!({})),
        40,
    )?;
    match value["state"].as_str().unwrap_or("") {
        "ready" => Ok("服务已启动".into()),
        "starting" => Ok("服务正在启动".into()),
        other => Err(AgentError::Failed(format!("控制代理返回状态 {other}"))),
    }
}

fn stop_service_via_agent(close_wsl: bool) -> Result<String, AgentError> {
    let value = agent_call(
        "POST",
        "/v1/runtime/stop",
        Some(&serde_json::json!({ "close_wsl": close_wsl })),
        30,
    )?;
    match value["state"].as_str().unwrap_or("") {
        "stopped" | "absent" => Ok("服务已停止".into()),
        other => Err(AgentError::Failed(format!("控制代理返回状态 {other}"))),
    }
}

fn set_autostart_via_agent(enabled: bool) -> Result<String, AgentError> {
    let value = agent_call(
        "POST",
        "/v1/runtime/autostart",
        Some(&serde_json::json!({ "enabled": enabled })),
        15,
    )?;
    match value["autostart"].as_bool() {
        Some(actual) if actual != enabled => Err(AgentError::Failed(
            "控制代理未应用开机启动设置".into(),
        )),
        _ if enabled => Ok("已启用开机启动".into()),
        _ => Ok("已禁用开机启动".into()),
    }
}

/// Start the service. The Agent is the fast path because it already runs as
/// root and needs no polkit prompt; the platform command remains the fallback
/// when the Agent is absent, stopped, or too old.
fn start_service() -> Result<String, String> {
    match start_service_via_agent() {
        Ok(message) => {
            #[cfg(windows)]
            if wsl_runtime_mode() {
                spawn_keepalive();
            }
            if wait_api_health(10) {
                Ok(message)
            } else {
                Err("服务启动命令已执行，但健康检查超时".into())
            }
        }
        Err(err) => {
            // A timeout only means the HTTP call expired; the Agent keeps its
            // detached operation running. Give it a grace window before
            // issuing a second start command.
            if matches!(err, AgentError::Timeout) && wait_api_health(12) {
                return Ok("服务已启动".into());
            }
            if !err.fallback_allowed() {
                return Err(err.hint());
            }
            match start_service_direct() {
                Ok(message) => Ok(format!("{message}（控制代理不可用，已回退）")),
                Err(direct) => Err(format!("{direct}；{}", err.hint())),
            }
        }
    }
}

fn stop_fallback_allowed(err: &AgentError) -> bool {
    // A Failed stop may be a close-WSL or systemctl hiccup; the direct path is
    // idempotent and can finish the job. Busy/NotInstalled stay deliberate.
    err.fallback_allowed() || matches!(err, AgentError::Failed(_))
}

fn stop_service(stop_wsl: bool) -> Result<String, String> {
    let stop_wsl = cfg!(windows) && wsl_runtime_mode() && stop_wsl;
    let mut stopped = false;
    match stop_service_via_agent(stop_wsl) {
        Ok(_) => {}
        Err(err) => {
            if matches!(err, AgentError::Timeout) {
                for _ in 0..10 {
                    if !api_healthy() {
                        // The Agent's operation is detached from the HTTP
                        // request; a retry is idempotent and makes sure the
                        // close_wsl decision reaches it.
                        if stop_service_via_agent(stop_wsl).is_ok() {
                            stopped = true;
                        }
                        break;
                    }
                    std::thread::sleep(Duration::from_secs(1));
                }
            }
            if !stopped {
                if !stop_fallback_allowed(&err) {
                    return Err(err.hint());
                }
                return match stop_service_direct(stop_wsl) {
                    Ok(message) => Ok(format!("{message}（控制代理不可用，已回退）")),
                    Err(direct) => Err(format!("{direct}；{}", err.hint())),
                };
            }
        }
    }
    if stop_wsl {
        Ok("服务已停止，WSL 已关闭".into())
    } else {
        Ok("服务已停止".into())
    }
}

fn set_autostart(enabled: bool) -> Result<String, String> {
    match set_autostart_via_agent(enabled) {
        Ok(message) => Ok(message),
        Err(err)
            if err.fallback_allowed() || matches!(err, AgentError::Failed(_)) =>
        {
            set_autostart_direct(enabled)
                .map(|message| format!("{message}（控制代理不可用，已回退）"))
                .map_err(|direct| format!("{direct}；{}", err.hint()))
        }
        Err(err) => Err(err.hint()),
    }
}

#[cfg(windows)]
fn start_service_direct() -> Result<String, String> {
    if !wsl_runtime_mode() {
        // The native fallback goes through setup's native backend because a
        // stopped Agent only starts the daemon when its autostart marker is
        // enabled; setup handles both the marker and the logon wrapper startup.
        let setup = setup_bin().ok_or_else(|| "找不到 flashserver-setup.exe".to_string())?;
        let out = hidden_command(&setup)
            .args(["--backend", "native", "--start-service"])
            .output()
            .map_err(|e| e.to_string())?;
        if out.status.success() && wait_api_health(10) {
            return Ok("服务已启动".into());
        }
        let detail = String::from_utf8_lossy(&out.stderr).trim().to_string();
        return Err(if detail.is_empty() {
            "启动 FlashServer 失败".into()
        } else {
            format!("启动 FlashServer 失败：{detail}")
        });
    }
    // 1) Bring the distro up. `wsl --terminate` leaves it stopped; this call
    // starts it and waits for init. Retry because WSL can still be shutting
    // down from a previous session.
    let mut last_error = String::new();
    let mut wsl_up = false;
    for attempt in 0..10 {
        match run_wsl(&["true"]) {
            Ok(()) => {
                wsl_up = true;
                break;
            }
            Err(err) => {
                last_error = err;
                if attempt < 9 {
                    std::thread::sleep(Duration::from_secs(2));
                }
            }
        }
    }
    if !wsl_up {
        return Err(if last_error.is_empty() {
            "WSL 发行版未启动".to_string()
        } else {
            format!("WSL 发行版未启动：{last_error}")
        });
    }

    // 2) Wait until systemd reports running (or give it a few seconds and let
    // the service start retries below handle a degraded boot).
    for _ in 0..15 {
        if run_wsl(&["systemctl", "is-system-running"]).is_ok() {
            break;
        }
        std::thread::sleep(Duration::from_secs(1));
    }

    // 3) Start the service. Retry while systemd finishes bringing units up.
    let mut started = false;
    for attempt in 0..6 {
        match run_wsl(&["systemctl", "start", "flashserver"]) {
            Ok(()) => {
                started = true;
                break;
            }
            Err(err) => {
                last_error = err;
                if attempt < 5 {
                    std::thread::sleep(Duration::from_secs(2));
                }
            }
        }
    }
    if !started {
        return Err(if last_error.is_empty() {
            "启动 FlashServer 失败".to_string()
        } else {
            format!("启动 FlashServer 失败：{last_error}")
        });
    }
    spawn_keepalive();
    for _ in 0..8 {
        if api_healthy() {
            return Ok("服务已启动".into());
        }
        std::thread::sleep(Duration::from_secs(1));
    }
    Err("FlashServer 已启动，但 API 不可达；请检查 WSL 网络/端口或运行 flashserver-setup --start-service".into())
}

/// Start the native systemd service (Linux, no WSL).
#[cfg(not(windows))]
fn start_service_direct() -> Result<String, String> {
    systemctl_root(&["start", "flashserver"])
        .map_err(|e| format!("启动 FlashServer 失败：{e}"))?;
    for _ in 0..10 {
        if api_healthy() {
            return Ok("服务已启动".into());
        }
        std::thread::sleep(Duration::from_secs(1));
    }
    Err("FlashServer 服务已启动，但 API 不可达；请检查 systemctl status flashserver 或端口占用".into())
}

#[cfg(windows)]
fn terminate_wsl() {
    let _ = run_wsl(&["pkill", "-f", "sleep infinity"]);
    let distro = wsl_distro();
    let _ = hidden_command("wsl.exe")
        .args(["--terminate", distro.as_str()])
        .status();
}

#[cfg(windows)]
fn stop_service_direct(stop_wsl: bool) -> Result<String, String> {
    if !wsl_runtime_mode() {
        let setup = setup_bin().ok_or_else(|| "找不到 flashserver-setup.exe".to_string())?;
        let out = hidden_command(&setup)
            .args(["--backend", "native", "--stop-service"])
            .output()
            .map_err(|e| e.to_string())?;
        if !out.status.success() {
            let detail = String::from_utf8_lossy(&out.stderr).trim().to_string();
            return Err(if detail.is_empty() {
                "停止 FlashServer 失败".into()
            } else {
                format!("停止 FlashServer 失败：{detail}")
            });
        }
        return Ok("服务已停止".into());
    }
    run_wsl(&["systemctl", "stop", "flashserver"])?;
    if stop_wsl {
        terminate_wsl();
        Ok("服务已停止，WSL 已关闭".into())
    } else {
        let _ = run_wsl(&["pkill", "-f", "sleep infinity"]);
        Ok("服务已停止".into())
    }
}

/// Stop the native systemd service (Linux, no WSL).
#[cfg(not(windows))]
fn stop_service_direct(_stop_wsl: bool) -> Result<String, String> {
    systemctl_root(&["stop", "flashserver"])
        .map_err(|e| format!("停止 FlashServer 失败：{e}"))?;
    Ok("服务已停止".into())
}

fn set_autostart_direct(enabled: bool) -> Result<String, String> {
    #[cfg(windows)]
    {
        let setup = setup_bin().ok_or_else(|| "找不到 flashserver-setup.exe".to_string())?;
        let arg = if enabled {
            "--enable-autostart"
        } else {
            "--disable-autostart"
        };
        if !wsl_runtime_mode() {
            let out = hidden_command(&setup)
                .args(["--backend", "native", arg])
                .output()
                .map_err(|e| e.to_string())?;
            if out.status.success() {
                return Ok(if enabled {
                    "已启用开机启动"
                } else {
                    "已禁用开机启动"
                }
                .into());
            }
            let detail = String::from_utf8_lossy(&out.stderr).trim().to_string();
            return Err(if detail.is_empty() {
                "更新开机启动失败".into()
            } else {
                detail
            });
        }
        let script = format!(
            "try {{ $p = Start-Process -Verb RunAs -WindowStyle Hidden -Wait -PassThru -ErrorAction Stop -FilePath '{}' -ArgumentList '{}'; exit $p.ExitCode }} catch {{ exit 1 }}",
            setup.replace('\'', "''"),
            format!("--backend wsl {arg}")
        );
        let mut cmd = std::process::Command::new("powershell.exe");
        cmd.args(["-NoProfile", "-WindowStyle", "Hidden", "-Command", &script]);
        hide(&mut cmd);
        let out = cmd.output().map_err(|e| e.to_string())?;
        if out.status.success() {
            Ok(if enabled {
                "已启用开机启动"
            } else {
                "已禁用开机启动"
            }
            .into())
        } else {
            let detail = String::from_utf8_lossy(&out.stderr).trim().to_string();
            if detail.is_empty() {
                Err("管理员授权被取消或执行失败".into())
            } else {
                Err(detail)
            }
        }
    }
    #[cfg(not(windows))]
    {
        let action = if enabled { "enable" } else { "disable" };
        let marker = if enabled { "enabled" } else { "disabled" };
        let script = format!(
            "systemctl {action} flashserver && mkdir -p /etc/flashserver && printf '%s\\n' {marker} > /etc/flashserver/autostart"
        );
        privileged_shell(&script).map_err(|e| format!("更新开机启动失败：{e}"))?;
        Ok(if enabled {
            "已启用开机启动"
        } else {
            "已禁用开机启动"
        }
        .into())
    }
}

/// Run a systemctl action that needs root: try directly, then fall back to
/// `pkexec` so the desktop can control the system service with a polkit prompt.
#[cfg(not(windows))]
fn systemctl_root(args: &[&str]) -> Result<(), String> {
    if let Ok(out) = std::process::Command::new("systemctl").args(args).output() {
        if out.status.success() {
            return Ok(());
        }
    }
    match std::process::Command::new("pkexec")
        .arg("systemctl")
        .args(args)
        .output()
    {
        Ok(out) if out.status.success() => Ok(()),
        Ok(out) => {
            let err = String::from_utf8_lossy(&out.stderr).trim().to_string();
            if err.is_empty() {
                Err("操作被取消或权限不足".into())
            } else {
                Err(err)
            }
        }
        Err(_) => Err("权限不足：请安装 polkit（pkexec）或在终端用 sudo 执行".into()),
    }
}

/// Run a root shell snippet (used for combined service + autostart marker
/// updates) directly when possible, otherwise through `pkexec`.
#[cfg(not(windows))]
fn privileged_shell(script: &str) -> Result<(), String> {
    if let Ok(out) = std::process::Command::new("sh").args(["-c", script]).output() {
        if out.status.success() {
            return Ok(());
        }
    }
    match std::process::Command::new("pkexec")
        .args(["sh", "-c", script])
        .output()
    {
        Ok(out) if out.status.success() => Ok(()),
        Ok(out) => {
            let err = String::from_utf8_lossy(&out.stderr).trim().to_string();
            if err.is_empty() {
                Err("操作被取消或权限不足".into())
            } else {
                Err(err)
            }
        }
        Err(_) => Err("权限不足：请安装 polkit（pkexec）或在终端用 sudo 执行".into()),
    }
}

#[cfg(windows)]
fn setup_bin() -> Option<String> {
    if let Ok(v) = std::env::var("FLASHSERVER_SETUP_BIN") {
        if !v.is_empty() {
            return Some(v);
        }
    }
    let exe = std::env::current_exe().ok()?;
    let dir = exe.parent()?;
    for p in [
        dir.join("payload").join("flashserver-setup.exe"),
        dir.join("..").join("payload").join("flashserver-setup.exe"),
        dir.join("flashserver-setup.exe"),
    ] {
        if p.exists() {
            return Some(p.to_string_lossy().to_string());
        }
    }
    None
}

// ---------- WSL config / startup options ----------

fn json_text(v: &Value) -> String {
    if v.is_null() {
        String::new()
    } else if let Some(s) = v.as_str() {
        s.to_string()
    } else {
        v.to_string()
    }
}

fn wslconfig_path() -> Option<PathBuf> {
    if let Some(home) = std::env::var_os("USERPROFILE") {
        return Some(PathBuf::from(home).join(".wslconfig"));
    }
    std::env::var_os("HOME").map(|home| PathBuf::from(home).join(".wslconfig"))
}

fn load_wslconfig() -> WslConfig {
    wslconfig_path()
        .and_then(|p| std::fs::read_to_string(p).ok())
        .map(|text| parse_wslconfig(&text))
        .unwrap_or_default()
}

fn parse_wslconfig(text: &str) -> WslConfig {
    let mut cfg = WslConfig::default();
    let mut in_wsl2 = false;
    for line in text.lines() {
        let t = line.trim();
        if t.starts_with('[') {
            in_wsl2 = t.eq_ignore_ascii_case("[wsl2]");
            continue;
        }
        if !in_wsl2 {
            continue;
        }
        let Some((key, value)) = t.split_once('=') else {
            continue;
        };
        let value = value.trim().trim_matches('"').to_string();
        match key.trim().to_ascii_lowercase().as_str() {
            "memory" => cfg.memory = value,
            "processors" => cfg.processors = value,
            "swap" => cfg.swap = value,
            "networkingmode" => cfg.mirrored = value.eq_ignore_ascii_case("mirrored"),
            "automemoryreclaim" => {
                cfg.auto_memory_reclaim = !value.eq_ignore_ascii_case("disabled")
            }
            _ => {}
        }
    }
    cfg
}

#[cfg(any(windows, test))]
fn valid_wsl_size(value: &str) -> bool {
    let value = value.trim();
    if value.is_empty() {
        return true;
    }
    let digits = value
        .chars()
        .take_while(|c| c.is_ascii_digit())
        .collect::<String>();
    if digits.is_empty() {
        return false;
    }
    let unit = value[digits.len()..].trim().to_ascii_uppercase();
    matches!(unit.as_str(), "" | "B" | "KB" | "MB" | "GB" | "TB")
}

#[cfg(any(windows, test))]
fn valid_processors(value: &str) -> bool {
    let value = value.trim();
    if value.is_empty() {
        return true;
    }
    value
        .parse::<u32>()
        .map(|n| n > 0 && n <= 256)
        .unwrap_or(false)
}

#[cfg(any(windows, test))]
fn valid_firewall_ports(value: &str) -> bool {
    let value = value.trim();
    if value.is_empty() {
        return true;
    }
    for part in value.split(',') {
        let part = part.trim();
        if part.is_empty() {
            return false;
        }
        if let Some((a, b)) = part.split_once('-') {
            let (Ok(a), Ok(b)) = (a.trim().parse::<u16>(), b.trim().parse::<u16>()) else {
                return false;
            };
            if a == 0 || b == 0 || a > b {
                return false;
            }
        } else if part.parse::<u16>().map(|p| p == 0).unwrap_or(true) {
            return false;
        }
    }
    true
}

fn update_wslconfig(text: &str, cfg: &WslConfig) -> String {
    let sep = if text.contains("\r\n") { "\r\n" } else { "\n" };
    let mut managed = Vec::new();
    if !cfg.memory.trim().is_empty() {
        managed.push(format!("memory={}", cfg.memory.trim()));
    }
    if !cfg.processors.trim().is_empty() {
        managed.push(format!("processors={}", cfg.processors.trim()));
    }
    if !cfg.swap.trim().is_empty() {
        managed.push(format!("swap={}", cfg.swap.trim()));
    }
    if cfg.mirrored {
        managed.push("networkingMode=mirrored".to_string());
    }
    managed.push(if cfg.auto_memory_reclaim {
        "autoMemoryReclaim=gradual".to_string()
    } else {
        "autoMemoryReclaim=disabled".to_string()
    });
    let keys = [
        "memory",
        "processors",
        "swap",
        "networkingmode",
        "automemoryreclaim",
    ];
    let mut out: Vec<String> = Vec::new();
    let mut in_wsl2 = false;
    let mut seen = false;
    for line in text.lines() {
        let t = line.trim();
        if t.starts_with('[') {
            in_wsl2 = t.eq_ignore_ascii_case("[wsl2]");
            out.push(line.to_string());
            if in_wsl2 {
                out.extend(managed.iter().cloned());
                seen = true;
            }
            continue;
        }
        if in_wsl2 {
            let key = t
                .split_once('=')
                .map(|(k, _)| k)
                .unwrap_or("")
                .trim()
                .to_ascii_lowercase();
            if keys.contains(&key.as_str()) {
                continue;
            }
        }
        out.push(line.to_string());
    }
    if !seen && !managed.is_empty() {
        if !out.is_empty() && !out.last().map(|l| l.trim().is_empty()).unwrap_or(false) {
            out.push(String::new());
        }
        out.push("[wsl2]".to_string());
        out.extend(managed);
    }
    let mut result = out.join(sep);
    result.push_str(sep);
    result
}

fn save_wslconfig(cfg: &WslConfig) -> Result<(), String> {
    let path = wslconfig_path().ok_or_else(|| "找不到 USERPROFILE，无法写入 .wslconfig".to_string())?;
    let text = std::fs::read_to_string(&path).unwrap_or_default();
    let updated = update_wslconfig(&text, cfg);
    std::fs::write(&path, updated).map_err(|e| format!("写入 {} 失败：{e}", path.display()))
}

fn run_elevated_ps1(script: &str) -> Result<(), String> {
    let path = std::env::temp_dir().join("flashserver-wsl-firewall.ps1");
    std::fs::write(&path, script).map_err(|e| e.to_string())?;
    let quoted = path.to_string_lossy().replace('\'', "''");
    let cmd = format!(
        "Start-Process -FilePath 'powershell.exe' -Verb RunAs -Wait -WindowStyle Hidden -ArgumentList '-NoProfile','-ExecutionPolicy','Bypass','-WindowStyle','Hidden','-File','{quoted}'"
    );
    let status = hidden_command("powershell.exe")
        .args(["-NoProfile", "-ExecutionPolicy", "Bypass", "-WindowStyle", "Hidden", "-Command", &cmd])
        .status()
        .map_err(|e| e.to_string())?;
    if status.success() {
        Ok(())
    } else {
        Err("需要管理员权限（UAC）才能更新 Windows 防火墙规则".to_string())
    }
}

#[cfg(windows)]
use std::os::windows::process::CommandExt;

/// Start a console program without flashing a console window in the GUI app.
fn hidden_command(program: &str) -> std::process::Command {
    #[allow(unused_mut)]
    let mut cmd = std::process::Command::new(program);
    #[cfg(windows)]
    cmd.creation_flags(0x08000000); // CREATE_NO_WINDOW
    cmd
}

fn api_healthy() -> bool {
    get_json_timeout("/health", 2).is_some()
}

#[cfg(windows)]
fn service_active() -> bool {
    if !wsl_runtime_mode() {
        return api_healthy();
    }
    let distro = wsl_distro();
    hidden_command("wsl.exe")
        .args(["-d", distro.as_str(), "-u", "root", "systemctl", "is-active", "flashserver"])
        .output()
        .map(|o| String::from_utf8_lossy(&o.stdout).trim() == "active")
        .unwrap_or(false)
}

#[cfg(not(windows))]
fn service_active() -> bool {
    std::process::Command::new("systemctl")
        .args(["is-active", "flashserver"])
        .output()
        .map(|o| String::from_utf8_lossy(&o.stdout).trim() == "active")
        .unwrap_or(false)
}

fn apply_wsl(cfg: &WslConfig, restart_service: bool, ports: &str) -> Result<String, String> {
    let distro = wsl_distro();
    save_wslconfig(cfg)?;
    let _ = hidden_command("wsl.exe").arg("--shutdown").status();
    std::thread::sleep(Duration::from_secs(3));
    if restart_service {
        let mut started = false;
        for _ in 0..5 {
            let output = hidden_command("wsl.exe")
                .args(["-d", distro.as_str(), "-u", "root", "systemctl", "start", "flashserver"])
                .output();
            if output.map(|o| o.status.success()).unwrap_or(false) {
                started = true;
                break;
            }
            std::thread::sleep(Duration::from_secs(2));
        }
        if !started {
            let _ = hidden_command("wsl.exe")
                .args(["-d", distro.as_str(), "-u", "root", "true"])
                .status();
        }
    }
    if cfg.mirrored && restart_service {
        let mut healthy = false;
        for _ in 0..8 {
            if api_healthy() {
                healthy = true;
                break;
            }
            std::thread::sleep(Duration::from_secs(2));
        }
        if !healthy {
            if service_active() {
                // The API is unreachable under mirrored networking. Do not leave
                // the user with a dead local service: restore NAT automatically.
                let mut revert = cfg.clone();
                revert.mirrored = false;
                let _ = save_wslconfig(&revert);
                let _ = hidden_command("wsl.exe").arg("--shutdown").status();
                std::thread::sleep(Duration::from_secs(3));
                let _ = hidden_command("wsl.exe")
                    .args(["-d", distro.as_str(), "-u", "root", "systemctl", "start", "flashserver"])
                    .status();
                return Err(
                    "WSL 镜像网络在当前 WSL 版本下无法访问 FlashServer API，已自动回滚到 NAT。模型仍可在本机 localhost 使用；局域网访问请使用端口代理或升级/降级 WSL。"
                        .to_string(),
                );
            }
            return Err(
                "WSL 已重启，但 FlashServer 服务未启动；请查看 journalctl -u flashserver。".to_string(),
            );
        }
    }
    let mut warning = String::new();
    if cfg.mirrored {
        let local_ports = if ports.trim().is_empty() {
            "Any".to_string()
        } else {
            ports.trim().replace(' ', "")
        };
        let script = format!(
            "$ErrorActionPreference='Stop'\n\
Remove-NetFirewallRule -DisplayName 'FlashServer models' -ErrorAction SilentlyContinue\n\
New-NetFirewallRule -DisplayName 'FlashServer models' -Direction Inbound -Action Allow -Protocol TCP -LocalPort {local_ports} -Profile Private,Domain | Out-Null\n"
        );
        if let Err(err) = run_elevated_ps1(&script) {
            warning = format!("；局域网防火墙规则未更新：{err}");
        }
    }
    if restart_service {
        Ok(format!("WSL 已重启，FlashServer 服务已启动{warning}"))
    } else {
        Ok(format!("WSL 配置已应用{warning}"))
    }
}

fn spawn_apply_wsl(
    tx: Sender<Event>,
    ctx: egui::Context,
    cfg: WslConfig,
    restart_service: bool,
    ports: String,
) {
    std::thread::spawn(move || {
        let result = apply_wsl(&cfg, restart_service, &ports);
        let _ = tx.send(Event::WslApplied(result));
        ctx.request_repaint();
    });
}

// ---------- data access grants (Linux desktop) ----------

/// The default first-run grant: the whole home, read-only or read-write.
fn home_grant(write: bool) -> Option<data_access::Grant> {
    let home = data_access::home_dir()?;
    let path = data_access::normalize_path(&home.display().to_string()).unwrap_or(home);
    Some(data_access::Grant {
        path: path.display().to_string(),
        write,
    })
}

fn spawn_access_capabilities(tx: Sender<Event>, ctx: egui::Context) {
    std::thread::spawn(move || {
        let name = get_json("/api/v1/access/capabilities")
            .and_then(|value| serde_json::from_value::<data_access::AccessCapabilities>(value).ok())
            .map(|caps| caps.service_user)
            .unwrap_or_default();
        let _ = tx.send(Event::AccessCapabilities(name));
        ctx.request_repaint();
    });
}

fn spawn_data_access(
    tx: Sender<Event>,
    ctx: egui::Context,
    desired: Vec<data_access::Grant>,
    applied: Vec<data_access::Grant>,
) {
    std::thread::spawn(move || {
        let revoke = desired.is_empty();
        let result = apply_data_access(desired, applied).map_err(|message| data_access::Failure {
            message,
            revoke,
        });
        let _ = tx.send(Event::DataAccessDone(result));
        ctx.request_repaint();
    });
}

fn apply_data_access(
    desired: Vec<data_access::Grant>,
    applied: Vec<data_access::Grant>,
) -> Result<data_access::Applied, String> {
    let caps_value = get_json("/api/v1/access/capabilities")
        .ok_or_else(|| "无法连接 FlashServer API。".to_string())?;
    let caps: data_access::AccessCapabilities =
        serde_json::from_value(caps_value).map_err(|err| err.to_string())?;
    let service_user = if caps.service_user.trim().is_empty() {
        data_access::DEFAULT_SERVICE_USER.to_string()
    } else {
        caps.service_user.clone()
    };
    if !caps.platform.is_empty() && caps.platform != "linux" {
        return Err(format!(
            "数据访问授权仅支持 Linux 运行时（当前运行时：{}）。",
            caps.platform
        ));
    }
    let root_service = service_user == "root";
    if !desired.is_empty() && !caps.acls && !root_service {
        return Err(
            "运行时账户不支持 ACL 授权：服务可能以 root 运行，或本机缺少 acl 包。".to_string(),
        );
    }
    let mut skipped = 0;
    if !root_service {
        let plan = data_access::plan(&applied, &desired);
        skipped =
            data_access::apply(&service_user, data_access::current_user().as_deref(), &plan)?;
    }
    let mut checks = Vec::new();
    for grant in &desired {
        let resp = post_json(
            "/api/v1/access/check",
            &serde_json::json!({ "path": grant.path }),
        )?;
        let check: data_access::AccessCheck =
            serde_json::from_value(resp).map_err(|err| err.to_string())?;
        checks.push((grant.path.clone(), check));
    }
    Ok(data_access::Applied {
        applied: desired,
        checks,
        service_user,
        skipped,
    })
}

// ---------- settings / fonts / theme ----------

fn settings_path() -> Option<PathBuf> {
    Some(state_dir()?.join("settings.json"))
}

fn load_settings() -> Settings {
    settings_path()
        .and_then(|p| std::fs::read_to_string(p).ok())
        .and_then(|s| serde_json::from_str(s.trim_start_matches('\u{feff}')).ok())
        .unwrap_or(Settings {
            dark: true,
            wsl_ports: String::new(),
            stop_wsl: false,
            data_access: Default::default(),
        })
}

fn save_settings(s: &Settings) {
    if let Some(path) = settings_path() {
        if let Some(dir) = path.parent() {
            let _ = std::fs::create_dir_all(dir);
        }
        if let Ok(text) = serde_json::to_string_pretty(s) {
            let _ = std::fs::write(path, text);
        }
    }
}

fn apply_theme(ctx: &egui::Context, dark: bool) {
    // Pin the preference so egui never falls back to the OS theme; the custom
    // visuals below must be written to the theme that is actually active.
    let theme = if dark {
        egui::Theme::Dark
    } else {
        egui::Theme::Light
    };
    ctx.set_theme(if dark {
        egui::ThemePreference::Dark
    } else {
        egui::ThemePreference::Light
    });
    let mut visuals = if dark {
        egui::Visuals::dark()
    } else {
        egui::Visuals::light()
    };
    if dark {
        visuals.panel_fill = egui::Color32::from_rgb(26, 26, 28);
        visuals.window_fill = egui::Color32::from_rgb(34, 34, 37);
        visuals.extreme_bg_color = egui::Color32::from_rgb(44, 44, 48);
        visuals.faint_bg_color = egui::Color32::from_rgb(34, 34, 37);
        visuals.selection.bg_fill = egui::Color32::from_rgb(14, 99, 156);
    } else {
        visuals.panel_fill = egui::Color32::from_rgb(244, 245, 247);
        visuals.window_fill = egui::Color32::WHITE;
        visuals.extreme_bg_color = egui::Color32::WHITE;
        visuals.faint_bg_color = egui::Color32::from_rgb(248, 249, 250);
        visuals.selection.bg_fill = egui::Color32::from_rgb(0, 120, 212);
    }
    visuals.selection.stroke = egui::Stroke::new(1.0_f32, egui::Color32::WHITE);

    let border = if dark {
        egui::Color32::from_rgb(66, 66, 72)
    } else {
        egui::Color32::from_rgb(206, 211, 218)
    };
    let inactive_bg = if dark {
        egui::Color32::from_rgb(44, 44, 48)
    } else {
        egui::Color32::from_rgb(252, 252, 253)
    };
    let hover_bg = if dark {
        egui::Color32::from_rgb(56, 56, 61)
    } else {
        egui::Color32::from_rgb(242, 245, 249)
    };
    let active_bg = if dark {
        egui::Color32::from_rgb(64, 64, 70)
    } else {
        egui::Color32::from_rgb(233, 238, 244)
    };
    let hover_border = if dark {
        egui::Color32::from_rgb(82, 156, 214)
    } else {
        egui::Color32::from_rgb(120, 165, 210)
    };
    visuals.widgets.inactive.bg_fill = inactive_bg;
    visuals.widgets.inactive.weak_bg_fill = inactive_bg;
    visuals.widgets.inactive.bg_stroke = egui::Stroke::new(1.0_f32, border);
    visuals.widgets.inactive.corner_radius = egui::CornerRadius::same(4);
    visuals.widgets.hovered.bg_fill = hover_bg;
    visuals.widgets.hovered.weak_bg_fill = hover_bg;
    visuals.widgets.hovered.bg_stroke = egui::Stroke::new(1.0_f32, hover_border);
    visuals.widgets.hovered.corner_radius = egui::CornerRadius::same(4);
    visuals.widgets.active.bg_fill = active_bg;
    visuals.widgets.active.weak_bg_fill = active_bg;
    visuals.widgets.active.bg_stroke = egui::Stroke::new(1.0_f32, hover_border);
    visuals.widgets.active.corner_radius = egui::CornerRadius::same(4);
    visuals.widgets.open = visuals.widgets.hovered;
    visuals.window_stroke = egui::Stroke::new(1.0_f32, border);
    visuals.menu_corner_radius = egui::CornerRadius::same(6);

    let mut style = (*ctx.style()).clone();
    style.spacing.item_spacing = egui::vec2(8.0, 6.0);
    style.spacing.button_padding = egui::vec2(10.0, 4.0);
    style.spacing.interact_size.y = 26.0;
    style
        .text_styles
        .insert(egui::TextStyle::Body, egui::FontId::proportional(13.0));
    style
        .text_styles
        .insert(egui::TextStyle::Button, egui::FontId::proportional(13.0));
    style
        .text_styles
        .insert(egui::TextStyle::Heading, egui::FontId::proportional(16.0));
    style
        .text_styles
        .insert(egui::TextStyle::Small, egui::FontId::proportional(12.0));
    style
        .text_styles
        .insert(egui::TextStyle::Monospace, egui::FontId::monospace(13.0));
    ctx.set_style_of(theme, style);
    ctx.set_visuals_of(theme, visuals);
}

fn install_fonts(ctx: &egui::Context) {
    let candidates = [
        r"C:\Windows\Fonts\msyh.ttc",
        r"C:\Windows\Fonts\msyhbd.ttc",
        "/System/Library/Fonts/PingFang.ttc",
        "/usr/share/fonts/truetype/noto/NotoSansCJK-Regular.ttc",
        "/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
        "/usr/share/fonts/truetype/wqy/wqy-zenhei.ttc",
        "/usr/share/fonts/truetype/wqy/wqy-microhei.ttc",
    ];
    let mut fonts = egui::FontDefinitions::default();
    for path in candidates {
        if let Ok(bytes) = std::fs::read(path) {
            fonts
                .font_data
                .insert("cjk".to_owned(), egui::FontData::from_owned(bytes).into());
            for family in [egui::FontFamily::Proportional, egui::FontFamily::Monospace] {
                fonts
                    .families
                    .entry(family)
                    .or_default()
                    .push("cjk".to_owned());
            }
            break;
        }
    }
    ctx.set_fonts(fonts);
}

// ---------- format ----------

/// `2026-12-02T12:50:09.903+08:00` -> `2026-12-02`.
fn short_date(value: &str) -> String {
    value.get(..10).unwrap_or(value).to_string()
}

fn fmt_bytes(n: f64) -> String {
    let units = ["B", "KiB", "MiB", "GiB", "TiB"];
    let mut value = n;
    let mut idx = 0;
    while value >= 1024.0 && idx < units.len() - 1 {
        value /= 1024.0;
        idx += 1;
    }
    if idx == 0 || value >= 100.0 {
        format!("{value:.0} {}", units[idx])
    } else {
        format!("{value:.1} {}", units[idx])
    }
}

fn fmt_uptime(sec: f64) -> String {
    let sec = sec.max(0.0) as u64;
    let d = sec / 86400;
    let h = (sec % 86400) / 3600;
    let m = (sec % 3600) / 60;
    if d > 0 {
        format!("{d}d {h}h")
    } else if h > 0 {
        format!("{h}h {m}m")
    } else {
        format!("{m}m {}s", sec % 60)
    }
}

fn autostart_text(state: Option<bool>) -> &'static str {
    match state {
        Some(true) => "已启用",
        Some(false) => "已禁用",
        None => "未知",
    }
}

fn translate_phase(phase: &str) -> &str {
    match phase {
        "prepare" => "准备 Bundle",
        "resolve" => "解析引用",
        "bundle" => "下载 Bundle",
        "weights" | "download" => "下载权重",
        "venv" | "deps" | "dependencies" => "安装依赖",
        "progress" => "启动服务",
        "done" => "完成",
        "failed" => "失败",
        other => other,
    }
}

fn parse_pct(message: &str) -> Option<f32> {
    let mut found = None;
    for token in message.split_whitespace() {
        let Some(idx) = token.find('%') else {
            continue;
        };
        let num: String = token[..idx]
            .chars()
            .filter(|c| c.is_ascii_digit() || *c == '.')
            .collect();
        if let Ok(value) = num.parse::<f32>() {
            found = Some(value.clamp(0.0, 100.0));
        }
    }
    found
}

/// First non-empty line of an error, trimmed for the status banner. The bool is
/// true when content was dropped (the full text is in the log tab).
fn error_summary(message: &str) -> (String, bool) {
    let first = message
        .lines()
        .map(str::trim)
        .find(|line| !line.is_empty())
        .unwrap_or("未知错误");
    let has_more = message
        .lines()
        .filter(|line| !line.trim().is_empty())
        .count()
        > 1;
    const MAX: usize = 160;
    if first.chars().count() > MAX {
        let cut: String = first.chars().take(MAX).collect();
        (format!("{cut}…"), true)
    } else {
        (first.to_string(), has_more)
    }
}

fn main() -> eframe::Result<()> {
    let mut args = std::env::args().skip(1);
    while let Some(arg) = args.next() {
        match arg.as_str() {
            "--version" | "-V" => {
                println!("{}", env!("CARGO_PKG_VERSION"));
                return Ok(());
            }
            "--api-url" => {
                if let Some(url) = args.next() {
                    std::env::set_var("FLASHCLI_DESKTOP_API_URL", url);
                }
            }
            _ => {
                if let Some(url) = arg.strip_prefix("--api-url=") {
                    std::env::set_var("FLASHCLI_DESKTOP_API_URL", url);
                }
            }
        }
    }

    let instance_scope = state_dir()
        .map(|dir| dir.to_string_lossy().into_owned())
        .unwrap_or_else(|| "default".to_string());
    if single_instance::focus_existing_instance(&instance_scope) {
        return Ok(());
    }
    let icon = image::load_from_memory(include_bytes!("../ui/icon.png"))
        .ok()
        .map(|img| {
            let rgba = img.to_rgba8();
            egui::IconData {
                rgba: rgba.as_raw().clone(),
                width: rgba.width(),
                height: rgba.height(),
            }
        });
    let mut viewport = egui::ViewportBuilder::default()
        .with_inner_size([1180.0, 760.0])
        .with_min_inner_size([900.0, 600.0])
        .with_position([40.0, 40.0])
        // Wayland matches a window to its .desktop entry through the app_id;
        // without it the dock/task switcher shows a generic icon even though
        // the launcher icon is installed. Must match flashcli-desktop.desktop.
        .with_app_id("flashcli-desktop");
    if let Some(icon) = icon {
        viewport = viewport.with_icon(std::sync::Arc::new(icon));
    }
    let options = eframe::NativeOptions {
        viewport,
        ..Default::default()
    };
    eframe::run_native(
        "flashcli-desktop",
        options,
        Box::new(|cc| Ok(Box::new(App::new(cc)))),
    )
}

#[cfg(test)]
mod tests;

#[cfg(test)]
mod display_tests;
