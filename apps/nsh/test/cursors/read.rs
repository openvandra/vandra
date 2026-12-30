
/// Read the pointer in a disposable test host.
#[module]
pub struct CursorSample;
#[module]
impl CursorSample {
    /// Sample the current AppKit cursor on the main thread.
    pub async fn read() -> Result<i32, String> {
        #[cfg(target_os = "macos")]
        {
            unsafe extern "C" {
                fn test_cursor() -> i32;
            }
            // The Swift reader synchronizes with the window's main queue.
            blocking(|| unsafe { test_cursor() }).await.map_err(|_| "Cursor sample failed".into())
        }
        #[cfg(not(target_os = "macos"))]
        Err("Requires a macOS test window".into())
    }
}
