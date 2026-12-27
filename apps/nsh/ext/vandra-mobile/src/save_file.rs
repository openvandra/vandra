use base64::{Engine, engine::general_purpose::STANDARD};
use std::{ffi::CString, sync::Mutex};

const LIMIT: usize = 8 * 1024 * 1024;
static SAVING: Mutex<()> = Mutex::new(());

fn decode(name: &str, encoded: &str) -> Result<Vec<u8>, String> {
    if name.is_empty()
        || name.len() > 255
        || matches!(name, "." | "..")
        || name
            .chars()
            .any(|c| c.is_control() || matches!(c, '/' | '\\'))
    {
        return Err("Invalid download name.".into());
    }
    if encoded.len() > LIMIT.div_ceil(3) * 4 {
        return Err("Downloads are limited to 8 MiB.".into());
    }
    let bytes = STANDARD
        .decode(encoded)
        .map_err(|_| "Invalid download encoding.")?;
    if bytes.len() > LIMIT {
        return Err("Downloads are limited to 8 MiB.".into());
    }
    Ok(bytes)
}

unsafe extern "C" {
    fn vandra_save_file(name: *const std::ffi::c_char, bytes: *const u8, length: usize) -> i32;
}
pub fn save(name: String, encoded: String) -> Result<bool, String> {
    let _saving = SAVING
        .try_lock()
        .map_err(|_| "Finish saving the current file first.")?;
    let bytes = decode(&name, &encoded)?;
    let name = CString::new(name).map_err(|_| "Invalid download name.")?;
    // Swift copies the name and bytes before presenting its user-owned destination picker.
    match unsafe { vandra_save_file(name.as_ptr(), bytes.as_ptr(), bytes.len()) } {
        0 => Ok(false),
        1 => Ok(true),
        2 => Err("The save dialog timed out.".into()),
        _ => Err("The selected file could not be saved.".into()),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn accepts_bounded_bytes_and_rejects_paths_and_oversize_before_dialog() {
        assert_eq!(decode("synthetic.txt", "YWJj").unwrap(), b"abc");
        for name in ["../file", "a/b", "a\\b", "..", "a\0b", ""] {
            assert!(decode(name, "").is_err());
        }
        assert!(decode("file", "!").is_err());
        assert!(decode("file", &"A".repeat(LIMIT.div_ceil(3) * 4 + 1)).is_err());
        assert!(decode(&"x".repeat(256), "").is_err());
    }
}
