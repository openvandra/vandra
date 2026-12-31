#[cfg(target_os = "macos")]
const SERVICE: &str = "org.openvandra.vandra.identity";
#[cfg(not(target_os = "macos"))]
const SERVICE: &str = "org.openvandra.preview.identity";
// Keywire: 3 MiB roster, hex-encoded, plus bounded JSON and identity fields.
pub(crate) const MAX_BYTES: usize = 6 * 1024 * 1024 + 64 * 1024;

pub(crate) fn validate(account: &str) -> Result<(), String> {
    if account == "primary"
        || account == "anonymous"
        || (account.starts_with("network-")
            && account.len() == 40
            && account[8..]
                .bytes()
                .all(|b| b.is_ascii_digit() || (b'a'..=b'f').contains(&b)))
        || (account.starts_with("test-")
            && account.len() <= 64
            && account.len() > 5
            && account
                .bytes()
                .all(|b| b.is_ascii_alphanumeric() || b == b'-'))
    {
        Ok(())
    } else {
        Err("Invalid native identity account".into())
    }
}

#[cfg(any(target_os = "macos", target_os = "ios"))]
mod apple {
    use super::{MAX_BYTES, SERVICE, validate};
    use security_framework::passwords::{
        PasswordOptions, delete_generic_password_options, generic_password,
        set_generic_password_options,
    };

    fn options(account: &str) -> PasswordOptions {
        let mut options = PasswordOptions::new_generic_password(SERVICE, account);
        options.set_access_synchronized(Some(false));
        options
    }

    fn failure(error: security_framework::base::Error) -> String {
        format!("Keychain operation failed ({})", error.code())
    }

    pub fn read(account: &str) -> Result<Option<String>, String> {
        validate(account)?;
        match generic_password(options(account)) {
            Ok(bytes) if bytes.len() <= MAX_BYTES => String::from_utf8(bytes)
                .map(Some)
                .map_err(|_| "Invalid Keychain record".into()),
            Ok(_) => Err("Keychain record exceeds limit".into()),
            Err(error) if error.code() == -25300 => Ok(None),
            Err(error) => Err(failure(error)),
        }
    }

    pub fn write(account: &str, value: &str) -> Result<(), String> {
        validate(account)?;
        if value.is_empty() || value.len() > MAX_BYTES {
            return Err("Identity record exceeds limit".into());
        }
        set_generic_password_options(value.as_bytes(), options(account)).map_err(failure)
    }

    pub fn remove(account: &str) -> Result<(), String> {
        validate(account)?;
        match delete_generic_password_options(options(account)) {
            Ok(()) => Ok(()),
            Err(error) if error.code() == -25300 => Ok(()),
            Err(error) => Err(failure(error)),
        }
    }
}

#[cfg(any(target_os = "macos", target_os = "ios"))]
pub use apple::{read, remove, write};

#[cfg(not(any(target_os = "macos", target_os = "ios")))]
pub fn read(account: &str) -> Result<Option<String>, String> {
    validate(account)?;
    Err("Keychain requires macOS or iOS".into())
}
#[cfg(not(any(target_os = "macos", target_os = "ios")))]
pub fn write(account: &str, _value: &str) -> Result<(), String> {
    validate(account)?;
    Err("Keychain requires macOS or iOS".into())
}
#[cfg(not(any(target_os = "macos", target_os = "ios")))]
pub fn remove(account: &str) -> Result<(), String> {
    validate(account)?;
    Err("Keychain requires macOS or iOS".into())
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn rejects_accounts_outside_the_native_namespace() {
        assert!(validate("anonymous").is_ok());
        assert!(validate("anonymous-other").is_err());
        assert!(validate(&format!("network-{}", "a".repeat(32))).is_ok());
        assert!(validate(&format!("network-{}", "A".repeat(32))).is_err());
        for account in [
            "",
            "test-",
            "other-app",
            "test-../primary",
            "network-",
            "network-../primary",
        ] {
            assert!(validate(account).is_err());
        }
    }

    #[test]
    #[cfg(any(target_os = "macos", target_os = "ios"))]
    #[ignore = "uses the login keychain, which may ask the user; run with --ignored on purpose"]
    fn round_trip_and_delete_throwaway_item() {
        let account = format!(
            "test-{}-{}",
            std::process::id(),
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .unwrap()
                .as_nanos()
        );
        struct Cleanup(String);
        impl Drop for Cleanup {
            fn drop(&mut self) {
                let _ = remove(&self.0);
            }
        }
        let _cleanup = Cleanup(account.clone());
        assert_eq!(read(&account).unwrap(), None);
        write(&account, "synthetic first").unwrap();
        assert_eq!(read(&account).unwrap().as_deref(), Some("synthetic first"));
        assert!(write(&account, &"x".repeat(MAX_BYTES + 1)).is_err());
        assert_eq!(read(&account).unwrap().as_deref(), Some("synthetic first"));
        write(&account, "synthetic second").unwrap();
        assert_eq!(read(&account).unwrap().as_deref(), Some("synthetic second"));
        remove(&account).unwrap();
        assert_eq!(read(&account).unwrap(), None);
        remove(&account).unwrap();
    }
}
