use std::fs::{self, DirBuilder, File, OpenOptions};
use std::io::{Read, Write};
use std::os::unix::fs::{DirBuilderExt, OpenOptionsExt, PermissionsExt};
use std::path::{Path, PathBuf};

use super::store::MAX_BYTES as LIMIT;
fn failure(_: std::io::Error) -> String {
    "Private identity file operation failed".into()
}
#[cfg(not(target_os = "android"))]
fn directory() -> Result<PathBuf, String> {
    let home = std::env::var_os("HOME").ok_or("App home is unavailable")?;
    #[cfg(target_os = "ios")]
    let data = PathBuf::from(home).join("Library/Application Support/org.openvandra.preview");
    #[cfg(not(target_os = "ios"))]
    let data = crate::node::data_directory(Path::new(&home));
    Ok(data.join("identity"))
}
// The Context names this user's or profile's own directory, and the one
// that no backup or device transfer copies: a restored key would be a
// second device with the same identity.
#[cfg(target_os = "android")]
fn directory() -> Result<PathBuf, String> {
    use nsh::jni::objects::{JObject, JString};
    // SAFETY: NSH sets the application Context, a global reference it never
    // deletes, before a module's code runs.
    let context = unsafe { JObject::from_raw(ndk_context::android_context().context().cast()) };
    let root: String = nsh::with_env(|env| {
        let directory = env
            .call_method(&context, "getNoBackupFilesDir", "()Ljava/io/File;", &[])?
            .l()?;
        let path: JString = env
            .call_method(&directory, "getAbsolutePath", "()Ljava/lang/String;", &[])?
            .l()?
            .into();
        Ok(env.get_string(&path)?.into())
    })
    .map_err(|_| "App storage is unavailable")?;
    Ok(PathBuf::from(root).join("identity"))
}
fn path(root: &Path, account: &str) -> Result<PathBuf, String> {
    super::store::validate(account)?;
    Ok(root.join(format!("{account}.json")))
}
fn read_at(root: &Path, account: &str) -> Result<Option<String>, String> {
    let path = path(root, account)?;
    let file = match OpenOptions::new()
        .read(true)
        .custom_flags(libc::O_NOFOLLOW)
        .open(path)
    {
        Ok(file) => file,
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(None),
        Err(e) => return Err(failure(e)),
    };
    let meta = file.metadata().map_err(failure)?;
    if !meta.is_file() || meta.permissions().mode() & 0o777 != 0o600 || meta.len() > LIMIT as u64 {
        return Err("Unsafe private identity file".into());
    }
    let mut value = String::new();
    file.take((LIMIT + 1) as u64)
        .read_to_string(&mut value)
        .map_err(failure)?;
    if value.len() > LIMIT {
        return Err("Identity record exceeds limit".into());
    }
    Ok(Some(value))
}
fn write_at(root: &Path, account: &str, value: &str) -> Result<(), String> {
    let target = path(root, account)?;
    if value.is_empty() || value.len() > LIMIT {
        return Err("Identity record exceeds limit".into());
    }
    // Created owner-only, never briefly wider.
    DirBuilder::new()
        .recursive(true)
        .mode(0o700)
        .create(root)
        .map_err(failure)?;
    if fs::symlink_metadata(root)
        .map_err(failure)?
        .file_type()
        .is_symlink()
    {
        return Err("Unsafe identity directory".into());
    }
    fs::set_permissions(root, fs::Permissions::from_mode(0o700)).map_err(failure)?;
    let temp = root.join(format!(".{account}.pending"));
    // A write interrupted before its rename leaves this behind; it is ours alone.
    match fs::remove_file(&temp) {
        Ok(()) => {}
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => {}
        Err(e) => return Err(failure(e)),
    }
    let mut file = OpenOptions::new()
        .write(true)
        .create_new(true)
        .mode(0o600)
        .open(&temp)
        .map_err(failure)?;
    let result = (|| {
        #[cfg(target_os = "ios")]
        {
            use std::os::fd::AsRawFd;
            // Complete until first authentication; the simulator may not implement file protection.
            if unsafe { libc::fcntl(file.as_raw_fd(), 64, 3) } == -1 {
                let error = std::io::Error::last_os_error();
                #[cfg(target_abi = "sim")]
                if !matches!(
                    error.raw_os_error(),
                    Some(libc::ENOTSUP) | Some(libc::EINVAL)
                ) {
                    return Err(failure(error));
                }
                #[cfg(not(target_abi = "sim"))]
                return Err(failure(error));
            }
        }
        file.write_all(value.as_bytes()).map_err(failure)?;
        file.sync_all().map_err(failure)?;
        fs::rename(&temp, target).map_err(failure)?;
        // The rename itself survives a crash once the directory is synced.
        File::open(root)
            .and_then(|dir| dir.sync_all())
            .map_err(failure)
    })();
    if result.is_err() {
        let _ = fs::remove_file(temp);
    }
    result
}
/// The app's own directory, or the one a test keeps its records in: only a
/// test's account may name one, by a plain name beneath the system's temporary
/// directory, and never through a link that is there already.
fn root(account: &str, directory_of_test: Option<&str>) -> Result<PathBuf, String> {
    let Some(name) = directory_of_test else {
        return directory();
    };
    if !account.starts_with("test-")
        || name.is_empty()
        || name.len() > 64
        || !name.bytes().all(|b| b.is_ascii_alphanumeric() || b == b'-')
    {
        return Err("Invalid test identity directory".into());
    }
    let root = std::env::temp_dir().join(name);
    match fs::symlink_metadata(&root) {
        Ok(meta) if !meta.is_dir() => Err("Unsafe identity directory".into()),
        Ok(_) => Ok(root),
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => Ok(root),
        Err(e) => Err(failure(e)),
    }
}
pub struct WriteLock(File);

