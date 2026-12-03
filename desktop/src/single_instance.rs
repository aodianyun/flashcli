//! Single-instance guard for the desktop client.
//!
//! The installer and Start menu can launch the executable repeatedly. Without
//! a guard every launch creates another window and another set of polling
//! threads. On Windows a session-local named mutex decides the owner; later
//! launches focus the existing window and exit.

#[cfg(windows)]
mod platform {
    use std::ffi::OsStr;
    use std::os::windows::ffi::OsStrExt;
    use std::time::Duration;

    use windows_sys::Win32::Foundation::{CloseHandle, GetLastError, ERROR_ALREADY_EXISTS};
    use windows_sys::Win32::System::Threading::CreateMutexW;
    use windows_sys::Win32::UI::WindowsAndMessaging::{
        FindWindowW, SetForegroundWindow, ShowWindow, SW_RESTORE,
    };

    const APP_TITLE: &str = "flashcli-desktop";

    fn wide(value: &str) -> Vec<u16> {
        OsStr::new(value).encode_wide().chain(Some(0)).collect()
    }

    /// Returns true when another process already owns `name`.
    fn acquire(name: &str) -> bool {
        let name = wide(name);
        let handle = unsafe { CreateMutexW(std::ptr::null(), 1, name.as_ptr()) };
        if handle.is_null() {
            // If the mutex cannot be created, do not block the UI.
            return false;
        }
        let already = unsafe { GetLastError() } == ERROR_ALREADY_EXISTS;
        if already {
            unsafe { CloseHandle(handle) };
        }
        already
    }

    pub(crate) fn focus_existing_instance(scope: &str) -> bool {
        if !acquire(&instance_mutex(scope)) {
            return false;
        }
        let title = wide(APP_TITLE);
        // The first process may still be creating its window.
        for _ in 0..20 {
            let window = unsafe { FindWindowW(std::ptr::null(), title.as_ptr()) };
            if !window.is_null() {
                unsafe {
                    ShowWindow(window, SW_RESTORE);
                    SetForegroundWindow(window);
                }
                break;
            }
            std::thread::sleep(Duration::from_millis(50));
        }
        true
    }

    fn instance_mutex(scope: &str) -> String {
        // Separate client state (for example the UI acceptance tests' temporary
        // LOCALAPPDATA) gets its own instance; production installs share one.
        let mut hash = 0xcbf2_9ce4_8422_2325u64;
        for byte in scope.as_bytes() {
            hash ^= u64::from(*byte);
            hash = hash.wrapping_mul(0x0000_0100_0000_01b3);
        }
        format!("Local\\flashcli-desktop-single-instance-{hash:016x}")
    }

    #[cfg(test)]
    pub(crate) fn acquire_for_test(name: &str) -> bool {
        acquire(name)
    }

    #[cfg(test)]
    pub(crate) fn instance_name_for_test(scope: &str) -> String {
        instance_mutex(scope)
    }
}

#[cfg(target_os = "linux")]
mod platform {
    use std::fs;
    use std::os::unix::net::{UnixListener, UnixStream};
    use std::path::PathBuf;
    use std::process::{Command, Stdio};
    use std::sync::OnceLock;

    /// Keeps the listening socket alive for the process lifetime.
    static HOLDER: OnceLock<UnixListener> = OnceLock::new();

    fn socket_path(scope: &str) -> PathBuf {
        let mut hash = 0xcbf2_9ce4_8422_2325u64;
        for byte in scope.as_bytes() {
            hash ^= u64::from(*byte);
            hash = hash.wrapping_mul(0x0000_0100_0000_01b3);
        }
        let dir = if scope == "default" || scope.is_empty() {
            std::env::temp_dir()
        } else {
            PathBuf::from(scope)
        };
        let _ = fs::create_dir_all(&dir);
        dir.join(format!("single-instance-{hash:016x}.sock"))
    }

    /// Returns true when another live process already owns the socket.
    fn acquire(path: &PathBuf) -> bool {
        for _ in 0..2 {
            match UnixListener::bind(path) {
                Ok(listener) => {
                    let _ = HOLDER.set(listener);
                    return false;
                }
                Err(err) if err.kind() == std::io::ErrorKind::AddrInUse => {
                    if UnixStream::connect(path).is_ok() {
                        return true;
                    }
                    // Stale socket left by a crash: remove and retry.
                    let _ = fs::remove_file(path);
                }
                Err(_) => return false,
            }
        }
        false
    }

    pub(crate) fn focus_existing_instance(scope: &str) -> bool {
        if !acquire(&socket_path(scope)) {
            return false;
        }
        focus_window();
        true
    }

    /// Best-effort focus; the client still exits when no window tool is
    /// installed, so the single-instance guarantee holds either way.
    fn focus_window() {
        let attempts: &[(&str, &[&str])] = &[
            ("wmctrl", &["-a", "flashcli-desktop"]),
            ("xdotool", &["search", "--name", "flashcli-desktop", "windowactivate"]),
        ];
        for (program, args) in attempts {
            if Command::new(program)
                .args(*args)
                .stdout(Stdio::null())
                .stderr(Stdio::null())
                .status()
                .map(|s| s.success())
                .unwrap_or(false)
            {
                return;
            }
        }
    }

    #[cfg(test)]
    pub(crate) fn acquire_for_test(name: &str) -> bool {
        acquire(&socket_path(name))
    }
}

#[cfg(all(unix, not(target_os = "linux")))]
mod platform {
    pub(crate) fn focus_existing_instance(_scope: &str) -> bool {
        false
    }
}

#[cfg(not(unix))]
mod platform {
    pub(crate) fn focus_existing_instance(_scope: &str) -> bool {
        false
    }
}

pub(crate) use platform::focus_existing_instance;

#[cfg(all(windows, test))]
pub(crate) use platform::{acquire_for_test, instance_name_for_test};

#[cfg(all(target_os = "linux", test))]
pub(crate) use platform::acquire_for_test;
