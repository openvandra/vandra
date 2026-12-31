use std::{
    fs,
    io::Read,
    net::TcpListener,
    os::unix::fs::{DirBuilderExt, OpenOptionsExt},
    path::{Path, PathBuf},
    process::{Child, Command, Stdio},
    sync::{
        Mutex, OnceLock,
        atomic::{AtomicU16, Ordering},
    },
    thread,
    time::{Duration, Instant},
};

enum Running {
    Child(Child),
    External(PathBuf),
}
static NODE: Mutex<Option<Running>> = Mutex::new(None);
// One desktop process owns one directory. Its existing client keeps dialing
// the endpoint it received, even when the configured port differs.
static ATTACHED_PORT: AtomicU16 = AtomicU16::new(0);
const KEY_LIMIT: u64 = super::store::MAX_BYTES as u64;

// Keep the directory and its process lock stable across bundle renames.
// This must match the desktop runtime's dataDir in nsh.json.
pub(crate) fn data_directory(home: &Path) -> PathBuf {
    home.join("Library/Application Support/org.openvandra.vandra")
}

// Lock the directory itself, separate from the short identity transaction
// lock. Keeping the descriptor in the process also covers a hidden window.
// The kernel releases it on exit, including an unexpected termination.
pub fn claim_directory() -> Result<bool, String> {
    static OWNER: OnceLock<fs::File> = OnceLock::new();
    if OWNER.get().is_some() {
        return Ok(true);
    }
    let home = std::env::var_os("HOME").ok_or("Cannot locate the home directory")?;
    let Some(lock) = try_directory(Path::new(&home))? else {
        return Ok(false);
    };
    #[cfg(target_os = "macos")]
    crate::upgrade::remember();
    let _ = OWNER.set(lock);
    Ok(true)
}

fn try_directory(home: &Path) -> Result<Option<fs::File>, String> {
    let path = data_directory(home);
    let failure = |_| "Cannot open the app data directory".to_string();
    fs::DirBuilder::new()
        .recursive(true)
        .mode(0o700)
        .create(&path)
        .map_err(failure)?;
    let file = fs::OpenOptions::new()
        .read(true)
        .custom_flags(libc::O_DIRECTORY | libc::O_NOFOLLOW)
        .open(path)
        .map_err(failure)?;
    match file.try_lock() {
        Ok(()) => Ok(Some(file)),
        Err(fs::TryLockError::WouldBlock) => Ok(None),
        Err(fs::TryLockError::Error(error)) => Err(failure(error)),
    }
}

pub struct Config {
    pub home: PathBuf,
    pub helper: PathBuf,
    pub synthetic: bool,
    pub port: u16,
    pub desktop_dir: Option<PathBuf>,
}

impl Config {
    pub fn installed() -> Result<Self, String> {
        if !cfg!(target_os = "macos") {
            return Err("Starting a Node is available on macOS only".into());
        }
        let home = std::env::var_os("HOME").ok_or("Cannot locate the home directory")?;
        let executable = std::env::current_exe().map_err(|_| "Cannot locate this app")?;
        let parent = executable.parent().ok_or("Cannot locate this app")?;
        // Packaged helper, or a development helper beside the native host.
        let bundled = parent.join("../Helpers/vandra");
        let desktop_dir = bundled.is_file().then(|| {
            std::env::var_os("VANDRA_DIR")
                .map(PathBuf::from)
                .unwrap_or_else(|| Path::new(&home).join("Library/Application Support/vandra"))
        });
        let helper = if bundled.is_file() {
            bundled
        } else {
            parent.join("vandra")
        };
        Ok(Self {
            home: home.into(),
            helper,
            synthetic: false,
            port: if desktop_dir.is_some() {
                let address =
                    std::env::var("VANDRA_LISTEN").unwrap_or_else(|_| "127.0.0.1:7878".into());
                address
                    .strip_prefix("127.0.0.1:")
                    .and_then(|s| s.parse::<u16>().ok())
                    .filter(|port| *port > 1024)
                    .ok_or("Invalid desktop loopback address")?
            } else {
                listen_port(std::env::var("VANDRA_NATIVE_LISTEN").ok().as_deref())?
            },
            desktop_dir,
        })
    }

    fn dir(&self) -> PathBuf {
        self.desktop_dir
            .clone()
            .unwrap_or_else(|| data_directory(&self.home).join("node"))
    }

    pub fn exists(&self) -> Result<bool, String> {
        match fs::metadata(self.dir().join("identity.json")) {
            Ok(meta) if meta.is_file() => Ok(true),
            Err(error) if error.kind() == std::io::ErrorKind::NotFound => Ok(false),
            _ => Err("Cannot check the saved Node identity".into()),
        }
    }

