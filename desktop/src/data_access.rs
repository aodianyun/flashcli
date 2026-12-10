//! POSIX ACL grants for the local desktop.
//!
//! `flashserver` runs as a dedicated system account. Only the file owner (or
//! root) may change an ACL, so the signed-in user performs the grant here, in
//! the desktop process, and the daemon only reports whether the account can
//! read or write the path (`/api/v1/access/*`).

use serde::{Deserialize, Serialize};
use std::path::{Path, PathBuf};

/// Account the packaged runtime runs as. The daemon normally reports the real
/// name through `/api/v1/access/capabilities`; this is the fallback.
pub const DEFAULT_SERVICE_USER: &str = "flashserver";

/// One user-selected directory shared with the runtime.
#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct Grant {
    pub path: String,
    #[serde(default)]
    pub write: bool,
}

/// Persisted desktop preference. `applied` is the last state the desktop
/// successfully wrote to disk (used to revoke grants removed from `grants`).
#[derive(Clone, Debug, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct DataAccessSettings {
    /// False until the first-run dialog (or the settings page) records a
    /// decision, so an upgrade asks exactly once.
    #[serde(default)]
    pub asked: bool,
    #[serde(default)]
    pub enabled: bool,
    #[serde(default)]
    pub grants: Vec<Grant>,
    #[serde(default)]
    pub applied: Vec<Grant>,
}

impl DataAccessSettings {
    /// Turning the feature on starts with the whole home, read-write (the
    /// first-run default); the settings page lets the user narrow it or make it
    /// read-only.
    pub fn set_enabled(&mut self, enabled: bool, home: Option<&Path>) {
        self.enabled = enabled;
        if enabled {
            if self.grants.is_empty() {
                if let Some(home) = home {
                    let path = normalize_path(&home.display().to_string())
                        .unwrap_or_else(|| home.to_path_buf());
                    self.grants.push(Grant {
                        path: path.display().to_string(),
                        write: true,
                    });
                }
            }
        } else {
            self.grants.clear();
        }
    }
}

/// Daemon answer from `POST /api/v1/access/check`.
#[derive(Clone, Debug, Default, Deserialize)]
pub struct AccessCheck {
    #[serde(default)]
    pub readable: bool,
    #[serde(default)]
    pub writable: bool,
    #[serde(default)]
    pub is_dir: bool,
    #[serde(default)]
    pub reason: String,
}

/// Daemon answer from `GET /api/v1/access/capabilities`.
#[derive(Clone, Debug, Default, Deserialize)]
pub struct AccessCapabilities {
    #[serde(default)]
    pub platform: String,
    #[serde(default)]
    pub service_user: String,
    #[serde(default)]
    pub acls: bool,
}

/// Result returned from the background apply thread.
#[derive(Clone, Debug, Default)]
pub struct Applied {
    pub applied: Vec<Grant>,
    pub checks: Vec<(String, AccessCheck)>,
    pub service_user: String,
    /// Entries that could not be changed (mount points, immutable files, etc.).
    pub skipped: usize,
}

/// A failed apply/revoke pass. `revoke` distinguishes a failed removal (keep the
/// applied state so the user can retry) from a failed grant (keep the desired
/// list so the user can retry).
#[derive(Clone, Debug)]
pub struct Failure {
    pub message: String,
    pub revoke: bool,
}

/// One apply/revoke pass.
#[derive(Debug, Default, PartialEq, Eq)]
pub struct Plan {
    pub revoke: Vec<Grant>,
    pub grant: Vec<Grant>,
}

impl Plan {
    pub fn is_empty(&self) -> bool {
        self.revoke.is_empty() && self.grant.is_empty()
    }
}

/// The home directory of the desktop user.
pub fn home_dir() -> Option<PathBuf> {
    std::env::var_os("HOME")
        .filter(|v| !v.is_empty())
        .or_else(|| std::env::var_os("USERPROFILE").filter(|v| !v.is_empty()))
        .map(PathBuf::from)
}

/// Absolutize a user-entered path; `~` and `~/x` expand to the home directory.
/// Returns `None` for empty or relative input.
pub fn normalize_path(raw: &str) -> Option<PathBuf> {
    let raw = raw.trim();
    if raw.is_empty() || raw.contains('\0') {
        return None;
    }
    let path = if raw == "~" {
        home_dir()?
    } else if let Some(rest) = raw.strip_prefix("~/") {
        home_dir()?.join(rest)
    } else {
        PathBuf::from(raw)
    };
    if !path.is_absolute() {
        return None;
    }
    // Keep the canonical form when it exists so duplicates collapse; a missing
    // path stays as typed and the daemon reports "not found".
    Some(std::fs::canonicalize(&path).unwrap_or(path))
}

