use nsh_core::prelude::*;

#[cfg(not(any(target_os = "ios", target_os = "android")))]
mod environment;
mod file;
#[cfg(not(any(target_os = "ios", target_os = "android")))]
mod node;
mod store;
#[cfg(target_os = "macos")]
mod upgrade;

/// A bounded identity record in this native client's dedicated Keychain service.
#[module]
pub struct IdentityKeychain;

#[module]
impl IdentityKeychain {
    /// Loads an identity, or null when that exact account has no item.
    pub async fn read(account: String) -> Result<Option<String>, String> {
        blocking(move || store::read(&account))
            .await
            .map_err(|_| "Keychain task failed".to_string())?
    }

    /// Atomically creates or replaces the account's bounded identity record.
    pub async fn write(
        account: String,
        value: String,
        expected: Option<String>,
    ) -> Result<(), String> {
        blocking(move || {
            let read = || store::read(&account);
            let _lock = file::guard(&account, None, expected.as_deref(), read)?;
            store::write(&account, &value)
        })
        .await
        .map_err(|_| "Keychain task failed".to_string())?
    }

    /// Deletes only the exact account; already absent is successful.
    pub async fn remove(account: String, expected: Option<String>) -> Result<(), String> {
        blocking(move || {
            let read = || store::read(&account);
            let _lock = file::guard(&account, None, expected.as_deref(), read)?;
            store::remove(&account)
        })
        .await
        .map_err(|_| "Keychain task failed".to_string())?
    }
}

/// Private, permission-restricted file storage independent of Keychain.
#[module]
pub struct IdentityFile;
#[module]
impl IdentityFile {
    /// Reads the explicit development backend override, without exposing identity data.
    pub async fn backend() -> Result<String, String> {
        Ok(std::env::var("VANDRA_NATIVE_IDENTITY_STORE").unwrap_or_default())
    }
    /// Reads a bounded record from this app’s private directory; `directory` names
    /// a test's own, so that none writes among a person's identities: any other
    /// account with one is refused.
    pub async fn read(
        account: String,
        directory: Option<String>,
    ) -> Result<Option<String>, String> {
        blocking(move || file::read(&account, directory))
            .await
            .map_err(|_| "Identity task failed".to_string())?
    }
    /// Atomically replaces a record with owner-only permissions.
    pub async fn write(
        account: String,
        value: String,
        directory: Option<String>,
        expected: Option<String>,
    ) -> Result<(), String> {
        blocking(move || {
            let read = || file::read(&account, directory.clone());
            let dir = directory.as_deref();
            let _lock = file::guard(&account, dir, expected.as_deref(), read)?;
            file::write(&account, &value, directory)
        })
        .await
        .map_err(|_| "Identity task failed".to_string())?
    }
    /// Deletes only the named native identity record.
    pub async fn remove(
        account: String,
        directory: Option<String>,
        expected: Option<String>,
    ) -> Result<(), String> {
        blocking(move || {
            let read = || file::read(&account, directory.clone());
            let dir = directory.as_deref();
            let _lock = file::guard(&account, dir, expected.as_deref(), read)?;
            file::remove(&account, directory)
        })
        .await
        .map_err(|_| "Identity task failed".to_string())?
    }
}

/// The app-owned Node uses only this app's dedicated directory and helper.
#[module]
pub struct ManagedNode;

#[cfg(not(any(target_os = "ios", target_os = "android")))]
#[module]
impl ManagedNode {
    /// Claims this desktop data directory for the lifetime of the application.
    pub async fn claim() -> Result<bool, String> {
        blocking(node::claim_directory)
            .await
            .map_err(|_| "Directory task failed".to_string())?
    }

    /// Only the packaged desktop app resumes the original local Node automatically.
    pub async fn resume_local() -> Result<bool, String> {
        blocking(|| node::Config::installed().map(|config| config.desktop_dir.is_some()))
            .await
            .map_err(|_| "Node task failed".to_string())?
    }

    /// Checks for a stable, signed replacement of the installed app.
    pub async fn upgrade_ready() -> Result<bool, String> {
        #[cfg(target_os = "macos")]
        return blocking(upgrade::ready)
            .await
            .map_err(|_| "Update check failed".to_string());
        #[cfg(not(target_os = "macos"))]
        Ok(false)
    }

    /// Waits for the tethered Node to finish serving other Networks.
    pub async fn drain_for_upgrade() -> Result<(), String> {
        #[cfg(target_os = "macos")]
        return blocking(node::drain_for_upgrade)
            .await
            .map_err(|_| "Drain task failed".to_string())?;
        #[cfg(not(target_os = "macos"))]
        Ok(())
    }

    /// Rechecks the replacement and schedules launch after exit.
    pub async fn relaunch_after_drain() -> Result<bool, String> {
        #[cfg(target_os = "macos")]
        return blocking(upgrade::schedule_relaunch)
            .await
            .map_err(|_| "Relaunch task failed".to_string())?;
        #[cfg(not(target_os = "macos"))]
        Ok(false)
    }

    /// Whether this app has already created its own Node identity.
    pub async fn exists() -> Result<bool, String> {
        blocking(|| node::Config::installed()?.exists())
            .await
            .map_err(|_| "Node task failed".to_string())?
    }

    /// Starts the dedicated helper and returns its bounded app-key response.
    pub async fn start(name: String) -> Result<String, String> {
        blocking(move || node::start(&node::Config::installed()?, &name))
            .await
            .map_err(|_| "Node task failed".to_string())?
    }

    /// Requests tether shutdown and reaps the process before returning.
    pub async fn stop() -> Result<(), String> {
        blocking(node::stop)
            .await
            .map_err(|_| "Node task failed".to_string())?
    }

    /// Reports an exit without treating a disconnected transport as an outcome.
    pub async fn status() -> Result<String, String> {
        blocking(node::status)
            .await
            .map_err(|_| "Node task failed".to_string())?
    }
}

// The mobile binaries contain no process spawning or app-owned Node code.
#[cfg(any(target_os = "ios", target_os = "android"))]
#[module]
impl ManagedNode {
    /// Checks for a stable, signed replacement of the installed app.
    pub async fn upgrade_ready() -> Result<bool, String> {
        Ok(false)
    }
    /// Waits for the tethered Node to finish serving other Networks.
    pub async fn drain_for_upgrade() -> Result<(), String> {
        Ok(())
    }
    /// Rechecks the replacement and schedules launch after exit.
    pub async fn relaunch_after_drain() -> Result<bool, String> {
        Ok(false)
    }
    pub async fn resume_local() -> Result<bool, String> {
        Ok(false)
    }
    pub async fn claim() -> Result<bool, String> {
        Ok(true)
    }
    pub async fn exists() -> Result<bool, String> {
        Ok(false)
    }
    pub async fn start(_name: String) -> Result<String, String> {
        Err("Running a Node is not supported on phones".into())
    }
    pub async fn stop() -> Result<(), String> {
        Ok(())
    }
    pub async fn status() -> Result<String, String> {
        Ok("unsupported".into())
    }
}

#[native_module("vandra-keychain")]
fn native(registry: &mut Registry) {
    registry.module::<IdentityKeychain>();
    registry.module::<IdentityFile>();
    registry.module::<ManagedNode>();
}
