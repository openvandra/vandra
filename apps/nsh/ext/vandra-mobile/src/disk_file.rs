use std::{
    fs::{File, Metadata},
    io::{Read, Seek, SeekFrom},
    time::UNIX_EPOCH,
};

/// The most one read gives, so that what is held never grows with the file.
pub const PIECE: u32 = 1024 * 1024;

/// A file's size and when it was last changed, in milliseconds.
fn facts(info: &Metadata) -> Vec<f64> {
    let modified = info
        .modified()
        .ok()
        .and_then(|at| at.duration_since(UNIX_EPOCH).ok())
        .map_or(0.0, |at| at.as_millis() as f64);
    vec![info.len() as f64, modified]
}

/// Only regular files are read: a folder is `folder`, and a link, a pipe or a
/// device is `special`.
pub fn stat(path: &str) -> Result<Vec<f64>, String> {
    let info = std::fs::symlink_metadata(path).map_err(|_| "unreadable")?;
    if info.is_dir() {
        return Err("folder".into());
    }
    if !info.is_file() {
        return Err("special".into());
    }
    // Asks now, not once the message goes, whether it may be read.
    File::open(path).map_err(|_| "unreadable")?;
    Ok(facts(&info))
}

/// Up to [`PIECE`] bytes at `offset` of the file `facts` were of; `changed` if
/// it is no longer that file.
pub fn read(path: &str, offset: f64, length: u32, was: &[f64]) -> Result<Vec<u8>, String> {
    if offset < 0.0 || offset.fract() != 0.0 || length == 0 || length > PIECE {
        return Err("range".into());
    }
    let info = std::fs::symlink_metadata(path).map_err(|_| "unreadable")?;
    if !info.is_file() || facts(&info) != was {
        return Err("changed".into());
    }
    let mut file = File::open(path).map_err(|_| "unreadable")?;
    file.seek(SeekFrom::Start(offset as u64))
        .map_err(|_| "unreadable")?;
    let mut bytes = Vec::with_capacity(length as usize);
    file.take(length.into())
        .read_to_end(&mut bytes)
        .map_err(|_| "unreadable")?;
    let left = was.first().copied().unwrap_or(0.0) - offset;
    if (bytes.len() as f64) < left.min(length.into()) {
        return Err("changed".into());
    }
    Ok(bytes)
}

#[cfg(target_os = "macos")]
pub fn choose() -> Result<Vec<String>, String> {
    use std::sync::Mutex;
    static CHOOSING: Mutex<()> = Mutex::new(());
    unsafe extern "C" {
        fn vandra_open_files(length: *mut usize) -> *mut u8;
    }
    let _choosing = CHOOSING
        .try_lock()
        .map_err(|_| "Finish choosing files first.")?;
    let mut length = 0;
    // Swift gives the paths, each ended by a zero byte, in memory of malloc.
    let bytes = unsafe { vandra_open_files(&mut length) };
    if bytes.is_null() {
        return Ok(Vec::new());
    }
    let paths = unsafe { std::slice::from_raw_parts(bytes, length) }
        .split(|byte| *byte == 0)
        .filter(|path| !path.is_empty())
        .map(|path| String::from_utf8_lossy(path).into_owned())
        .collect();
    unsafe { libc::free(bytes.cast()) };
    Ok(paths)
}

#[cfg(target_os = "macos")]
pub fn preview(path: &str, was: &[f64]) -> Result<String, String> {
    use std::ffi::{CStr, CString, c_char};
    unsafe extern "C" {
        fn vandra_file_preview(path: *const c_char) -> *mut c_char;
    }
    if stat(path)? != was {
        return Err("changed".into());
    }
    let name = CString::new(path).map_err(|_| "unreadable")?;
    // The Swift function returns a copy allocated by strdup, or null.
    let data = unsafe { vandra_file_preview(name.as_ptr()) };
    if data.is_null() {
        return Err("unreadable".into());
    }
    let uri = unsafe { CStr::from_ptr(data) }
        .to_string_lossy()
        .into_owned();
    unsafe { libc::free(data.cast()) };
    if stat(path)? != was {
        return Err("changed".into());
    }
    Ok(uri)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn reads_pieces_of_the_same_regular_file_only() {
        let dir = std::env::temp_dir().join(format!("vandra-disk-file-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let path = dir.join("synthetic.bin");
        let name = path.to_str().unwrap();
        std::fs::write(&path, b"abcdef").unwrap();
        let was = stat(name).unwrap();
        assert_eq!(was[0], 6.0);
        assert_eq!(read(name, 2.0, 3, &was).unwrap(), b"cde");
        assert_eq!(read(name, 4.0, PIECE, &was).unwrap(), b"ef");
        assert!(read(name, 0.0, PIECE + 1, &was).is_err());
        std::fs::write(&path, b"abcdefg").unwrap();
        assert_eq!(read(name, 0.0, 3, &was).unwrap_err(), "changed");
        assert_eq!(stat(dir.to_str().unwrap()).unwrap_err(), "folder");
        let link = dir.join("link");
        std::os::unix::fs::symlink(&path, &link).unwrap();
        assert_eq!(stat(link.to_str().unwrap()).unwrap_err(), "special");
        std::fs::remove_dir_all(&dir).unwrap();
        assert_eq!(stat(name).unwrap_err(), "unreadable");
    }
}