/// Deduplicate by path, keeping the last permission choice.
pub fn dedupe(grants: &[Grant]) -> Vec<Grant> {
    let mut out: Vec<Grant> = Vec::new();
    for grant in grants {
        if let Some(existing) = out.iter_mut().find(|g| g.path == grant.path) {
            *existing = grant.clone();
        } else {
            out.push(grant.clone());
        }
    }
    out
}

/// ACL permission bits: `rX` for read-only, `rwX` for read-write. The capital
/// `X` only adds execute on directories, so files remain non-executable.
pub fn acl_mode(write: bool) -> &'static str {
    if write {
        "rwX"
    } else {
        "rX"
    }
}

/// One external command (program + argv) used by `apply`.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct CommandSpec {
    pub program: String,
    pub args: Vec<String>,
}

/// The signed-in user. Only the file owner may change an ACL, so the grant is
/// restricted to entries owned by this account; root-owned leftovers from a
/// `sudo` command are skipped instead of failing the whole recursive grant.
pub fn current_user() -> Option<String> {
    for key in ["USER", "LOGNAME"] {
        if let Ok(value) = std::env::var(key) {
            let value = value.trim();
            if !value.is_empty() {
                return Some(value.to_string());
            }
        }
    }
    None
}

/// `setfacl`/`find` invocations that grant the account access plus inherited
/// defaults. With an owner, only that user's entries are touched; without one
/// (environment without USER/LOGNAME) the old recursive form is used.
pub fn grant_commands(user: &str, owner: Option<&str>, grant: &Grant) -> Vec<CommandSpec> {
    let mode = format!("u:{user}:{}", acl_mode(grant.write));
    let Some(owner) = owner else {
        return vec![
            CommandSpec {
                program: "setfacl".into(),
                args: vec!["-R".into(), "-m".into(), mode.clone(), "--".into(), grant.path.clone()],
            },
            CommandSpec {
                program: "setfacl".into(),
                args: vec![
                    "-R".into(),
                    "-d".into(),
                    "-m".into(),
                    mode,
                    "--".into(),
                    grant.path.clone(),
                ],
            },
        ];
    };
    vec![
        CommandSpec {
            program: "find".into(),
            args: vec![
                grant.path.clone(),
                "-xdev".into(),
                "-user".into(),
                owner.into(),
                "(".into(),
                "-type".into(),
                "f".into(),
                "-o".into(),
                "-type".into(),
                "d".into(),
                ")".into(),
                "-exec".into(),
                "setfacl".into(),
                "-m".into(),
                mode.clone(),
                "--".into(),
                "{}".into(),
                "+".into(),
            ],
        },
        CommandSpec {
            program: "find".into(),
            args: vec![
                grant.path.clone(),
                "-xdev".into(),
                "-user".into(),
                owner.into(),
                "-type".into(),
                "d".into(),
                "-exec".into(),
                "setfacl".into(),
                "-d".into(),
                "-m".into(),
                mode,
                "--".into(),
                "{}".into(),
                "+".into(),
            ],
        },
    ]
}

/// Commands that remove both the access and default entries.
pub fn revoke_commands(user: &str, owner: Option<&str>, grant: &Grant) -> Vec<CommandSpec> {
    let entry = format!("u:{user}");
    let Some(owner) = owner else {
        return vec![
            CommandSpec {
                program: "setfacl".into(),
                args: vec!["-R".into(), "-x".into(), entry.clone(), "--".into(), grant.path.clone()],
            },
            CommandSpec {
                program: "setfacl".into(),
                args: vec![
                    "-R".into(),
                    "-d".into(),
                    "-x".into(),
                    entry,
                    "--".into(),
                    grant.path.clone(),
                ],
            },
        ];
    };
    vec![
        CommandSpec {
            program: "find".into(),
            args: vec![
                grant.path.clone(),
                "-xdev".into(),
                "-user".into(),
                owner.into(),
                "(".into(),
                "-type".into(),
                "f".into(),
                "-o".into(),
                "-type".into(),
                "d".into(),
                ")".into(),
                "-exec".into(),
                "setfacl".into(),
                "-x".into(),
                entry.clone(),
                "--".into(),
                "{}".into(),
                "+".into(),
            ],
        },
        CommandSpec {
            program: "find".into(),
            args: vec![
                grant.path.clone(),
                "-xdev".into(),
                "-user".into(),
                owner.into(),
                "-type".into(),
                "d".into(),
                "-exec".into(),
                "setfacl".into(),
                "-d".into(),
                "-x".into(),
                entry,
                "--".into(),
                "{}".into(),
                "+".into(),
            ],
        },
    ]
}