    fn command(&self) -> Command {
        let mut command = Command::new(&self.helper);
        if self.synthetic {
            command
                .env_clear()
                .env("HOME", &self.home)
                .env("PATH", "/usr/bin:/bin");
        }
        command
    }
}

fn listen_port(value: Option<&str>) -> Result<u16, String> {
    let address = value.unwrap_or("127.0.0.1:7979");
    let port = address
        .strip_prefix("127.0.0.1:")
        .and_then(|port| port.parse::<u16>().ok())
        .filter(|port| *port > 1024 && *port != 7878)
        .ok_or(
            "VANDRA_NATIVE_LISTEN must be 127.0.0.1:PORT with an unprivileged port other than 7878",
        )?;
    Ok(port)
}

fn attached_port(key: &str) -> Option<u16> {
    let data = serde_json::from_str::<serde_json::Value>(key).ok()?;
    data.get("url")?
        .as_str()?
        .trim_end_matches('/')
        .strip_prefix("http://127.0.0.1:")?
        .parse::<u16>()
        .ok()
        .filter(|port| *port > 1024)
}

fn available_port(port: u16, desktop: bool) -> Result<(), String> {
    let setting = if desktop {
        "VANDRA_LISTEN"
    } else {
        "VANDRA_NATIVE_LISTEN"
    };
    TcpListener::bind(("127.0.0.1", port)).map(|_| ()).map_err(|error| {
        if error.kind() == std::io::ErrorKind::AddrInUse {
            format!("Port {port} is already in use on 127.0.0.1. Stop the other process or set {setting} to another isolated loopback port.")
        } else {
            format!("Cannot listen on 127.0.0.1:{port}: {error}")
        }
    })
}

pub fn validate_name(name: &str) -> Result<(), String> {
    if name.is_empty() {
        return Err("Enter a Network name".into());
    }
    if name.len() > 64 {
        return Err("Network name must be at most 64 UTF-8 bytes".into());
    }
    if name.chars().any(char::is_control) {
        return Err("Network name cannot contain control characters".into());
    }
    Ok(())
}

// The control socket closes before a tethered Node releases its directory.
// Wait for the owner, including when it listens on a custom port.
fn directory_owned(dir: &Path) -> Result<bool, String> {
    // Older releases hold only the control socket. Its path may survive a crash.
    match std::os::unix::net::UnixStream::connect(dir.join("control.sock")) {
        Ok(_) => return Ok(true),
        Err(error)
            if matches!(
                error.kind(),
                std::io::ErrorKind::NotFound | std::io::ErrorKind::ConnectionRefused
            ) => {}
        Err(_) => return Err("Cannot check the Node control socket".into()),
    }
    let file = match fs::OpenOptions::new()
        .read(true)
        .custom_flags(libc::O_NOFOLLOW | libc::O_NONBLOCK)
        .open(dir.join("owner.lock"))
    {
        Ok(file) => file,
        Err(error) if error.kind() == std::io::ErrorKind::NotFound => return Ok(false),
        Err(_) => return Err("Cannot inspect the Node lock".into()),
    };
    match file.try_lock_shared() {
        Ok(()) => Ok(false),
        Err(fs::TryLockError::WouldBlock) => Ok(true),
        Err(_) => Err("Cannot check the Node lock".into()),
    }
}

