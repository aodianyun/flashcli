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

#[cfg(not(windows))]
mod platform {
    pub(crate) fn focus_existing_instance(_scope: &str) -> bool {
        false
    }
}

pub(crate) use platform::focus_existing_instance;

#[cfg(all(windows, test))]
pub(crate) use platform::{acquire_for_test, instance_name_for_test};