/// Diff last-applied against desired. A changed permission is re-applied with
/// `-m`, which replaces the existing entry (works for both widening and
/// narrowing).
pub fn plan(applied: &[Grant], desired: &[Grant]) -> Plan {
    let desired = dedupe(desired);
    let mut plan = Plan::default();
    for old in applied {
        match desired.iter().find(|g| g.path == old.path) {
            None => plan.revoke.push(old.clone()),
            Some(new) if new.write != old.write => plan.grant.push(new.clone()),
            Some(_) => {}
        }
    }
    for new in &desired {
        if !applied.iter().any(|g| g.path == new.path) {
            plan.grant.push(new.clone());
        }
    }
    plan
}

/// Apply the plan. Per-entry `setfacl` failures are counted and skipped: the
/// user cannot grant files they do not own, and mount points (portal, gvfs)
/// reject ACLs. A missing `setfacl` is still a hard error. Revokes are best
/// effort so a deleted directory cannot block the UI.
pub fn apply(user: &str, owner: Option<&str>, plan: &Plan) -> Result<usize, String> {
    std::process::Command::new("setfacl")
        .arg("--version")
        .output()
        .map_err(|err| format!("运行 setfacl 失败（请安装 acl 包）: {err}"))?;
    let mut skipped = std::collections::HashSet::new();
    for grant in &plan.revoke {
        for cmd in revoke_commands(user, owner, grant) {
            // Ignore "no such file" and "no such entry": the desired end state
            // (no access) already holds.
            let _ = std::process::Command::new(&cmd.program)
                .current_dir(&grant.path)
                .args(&cmd.args)
                .output();
        }
    }
    for grant in &plan.grant {
        for cmd in grant_commands(user, owner, grant) {
            let out = std::process::Command::new(&cmd.program)
                .current_dir(&grant.path)
                .args(&cmd.args)
                .output()
                .map_err(|err| format!("运行 {} 失败（请安装 acl/findutils）: {err}", cmd.program))?;
            if out.status.success() {
                continue;
            }
            let stderr = String::from_utf8_lossy(&out.stderr);
            let mut saw_setfacl = false;
            for line in setfacl_failures(&stderr) {
                saw_setfacl = true;
                skipped.insert(line.to_string());
            }
            // `find` also exits non-zero for unreadable subdirectories; that is
            // not a grant failure. If setfacl did report an entry, it is
            // counted above and the rest of the tree was still processed.
            if !saw_setfacl && cmd.program == "setfacl" {
                return Err(format!(
                    "无法授权 {}: {}",
                    grant.path,
                    if stderr.trim().is_empty() {
                        format!("setfacl 退出码 {:?}", out.status.code())
                    } else {
                        stderr.trim().to_string()
                    }
                ));
            }
        }
    }
    Ok(skipped.len())
}