pub fn start(config: &Config, name: &str) -> Result<String, String> {
    let mut slot = NODE.lock().map_err(|_| "Node manager unavailable")?;
    if slot.is_some() {
        return Err("The native Node is already running".into());
    }
    if !config.exists()? {
        validate_name(name)?;
    }
    if !config.helper.is_file() {
        return Err("Node helper is missing. Install the packaged Vandra app.".into());
    }
    if config.desktop_dir.is_some() {
        let dir = config.dir();
        let deadline = Instant::now() + Duration::from_secs(10);
        while directory_owned(&dir)? {
            if let Ok(key) = app_key(config) {
                let port = attached_port(&key).ok_or("Invalid local Node endpoint")?;
                ATTACHED_PORT.store(port, Ordering::Relaxed);
                *slot = Some(Running::External(dir));
                return Ok(key);
            }
            if Instant::now() >= deadline {
                return Err("The existing Node is still busy. Try again shortly.".into());
            }
            thread::sleep(Duration::from_millis(100));
        }
        if config
            .home
            .join("Library/LaunchAgents/vandra.node.plist")
            .try_exists()
            .map_err(|_| "Cannot check the background service")?
        {
            let target = format!("gui/{}/vandra.node", unsafe { libc::getuid() });
            let status = Command::new("/bin/launchctl")
                .args(["print", &target])
                .stdout(Stdio::null())
                .stderr(Stdio::null())
                .status()
                .map_err(|_| "Cannot check the background service")?;
            // launchctl print reports a missing service separately from other errors.
            const SERVICE_NOT_FOUND: i32 = 113;
            if status.code() != Some(SERVICE_NOT_FOUND) {
                return Err(
                    "Check the Vandra background service before starting a local Node.".into(),
                );
            }
        }
    }
    fs::create_dir_all(config.dir()).map_err(|_| "Cannot create the native Node directory")?;
    let logs = if config.desktop_dir.is_some() {
        std::env::var_os("VANDRA_LOGS")
            .map(PathBuf::from)
            .unwrap_or_else(|| config.home.join("Library/Logs/Vandra"))
    } else {
        config.home.join("Library/Logs/Vandra NSH")
    };
    fs::create_dir_all(&logs).map_err(|_| "Cannot create the native log directory")?;
    let port = match ATTACHED_PORT.load(Ordering::Relaxed) {
        0 => config.port,
        previous if config.desktop_dir.is_some() => previous,
        _ => config.port,
    };
    let mut command = config.command();
    if !config.synthetic {
        if let Some(path) = crate::environment::login_path() {
            command.env("PATH", path);
        }
    }
    command
        .arg("node")
        .arg("--dir")
        .arg(config.dir())
        .arg("--listen")
        .arg(format!("127.0.0.1:{port}"))
        .arg("--agents")
        .arg(if config.synthetic {
            "fake".to_string()
        } else {
            std::env::var("VANDRA_AGENTS").unwrap_or_else(|_| "auto".into())
        })
        .arg("--invite=false")
        .arg("--stdin-tether")
        .arg("--log")
        .arg(logs.join("node.log"))
        .stdin(Stdio::piped())
        .stdout(Stdio::null())
        .stderr(Stdio::null());
    if config.desktop_dir.is_none() {
        command.arg("--scratch").arg(config.dir().join("projects"));
    } else if let Some(path) = std::env::var_os("VANDRA_SCRATCH") {
        command.arg("--scratch").arg(path);
    }
    if !name.is_empty() {
        command.arg("--network-name").arg(name);
    }
    available_port(port, config.desktop_dir.is_some())?;
    let mut child = command
        .spawn()
        .map_err(|_| "Cannot start the native Node helper")?;
    let deadline = Instant::now() + Duration::from_secs(20);
    let result = loop {
        match child.try_wait() {
            Ok(Some(status)) => {
                break Err(format!(
                    "Native Node stopped on 127.0.0.1:{port} ({status}). Check the Node log."
                ));
            }
            Err(_) => break Err("Cannot check the native Node process".into()),
            Ok(None) => {}
        }
        if let Ok(key) = app_key(config) {
            break Ok(key);
        }
        if Instant::now() >= deadline {
            break Err("Native Node did not become ready within 20 seconds".into());
        }
        thread::sleep(Duration::from_millis(100));
    };
    match result {
        Ok(key) => {
            *slot = Some(Running::Child(child));
            Ok(key)
        }
        Err(error) => {
            stop_child(&mut child);
            Err(error)
        }
    }
}

fn app_key(config: &Config) -> Result<String, String> {
    let mut child = config
        .command()
        .arg("app-key")
        .arg("--dir")
        .arg(config.dir())
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::null())
        .spawn()
        .map_err(|_| "Cannot request the native app key")?;
    let stdout = child
        .stdout
        .take()
        .ok_or("Cannot read the native app key")?;
    let reader = thread::spawn(move || {
        let mut bytes = Vec::new();
        stdout
            .take(KEY_LIMIT + 1)
            .read_to_end(&mut bytes)
            .map(|_| bytes)
    });
    let deadline = Instant::now() + Duration::from_secs(2);
    let success = loop {
        match child.try_wait() {
            Ok(Some(status)) => break status.success(),
            Ok(None) if Instant::now() < deadline => thread::sleep(Duration::from_millis(20)),
            _ => {
                let _ = child.kill();
                let _ = child.wait();
                break false;
            }
        }
    };
    let bytes = reader
        .join()
        .map_err(|_| "Cannot read the native app key")?
        .map_err(|_| "Cannot read the native app key")?;
    if !success || bytes.len() as u64 > KEY_LIMIT {
        return Err("Native app key unavailable".into());
    }
    String::from_utf8(bytes).map_err(|_| "Invalid native app key".into())
}

