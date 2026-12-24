use std::sync::Arc;

use crate::driver::AstralOsDriver;

#[cfg(target_os = "linux")]
pub mod linux;

#[cfg(target_os = "macos")]
pub mod macos;

#[cfg(target_os = "windows")]
pub mod windows;

#[must_use]
pub fn default_os_driver() -> Arc<dyn AstralOsDriver> {
    #[cfg(target_os = "linux")]
    {
        Arc::new(linux::LinuxAstralDriver::new())
    }
    #[cfg(target_os = "macos")]
    {
        Arc::new(macos::MacOsAstralDriver::new())
    }
    #[cfg(target_os = "windows")]
    {
        Arc::new(windows::WindowsAstralDriver::new())
    }
}
