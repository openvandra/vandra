#[cfg(any(target_os = "macos", target_os = "ios"))]
mod camera;
#[cfg(unix)]
mod disk_file;
#[cfg(any(target_os = "macos", target_os = "ios"))]
mod microphone;
mod pair_socket;
#[cfg(target_os = "macos")]
mod save_file;
use nsh_core::prelude::*;

#[cfg(any(target_os = "macos", target_os = "ios"))]
mod datagram;
#[cfg(any(target_os = "macos", target_os = "ios"))]
mod discovery;
#[cfg(target_os = "ios")]
mod scanner;
#[cfg(target_os = "ios")]
mod shell_bar;

/// A bounded binary socket exclusively for password pairing to an isolated loopback Node.
#[module]
pub struct PairSocket;
#[module]
impl PairSocket {
    /// Opens only the exact loopback URL and matching web Origin.
    pub async fn open(url: String, origin: String) -> Result<u32, String> {
        blocking(move || pair_socket::open(url, origin))
            .await
            .map_err(|_| "Pairing task failed".to_string())?
    }
    /// Enqueues one bounded base64 binary frame.
    pub async fn send(id: u32, data: String) -> Result<(), String> {
        pair_socket::send(id, data)
    }
    /// Reads one b-prefixed base64 frame; empty string means timeout, null means closed.
    pub async fn receive(id: u32) -> Result<Option<String>, String> {
        blocking(move || pair_socket::receive(id))
            .await
            .map_err(|_| "Pairing task failed".to_string())?
    }
    /// Releases the socket and requests a WebSocket close.
    pub async fn close(id: u32) {
        pair_socket::close(id);
    }
}

/// One QR pairing scan, with paste pairing available on unsupported devices.
#[module]
pub struct QrScanner;
#[module]
impl QrScanner {
    /// Scans one QR code or returns null on cancellation; rejects unsupported devices.
    pub async fn scan() -> Result<Option<String>, String> {
        #[cfg(target_os = "ios")]
        {
            blocking(scanner::scan)
                .await
                .map_err(|_| "Scanner task failed".to_string())?
        }
        #[cfg(not(target_os = "ios"))]
        Err("QR scanning is unavailable outside iOS. Paste a pairing link instead.".into())
    }
    /// Dismisses only the scanner opened by this module.
    pub async fn cancel() -> Result<(), String> {
        #[cfg(target_os = "ios")]
        scanner::cancel();
        Ok(())
    }
}

/// The workspace's buttons in an iPhone Duo's vertical bar.
#[module]
pub struct ShellBar;
#[module]
impl ShellBar {
    /// Lays the bar over the app where the phone has one; false where the
    /// system has no such bar at all, and nothing more is heard.
    pub async fn start() -> Result<bool, String> {
        #[cfg(target_os = "ios")]
        {
            Ok(shell_bar::start())
        }
        #[cfg(not(target_os = "ios"))]
        Ok(false)
    }
    /// What its buttons show, as JSON; `null` takes the bar away.
    pub async fn show(state: String) -> Result<(), String> {
        #[cfg(target_os = "ios")]
        {
            shell_bar::show(state)
        }
        #[cfg(not(target_os = "ios"))]
        {
            let _ = state;
            Ok(())
        }
    }
    /// The next thing it says, as JSON: its side of the screen (`edge`), how
    /// far over the screen's foot it ends (`foot`), a button (`tap`) or a line
    /// of its menu (`menu`). Null after a while with nothing.
    pub async fn next() -> Result<Option<String>, String> {
        #[cfg(target_os = "ios")]
        {
            blocking(shell_bar::next)
                .await
                .map_err(|_| "The bar's task failed".to_string())
        }
        #[cfg(not(target_os = "ios"))]
        Ok(None)
    }
}