fn stop_child(child: &mut Child) {
    // EOF detaches the Node and preserves running agent turns for reattachment.
    drop(child.stdin.take());
    let deadline = Instant::now() + Duration::from_secs(8);
    loop {
        match child.try_wait() {
            Ok(Some(_)) => return,
            Ok(None) if Instant::now() < deadline => thread::sleep(Duration::from_millis(25)),
            _ => {
                let _ = child.kill();
                let _ = child.wait();
                return;
            }
        }
    }
}

pub fn stop() -> Result<(), String> {
    let mut slot = NODE.lock().map_err(|_| "Node manager unavailable")?;
    if let Some(Running::Child(mut child)) = slot.take() {
        stop_child(&mut child);
    }
    Ok(())
}

#[cfg(target_os = "macos")]
pub fn drain_for_upgrade() -> Result<(), String> {
    use std::io::Write;
    let pid = {
        let mut slot = NODE.lock().map_err(|_| "Node manager unavailable")?;
        let Some(Running::Child(child)) = slot.as_mut() else {
            return Ok(());
        };
        let Some(input) = child.stdin.as_mut() else {
            return Ok(());
        };
        if input.write_all(b"drain\n").is_err() {
            return Ok(());
        }
        child.id()
    };
    // Release the process lock between probes so a manual quit can detach.
    let deadline = Instant::now() + Duration::from_secs(195);
    while Instant::now() < deadline {
        thread::sleep(Duration::from_millis(100));
        let mut slot = NODE.lock().map_err(|_| "Node manager unavailable")?;
        let Some(Running::Child(child)) = slot.as_mut() else {
            break;
        };
        if child.id() != pid || !matches!(child.try_wait(), Ok(None)) {
            break;
        }
    }
    Ok(())
}