impl Drop for WriteLock {
    fn drop(&mut self) {
        // A concurrently spawning process can briefly hold a duplicate
        // descriptor. End the transaction here, even before that copy closes.
        let _ = self.0.unlock();
    }
}

/// Writers lock the stable private directory across record replacement.
pub fn guard(
    account: &str,
    directory: Option<&str>,
    expected: Option<&str>,
    read: impl FnOnce() -> Result<Option<String>, String>,
) -> Result<WriteLock, String> {
    super::store::validate(account)?;
    let root = root(account, directory)?;
    DirBuilder::new()
        .recursive(true)
        .mode(0o700)
        .create(&root)
        .map_err(failure)?;
    let lock = OpenOptions::new()
        .read(true)
        .custom_flags(libc::O_DIRECTORY | libc::O_NOFOLLOW)
        .open(root)
        .map_err(failure)?;
    lock.try_lock().map_err(|_| "Identity store is busy")?;
    let lock = WriteLock(lock);
    if let Some(expected) = expected {
        let current = read()?;
        let previous = if expected.is_empty() {
            None
        } else {
            Some(expected)
        };
        if current.as_deref() != previous {
            return Err("The saved identity changed. Reopen the Network and try again.".into());
        }
    }
    Ok(lock)
}
pub fn read(account: &str, directory: Option<String>) -> Result<Option<String>, String> {
    read_at(&root(account, directory.as_deref())?, account)
}
pub fn write(account: &str, value: &str, directory: Option<String>) -> Result<(), String> {
    write_at(&root(account, directory.as_deref())?, account, value)
}
pub fn remove(account: &str, directory: Option<String>) -> Result<(), String> {
    let root = root(account, directory.as_deref())?;
    match fs::remove_file(path(&root, account)?) {
        Ok(()) => {}
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => {}
        Err(e) => return Err(failure(e)),
    }
    if directory.is_some() {
        // Goes with its last record; while it holds another it stays.
        let _ = fs::remove_dir(root);
    }
    Ok(())
}
#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn private_atomic_identity_rejects_unsafe_files_and_limits() {
        let root = std::env::temp_dir().join(format!(
            "native-identity-{}-{}",
            std::process::id(),
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .unwrap()
                .as_nanos()
        ));
        assert!(read_at(&root, "../primary").is_err());
        write_at(&root, "test-file", "synthetic").unwrap();
        assert_eq!(
            read_at(&root, "test-file").unwrap().as_deref(),
            Some("synthetic")
        );
        assert!(write_at(&root, "test-file", &"x".repeat(LIMIT + 1)).is_err());
        write_at(&root, "test-file", "replacement").unwrap();
        let file = path(&root, "test-file").unwrap();
        fs::set_permissions(&file, fs::Permissions::from_mode(0o644)).unwrap();
        assert!(read_at(&root, "test-file").is_err());
        fs::remove_file(&file).unwrap();
        std::os::unix::fs::symlink("missing", &file).unwrap();
        assert!(read_at(&root, "test-file").is_err());
        fs::remove_dir_all(root).unwrap();
    }
    fn scratch(name: &str) -> PathBuf {
        std::env::temp_dir().join(format!(
            "native-identity-{name}-{}-{}",
            std::process::id(),
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .unwrap()
                .as_nanos()
        ))
    }
    #[test]
    fn competing_writers_cannot_check_the_same_record_under_one_lock() {
        let name = format!("identity-lock-{}", std::process::id());
        let take = || guard("test-lock", Some(&name), Some(""), || Ok(None));
        let first = take().unwrap();
        let inherited = first.0.try_clone().unwrap();
        assert!(take().is_err());
        drop(first);
        drop(take().unwrap());
        drop(inherited);
        fs::remove_dir(std::env::temp_dir().join(name)).unwrap();
    }

    #[test]
    fn only_a_test_account_names_a_directory_and_only_beneath_the_temporary_one() {
        let name = format!("vandra-identity-test-{}", std::process::id());
        let in_test = |account: &str, name: &str| {
            let name = Some(name.to_string());
            (
                write(account, "synthetic", name.clone()).is_ok(),
                read(account, name.clone()).is_ok(),
                remove(account, name).is_ok(),
            )
        };
        assert_eq!(in_test("test-one", &name), (true, true, true));
        assert!(!std::env::temp_dir().join(&name).exists());
        let network = format!("network-{}", "0".repeat(32));
        for account in ["primary", "anonymous", network.as_str()] {
            assert_eq!(in_test(account, &name), (false, false, false));
        }
        for bad in ["", ".", "..", "../up", "a/b", "/tmp", "a.b", "a\0b"] {
            assert_eq!(in_test("test-one", bad), (false, false, false), "{bad:?}");
        }
        assert_eq!(in_test("test-one", &"a".repeat(65)), (false, false, false));

        // A link to a directory with a record in it: neither read, written nor removed.
        let real = scratch("linked");
        write_at(&real, "test-one", "kept").unwrap();
        let link = std::env::temp_dir().join(&name);
        std::os::unix::fs::symlink(&real, &link).unwrap();
        let through = in_test("test-one", &name);
        fs::remove_file(&link).unwrap();
        assert_eq!(through, (false, false, false));
        assert_eq!(read_at(&real, "test-one").unwrap().as_deref(), Some("kept"));
        fs::remove_dir_all(real).unwrap();
    }
    #[test]
    fn identity_directory_is_owner_only_and_survives_an_interrupted_write() {
        let root = scratch("modes");
        fs::create_dir_all(&root).unwrap();
        fs::write(root.join(".test-file.pending"), "partial").unwrap();
        write_at(&root, "test-file", "synthetic").unwrap();
        assert_eq!(
            fs::metadata(&root).unwrap().permissions().mode() & 0o777,
            0o700
        );
        let file = path(&root, "test-file").unwrap();
        assert_eq!(
            fs::metadata(&file).unwrap().permissions().mode() & 0o777,
            0o600
        );
        assert!(!root.join(".test-file.pending").exists());
        fs::remove_dir_all(root).unwrap();
    }
}