/// per-entry `setfacl` error lines (one per path it could not change).
fn setfacl_failures(stderr: &str) -> impl Iterator<Item = &str> {
    stderr
        .lines()
        .map(str::trim)
        .filter(|line| line.starts_with("setfacl:"))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn g(path: &str, write: bool) -> Grant {
        Grant {
            path: path.into(),
            write,
        }
    }

    #[test]
    fn grant_commands_scope_the_recursive_grant_to_the_current_user() {
        let cmds = grant_commands("flashserver", Some("alice"), &g("/home/alice", false));
        assert_eq!(cmds.len(), 2);
        assert_eq!(cmds[0].program, "find");
        assert!(cmds[0].args.contains(&"-xdev".to_string()));
        assert!(cmds[0].args.contains(&"-user".to_string()));
        assert!(cmds[0].args.contains(&"alice".to_string()));
        assert!(cmds[0].args.contains(&"u:flashserver:rX".to_string()));
        assert!(cmds[0].args.contains(&"{}".to_string()));
        // The default ACL only applies to directories.
        assert!(cmds[1].args.contains(&"-d".to_string()));
        assert!(cmds[1].args.contains(&"-type".to_string()));
        assert!(cmds[1].args.contains(&"d".to_string()));
    }

    #[test]
    fn write_grants_use_rwx() {
        let cmds = grant_commands("flashserver", Some("alice"), &g("/data", true));
        assert!(cmds[0].args.contains(&"u:flashserver:rwX".to_string()));
        assert!(cmds[1].args.contains(&"u:flashserver:rwX".to_string()));
    }

    #[test]
    fn grant_commands_fall_back_to_recursive_setfacl_without_a_user() {
        let cmds = grant_commands("flashserver", None, &g("/data", true));
        assert_eq!(cmds.len(), 2);
        assert_eq!(cmds[0].program, "setfacl");
        assert!(cmds[0].args.contains(&"-R".to_string()));
        assert!(cmds[0].args.contains(&"u:flashserver:rwX".to_string()));
    }

    #[test]
    fn revoke_commands_scope_to_the_current_user() {
        let cmds = revoke_commands("flashserver", Some("alice"), &g("/data", true));
        assert_eq!(cmds.len(), 2);
        assert_eq!(cmds[0].program, "find");
        assert!(cmds[0].args.contains(&"-user".to_string()));
        assert!(cmds[0].args.contains(&"alice".to_string()));
        assert!(cmds[0].args.contains(&"u:flashserver".to_string()));
        assert!(cmds[1].args.contains(&"-d".to_string()));
        assert!(cmds[1].args.contains(&"-x".to_string()));
    }

    #[test]
    fn plan_grants_new_paths_and_revokes_removed_ones() {
        let applied = vec![g("/a", false), g("/b", false)];
        let desired = vec![g("/b", false), g("/c", true)];
        let plan = plan(&applied, &desired);
        assert_eq!(plan.revoke, vec![g("/a", false)]);
        assert_eq!(plan.grant, vec![g("/c", true)]);
    }

    #[test]
    fn plan_reapplies_changed_permissions() {
        let applied = vec![g("/a", false), g("/b", true)];
        let desired = vec![g("/a", true), g("/b", false)];
        let plan = plan(&applied, &desired);
        assert!(plan.revoke.is_empty());
        assert_eq!(plan.grant, vec![g("/a", true), g("/b", false)]);
    }

    #[test]
    fn plan_is_empty_when_nothing_changed() {
        let same = vec![g("/a", false), g("/b", true)];
        assert!(plan(&same, &same).is_empty());
    }

    #[test]
    fn dedupe_keeps_last_permission() {
        let out = dedupe(&[g("/a", false), g("/a", true), g("/b", false)]);
        assert_eq!(out, vec![g("/a", true), g("/b", false)]);
    }

    #[test]
    fn normalize_path_rejects_relative_and_empty() {
        assert!(normalize_path("").is_none());
        assert!(normalize_path("relative/dir").is_none());
        assert!(normalize_path("~").is_some());
    }

    #[test]
    fn enabling_starts_with_the_whole_home_read_write() {
        let home = home_dir().expect("home");
        let expected = normalize_path(&home.display().to_string())
            .unwrap_or(home.clone())
            .display()
            .to_string();
        let mut settings = DataAccessSettings::default();
        settings.set_enabled(true, Some(&home));
        assert!(settings.enabled);
        assert_eq!(settings.grants.len(), 1);
        assert_eq!(settings.grants[0].path, expected);
        assert!(settings.grants[0].write);
        settings.set_enabled(false, Some(&home));
        assert!(settings.grants.is_empty());
    }

    #[test]
    fn setfacl_failures_extract_only_setfacl_lines() {
        let stderr = "find: '/root': Permission denied\n\
                      setfacl: /home/a: Operation not permitted\n\
                      setfacl: /home/b: Operation not supported";
        let lines: Vec<_> = setfacl_failures(stderr).collect();
        assert_eq!(lines.len(), 2);
        assert_eq!(lines[0], "setfacl: /home/a: Operation not permitted");
    }

    #[test]
    fn settings_survive_a_json_roundtrip() {
        let settings = DataAccessSettings {
            asked: true,
            enabled: true,
            grants: vec![g("/home/alice", false), g("/data", true)],
            applied: vec![g("/home/alice", false)],
        };
        let text = serde_json::to_string(&settings).unwrap();
        let back: DataAccessSettings = serde_json::from_str(&text).unwrap();
        assert_eq!(settings, back);
    }

    #[test]
    fn older_settings_default_to_not_asked() {
        let back: DataAccessSettings = serde_json::from_str("{}").unwrap();
        assert!(!back.asked);
        assert!(!back.enabled);
        assert!(back.grants.is_empty());
    }
}