/// Bounded, user-requested Bonjour browsing for nearby Vandra Nodes.
#[module]
pub struct LanDiscovery;
#[module]
impl LanDiscovery {
    /// Browses Bonjour for five seconds while asking by datagram for two, and
    /// returns at most 64 bounded advertisements as JSON.
    pub async fn scan() -> Result<String, String> {
        #[cfg(any(target_os = "macos", target_os = "ios"))]
        {
            blocking(|| {
                let asked =
                    std::thread::spawn(|| datagram::scan(std::time::Duration::from_secs(2)));
                let browsed = discovery::scan();
                merge(browsed, asked.join().unwrap_or_default())
            })
            .await
            .map_err(|_| "Discovery task failed".to_string())?
        }
        #[cfg(not(any(target_os = "macos", target_os = "ios")))]
        Err("Nearby discovery is available only on iOS and macOS.".into())
    }
    /// Stops the current discovery and closes its resolving connections.
    pub async fn cancel() -> Result<(), String> {
        #[cfg(any(target_os = "macos", target_os = "ios"))]
        discovery::cancel();
        Ok(())
    }
}

/// Bonjour's rows and datagram discovery's in one JSON array; Bonjour's
/// failure stands only if datagrams found nothing either.
#[cfg(any(target_os = "macos", target_os = "ios"))]
fn merge(browsed: Result<String, String>, asked: Vec<String>) -> Result<String, String> {
    let mut rows: Vec<String> = asked;
    match browsed {
        Ok(json) => {
            let inner = json
                .trim()
                .trim_start_matches('[')
                .trim_end_matches(']')
                .trim();
            if !inner.is_empty() {
                rows.insert(0, inner.to_string());
            }
        }
        Err(e) if rows.is_empty() => return Err(e),
        Err(_) => {}
    }
    Ok(format!("[{}]", rows.join(",")))
}

#[cfg(not(any(target_os = "macos", target_os = "ios")))]
fn unsupported(device: &str) -> String {
    let platform = if cfg!(target_os = "android") {
        "Android yet"
    } else {
        "this platform"
    };
    format!("{device} capture is not supported on {platform}.")
}

#[native_module("vandra-mobile")]
fn native(registry: &mut Registry) {
    registry.module::<FileSave>();
    registry.module::<DiskFiles>();
    registry.module::<Microphone>();
    registry.module::<Camera>();
    registry.module::<PairSocket>();
    registry.module::<QrScanner>();
    registry.module::<ShellBar>();
    registry.module::<LanDiscovery>();
}

/// Bounded PCM capture for the Node's configured dictation engine.
#[module]
pub struct Microphone;
#[module]
impl Microphone {
    /// Requests microphone access and starts 16 kHz mono signed PCM capture.
    pub async fn start() -> Result<u32, String> {
        #[cfg(any(target_os = "macos", target_os = "ios"))]
        {
            blocking(microphone::start)
                .await
                .map_err(|_| "Microphone task failed".to_string())?
        }
        #[cfg(not(any(target_os = "macos", target_os = "ios")))]
        Err(unsupported("Microphone"))
    }
    /// Reads one bounded base64 frame, or null while waiting for audio.
    pub async fn next(id: u32) -> Result<Option<String>, String> {
        #[cfg(any(target_os = "macos", target_os = "ios"))]
        {
            microphone::next(id)
        }
        #[cfg(not(any(target_os = "macos", target_os = "ios")))]
        {
            let _ = id;
            Err(unsupported("Microphone"))
        }
    }
    /// Stops recording while retaining the bounded final frames for draining.
    pub async fn finish(id: u32) -> Result<(), String> {
        #[cfg(any(target_os = "macos", target_os = "ios"))]
        {
            blocking(move || microphone::finish(id))
                .await
                .map_err(|_| "Microphone task failed".to_string())?;
        }
        #[cfg(not(any(target_os = "macos", target_os = "ios")))]
        let _ = id;
        Ok(())
    }
    /// Stops only the named capture and discards its buffered audio.
    pub async fn stop(id: u32) {
        #[cfg(any(target_os = "macos", target_os = "ios"))]
        microphone::stop(id);
        #[cfg(not(any(target_os = "macos", target_os = "ios")))]
        let _ = id;
    }
}

