use std::{
    ffi::{CStr, c_char},
    sync::{Mutex, mpsc},
    time::Duration,
};
type Answer = Result<String, String>;
static PENDING: Mutex<Option<mpsc::SyncSender<Answer>>> = Mutex::new(None);
unsafe extern "C" {
    fn vandra_discovery_start(callback: extern "C" fn(*const c_char, i32));
    fn vandra_discovery_cancel();
}
extern "C" fn answer(text: *const c_char, code: i32) {
    let result = if code == 0 && !text.is_null() {
        // Swift bounds the JSON and retains its C string for this call.
        let value = unsafe { CStr::from_ptr(text) }
            .to_string_lossy()
            .into_owned();
        if value.len() <= 64 * 1024 {
            Ok(value)
        } else {
            Err("Nearby results exceed the limit.".into())
        }
    } else {
        Err("Nearby discovery is unavailable. Allow Local Network in Settings or paste a pairing link.".into())
    };
    if let Some(sender) = PENDING.lock().unwrap().take() {
        let _ = sender.try_send(result);
    }
}
pub fn scan() -> Answer {
    let (sender, receiver) = mpsc::sync_channel(1);
    {
        let mut pending = PENDING.lock().unwrap();
        if pending.is_some() {
            return Err("Nearby discovery is already running.".into());
        }
        *pending = Some(sender);
    }
    unsafe {
        vandra_discovery_start(answer);
    }
    receiver
        .recv_timeout(Duration::from_secs(10))
        .unwrap_or_else(|_| {
            cancel();
            Err("Nearby discovery timed out. Try again or paste a pairing link.".into())
        })
}
pub fn cancel() {
    unsafe {
        vandra_discovery_cancel();
    }
}
