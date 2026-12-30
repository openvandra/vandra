use std::{
    fs,
    os::unix::fs::MetadataExt,
    path::{Path, PathBuf},
    process::{Command, Stdio},
    sync::OnceLock,
    thread,
    time::Duration,
};

struct Bundle {
    path: PathBuf,
    files: (u64, u64),
    requirement: String,
}

static ORIGINAL: OnceLock<Bundle> = OnceLock::new();

fn identity(bundle: &Path) -> Option<(u64, u64)> {
    let inode = |name: &str| fs::metadata(bundle.join(name)).ok().map(|file| file.ino());
    Some((
        inode("Contents/MacOS/Vandra")?,
        inode("Contents/Helpers/vandra")?,
    ))
}

pub fn remember() {
    let Ok(exe) = std::env::current_exe() else {
        return;
    };
    let Some(path) = exe.ancestors().nth(3) else {
        return;
    };
    let Ok(signature) = Command::new("/usr/bin/codesign")
        .args(["--display", "--verbose=2"])
        .arg(path)
        .output()
    else {
        return;
    };
    if !signature.status.success() {
        return;
    }
    let description = String::from_utf8_lossy(&signature.stderr);
    let Some(team) = description
        .lines()
        .find_map(|line| line.strip_prefix("TeamIdentifier="))
    else {
        return;
    };
    if team.len() != 10
        || !team
            .bytes()
            .all(|b| b.is_ascii_uppercase() || b.is_ascii_digit())
    {
        return;
    }
    if let Some(files) = identity(path) {
        let _ = ORIGINAL.set(Bundle {
            path: path.to_owned(),
            files,
            requirement: format!(r#"=identifier org.openvandra.vandra and anchor apple generic and certificate leaf[subject.OU] = "{team}""#),
        });
    }
}

// The updater exchanges whole bundles. Require a stable, signed replacement
// before asking the tethered Node to finish work for other Networks.
fn replacement(settle: bool) -> Option<&'static Bundle> {
    let original = ORIGINAL.get()?;
    let path = &original.path;
    let files = identity(path)?;
    if original.files == files {
        return None;
    }
    if settle {
        thread::sleep(Duration::from_secs(3));
    }
    if identity(path) != Some(files) {
        return None;
    }
    let valid = Command::new("/usr/bin/codesign")
        .args([
            "--verify",
            "--strict",
            "--deep",
            "-R",
            &original.requirement,
        ])
        .arg(path)
        .status()
        .is_ok_and(|status| status.success());
    if !valid || identity(path) != Some(files) {
        return None;
    }
    Some(original)
}

pub fn ready() -> bool {
    replacement(true).is_some()
}

pub fn schedule_relaunch() -> Result<bool, String> {
    let Some(original) = replacement(false) else {
        return Ok(false);
    };
    let path = &original.path;
    let mut command = Command::new("/bin/sh");
    command
        .env_clear()
        .env("PATH", "/usr/bin:/bin")
        .args([
            "-c",
            r#"pid=$1; requirement=$2; bundle=$3; shift 3
        while kill -0 "$pid" 2>/dev/null; do sleep 0.2; done
        for i in 1 2 3 4 5 6 7 8 9 10; do
            /usr/bin/codesign --verify --strict --deep -R "$requirement" "$bundle" || exit 1
            /usr/bin/open -g "$@" && exit 0
            sleep 1
        done
        exit 1"#,
            "sh",
        ])
        .arg(std::process::id().to_string())
        .arg(&original.requirement)
        .arg(path);
    for key in [
        "VANDRA_DIR",
        "VANDRA_LISTEN",
        "VANDRA_LOGS",
        "VANDRA_AGENTS",
        "VANDRA_SCRATCH",
        "VANDRA_UPDATE_MANIFEST",
        "VANDRA_PAIRING_TRUSTED_HOSTS",
    ] {
        if let Ok(value) = std::env::var(key) {
            command.arg("--env").arg(format!("{key}={value}"));
        }
    }
    command
        .arg(path)
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .spawn()
        .map_err(|_| "Cannot schedule desktop relaunch")?;
    Ok(true)
}