/// Bounded camera frames for a remote browser page.
#[module]
pub struct Camera;
#[module]
impl Camera {
    /// Requests camera access and starts bounded JPEG capture.
    pub async fn start() -> Result<u32, String> {
        #[cfg(any(target_os = "macos", target_os = "ios"))]
        {
            blocking(camera::start)
                .await
                .map_err(|_| "Camera task failed".to_string())?
        }
        #[cfg(not(any(target_os = "macos", target_os = "ios")))]
        Err(unsupported("Camera"))
    }
    /// Reads one bounded base64 frame, or null while waiting for a camera frame.
    pub async fn next(id: u32) -> Result<Option<String>, String> {
        #[cfg(any(target_os = "macos", target_os = "ios"))]
        {
            camera::next(id)
        }
        #[cfg(not(any(target_os = "macos", target_os = "ios")))]
        {
            let _ = id;
            Err(unsupported("Camera"))
        }
    }
    /// Stops only the named capture and discards its buffered frame.
    pub async fn stop(id: u32) {
        #[cfg(any(target_os = "macos", target_os = "ios"))]
        camera::stop(id);
        #[cfg(not(any(target_os = "macos", target_os = "ios")))]
        let _ = id;
    }
}

/// Saves bounded downloaded bytes to a destination explicitly chosen in the system dialog.
#[module]
pub struct FileSave;
#[module]
impl FileSave {
    /// Returns false on cancellation. Only macOS uses this; phones use system sharing.
    pub async fn save(name: String, data: String) -> Result<bool, String> {
        #[cfg(target_os = "macos")]
        {
            blocking(move || save_file::save(name, data))
                .await
                .map_err(|_| "Save task failed".to_string())?
        }
        #[cfg(not(target_os = "macos"))]
        {
            let _ = (name, data);
            Err("Saving through this dialog is unavailable on this platform.".into())
        }
    }
}

/// Reads a file the user chose a piece at a time, so that a large one is sent
/// without being held whole.
#[module]
pub struct DiskFiles;
#[module]
impl DiskFiles {
    /// The paths the user chooses in the system's dialog; none, cancelled.
    /// Only macOS has it.
    pub async fn choose() -> Result<Vec<String>, String> {
        #[cfg(target_os = "macos")]
        {
            blocking(disk_file::choose)
                .await
                .map_err(|_| "Choosing files failed".to_string())?
        }
        #[cfg(not(target_os = "macos"))]
        Err("Choosing files by path is unavailable on this platform.".into())
    }
    /// A regular file's size and when it last changed. Fails with `folder`,
    /// `special` or `unreadable`.
    pub async fn stat(path: String) -> Result<Vec<f64>, String> {
        #[cfg(unix)]
        {
            blocking(move || disk_file::stat(&path))
                .await
                .map_err(|_| "File task failed".to_string())?
        }
        #[cfg(not(unix))]
        {
            let _ = path;
            Err("unreadable".into())
        }
    }
    /// Whether this build can make a thumbnail without uploading the file.
    pub async fn previews() -> Result<bool, String> {
        Ok(cfg!(target_os = "macos"))
    }
    /// A small preview of a streamed photo still matching the file chosen.
    pub async fn preview(path: String, was: Vec<f64>) -> Result<String, String> {
        #[cfg(target_os = "macos")]
        {
            blocking(move || disk_file::preview(&path, &was))
                .await
                .map_err(|_| "File task failed".to_string())?
        }
        #[cfg(not(target_os = "macos"))]
        {
            let _ = (path, was);
            Err("No disk preview".into())
        }
    }
    /// At most 1 MiB at `offset`, while the file is still as `was` says; fails
    /// with `changed` or `unreadable`.
    pub async fn read(
        path: String,
        offset: f64,
        length: u32,
        was: Vec<f64>,
    ) -> Result<Vec<u8>, String> {
        #[cfg(unix)]
        {
            blocking(move || disk_file::read(&path, offset, length, &was))
                .await
                .map_err(|_| "File task failed".to_string())?
        }
        #[cfg(not(unix))]
        {
            let _ = (path, offset, length, was);
            Err("unreadable".into())
        }
    }
}