pub fn status() -> Result<String, String> {
    let mut slot = NODE.lock().map_err(|_| "Node manager unavailable")?;
    let child = match slot.as_mut() {
        None => return Ok("stopped".into()),
        Some(Running::External(dir)) => {
            return Ok(if directory_owned(dir)? {
                "external"
            } else {
                "external-stopped"
            }
            .into());
        }
        Some(Running::Child(child)) => child,
    };
    match child
        .try_wait()
        .map_err(|_| "Cannot check the native Node process")?
    {
        None => Ok("running".into()),
        Some(status) => {
            *slot = None;
            Ok(format!(
                "Native Node stopped ({status}). Restart the app and choose Start saved Network."
            ))
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[cfg(target_os = "macos")]
    #[test]
    fn quit_detaches_during_upgrade_drain() {
        use std::io::BufRead;
        let mut child = Command::new("/bin/sh")
            .args(["-c", r#"read request; echo "$request"; cat"#])
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .spawn()
            .unwrap();
        let mut output = std::io::BufReader::new(child.stdout.take().unwrap());
        *NODE.lock().unwrap() = Some(Running::Child(child));
        let drain = thread::spawn(drain_for_upgrade);
        let mut request = String::new();
        output.read_line(&mut request).unwrap();
        assert_eq!(request, "drain\n");
        let before = Instant::now();
        stop().unwrap();
        drain.join().unwrap().unwrap();
        assert!(before.elapsed() < Duration::from_secs(5));
        let mut extra = String::new();
        output.read_to_string(&mut extra).unwrap();
        assert!(extra.is_empty());
    }

    #[test]
    fn attached_endpoint_must_be_local_and_unprivileged() {
        assert_eq!(
            attached_port(r#"{"url": "http://127.0.0.1:7878"}"#),
            Some(7878)
        );
        assert_eq!(
            attached_port(r#"{"url":"http://127.0.0.1:17777/"}"#),
            Some(17777)
        );
        assert_eq!(attached_port(r#"{"url":"http://127.0.0.1:443"}"#), None);
        assert_eq!(
            attached_port(r#"{"url":"http://example.invalid:17777"}"#),
            None
        );
    }

    #[test]
    fn desktop_storage_matches_the_runtime() {
        let home = Path::new("/synthetic");
        let manifest: serde_json::Value =
            serde_json::from_str(include_str!("../../../nsh.json")).unwrap();
        let runtime = manifest["dataDir"]
            .as_str()
            .unwrap()
            .replace("${homeDir}", "/synthetic");
        assert_eq!(data_directory(home), Path::new(&runtime));
        assert_eq!(
            data_directory(home),
            home.join("Library/Application Support/org.openvandra.vandra")
        );
    }

    #[test]
    fn desktop_directory_excludes_other_processes_until_exit() {
        const CHILD: &str = "TEST_DESKTOP_LOCK_CHILD";
        if let Some(marker) = std::env::var_os(CHILD) {
            assert!(claim_directory().unwrap());
            fs::write(marker, []).unwrap();
            thread::sleep(Duration::from_secs(15));
            return;
        }
        let home = std::env::temp_dir().join(format!("desktop-lock-{}", std::process::id()));
        fs::create_dir(&home).unwrap();
        let marker = home.join("ready");
        let mut child = Command::new(std::env::current_exe().unwrap())
            .args([
                "--exact",
                "node::tests::desktop_directory_excludes_other_processes_until_exit",
            ])
            .env(CHILD, &marker)
            .env("HOME", &home)
            .spawn()
            .unwrap();
        let deadline = Instant::now() + Duration::from_secs(8);
        while !marker.exists() && Instant::now() < deadline {
            if child.try_wait().unwrap().is_some() {
                break;
            }
            thread::sleep(Duration::from_millis(20));
        }
        let denied = try_directory(&home).unwrap().is_none();
        let independent = try_directory(&home.join("other")).unwrap().is_some();
        let _ = child.kill();
        child.wait().unwrap();
        let released = try_directory(&home).unwrap().is_some();
        let ready = marker.exists();
        fs::remove_dir_all(home).unwrap();
        assert!(ready && denied && independent && released);
    }

    #[test]
    fn listen_default_is_fixed_and_overrides_stay_isolated() {
        assert_eq!(listen_port(None).unwrap(), 7979);
        assert_eq!(listen_port(Some("127.0.0.1:17979")).unwrap(), 17979);
        for address in [
            "127.0.0.1:7878",
            "127.0.0.1:0",
            "0.0.0.0:7979",
            "localhost:7979",
            "127.0.0.1:65536",
        ] {
            assert!(listen_port(Some(address)).is_err());
        }
    }

    #[test]
    fn rejects_invalid_names() {
        for name in ["", "a\n", "a\u{85}", &"é".repeat(33)] {
            assert!(validate_name(name).is_err());
        }
        assert!(validate_name(&"é".repeat(32)).is_ok());
    }

    #[test]
    #[ignore = "requires the synthetic helper built by test-managed-node.sh"]
    fn isolated_node_restarts_and_reports_crashes() {
        let helper =
            PathBuf::from(std::env::var_os("VANDRA_NSH_TEST_HELPER").expect("test helper"));
        let home = PathBuf::from("/tmp").join(format!("vandra-native-test-{}", std::process::id()));
        assert!(!home.exists());
        fs::create_dir(&home).unwrap();
        struct Cleanup(PathBuf);
        impl Drop for Cleanup {
            fn drop(&mut self) {
                let _ = stop();
                let _ = fs::remove_dir_all(&self.0);
            }
        }
        let _cleanup = Cleanup(home.clone());
        let address = std::env::var("VANDRA_NATIVE_LISTEN").expect("test listen override");
        let port = listen_port(Some(&address)).unwrap();
        let config = Config {
            home: home.clone(),
            helper,
            synthetic: true,
            desktop_dir: None,
            port,
        };
        let first = start(&config, "Synthetic Network").unwrap();
        assert!(config.exists().unwrap());
        assert_eq!(status().unwrap(), "running");
        assert!(start(&config, "Other").is_err());
        stop().unwrap();
        let second = start(&config, "").unwrap();
        // The Node can republish its roster on restart. Compare the stable
        // fields without ever including key material in a failure message.
        let first: serde_json::Value = serde_json::from_str(&first).unwrap();
        let second: serde_json::Value = serde_json::from_str(&second).unwrap();
        for field in ["pkcs8", "public", "network", "node", "url"] {
            let value = first[field].as_str().expect("missing app-key field");
            assert!(!value.is_empty(), "empty {field}");
            assert!(second[field].as_str() == Some(value), "changed {field}");
        }
        for answer in [&first, &second] {
            let records = answer["records"].as_array().expect("missing roster");
            assert!(!records.is_empty());
            for record in records {
                assert!(record.as_str().is_some_and(|s| !s.is_empty()));
            }
        }
        if let Some(Running::Child(child)) = NODE.lock().unwrap().as_mut() {
            child.kill().unwrap();
        }
        thread::sleep(Duration::from_millis(100));
        assert!(status().unwrap().contains("stopped ("));
        stop().unwrap();
        let occupied = TcpListener::bind(("127.0.0.1", port)).unwrap();
        let error = start(&config, "").unwrap_err();
        assert!(error.contains(&format!("Port {port} is already in use")));
        assert_eq!(status().unwrap(), "stopped");
        drop(occupied);
        assert!(!home.join("Library/Application Support/vandra").exists());
        fs::remove_dir_all(home).unwrap();
    }
}
