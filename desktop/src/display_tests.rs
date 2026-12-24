use super::*;

#[test]
fn display_paths_shorten_only_complete_user_home_prefixes() {
    let unix_home = "/home/alice";
    assert_eq!(
        shorten_user_home_paths("/home/alice/.flashcli/runtimes/x", unix_home, false),
        "~/.flashcli/runtimes/x"
    );
    assert_eq!(
        shorten_user_home_paths("venv: /home/alice/x", unix_home, false),
        "venv: ~/x"
    );
    assert_eq!(
        shorten_user_home_paths("/home/alice2/x /backup/home/alice/x", unix_home, false),
        "/home/alice2/x /backup/home/alice/x"
    );
    assert_eq!(
        shorten_user_home_paths("https://example.test/home/alice/x", unix_home, false),
        "https://example.test/home/alice/x"
    );

    let windows_home = r"C:\Users\Alice";
    assert_eq!(
        shorten_user_home_paths(r"C:\Users\Alice\AppData\Local\flashcli", windows_home, true),
        r"~\AppData\Local\flashcli"
    );
    assert_eq!(
        shorten_user_home_paths(r"c:\users\alice\AppData\Local\flashcli", windows_home, true),
        r"~\AppData\Local\flashcli"
    );
    assert_eq!(
        shorten_user_home_paths("C:/Users/Alice/AppData/Local/flashcli", windows_home, true),
        "~/AppData/Local/flashcli"
    );
    assert_eq!(
        shorten_user_home_paths(r"C:\Users\Alice2\x D:\Users\Alice\x", windows_home, true),
        r"C:\Users\Alice2\x D:\Users\Alice\x"
    );
    assert_eq!(
        shorten_user_home_paths(r"C:\Users\Alice\a, C:\Users\Alice\b", windows_home, true),
        r"~\a, ~\b"
    );
    assert_eq!(
        shorten_user_home_paths(r"C:\Users\Alice\x", r"C:\", true),
        r"C:\Users\Alice\x"
    );
}

#[test]
fn job_log_ingestion_abbreviates_user_home() {
    let home = client_home();
    assert!(!home.is_empty() && home != "/", "test host has no usable home");
    let dir = std::path::Path::new(&home).join("flashcli-display-probe");
    let mut log = String::new();
    append_app_log(&mut log, &format!("venv: creating {}", dir.display()));
    assert!(log.starts_with("venv: creating ~"), "log = {log:?}");
    assert!(
        !log.contains(&home),
        "full home leaked into job log: {log:?}"
    );
}
