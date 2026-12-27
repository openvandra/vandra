use std::{
    ffi::{CStr, c_char},
    sync::{Mutex, mpsc},
    time::Duration,
};

type Answer = Result<Option<String>, String>;
static PENDING: Mutex<Option<mpsc::SyncSender<Answer>>> = Mutex::new(None);
unsafe extern "C" {
    fn vandra_scan_start(callback: extern "C" fn(*const c_char, i32));
    fn vandra_scan_cancel();
}
extern "C" fn answer(text: *const c_char, code: i32) {
    let result = match code {
        0 if text.is_null() => Ok(None),
        0 => {
            // Swift bounds UTF-8 to 16 KiB and keeps it alive for this call.
            let text = unsafe { CStr::from_ptr(text) }
                .to_string_lossy()
                .into_owned();
            if text.len() > 16 * 1024 {
                Err("The QR code is too long.".into())
            } else {
                Ok(Some(text))
            }
        }
        1 => Err("QR scanning is unavailable on this device. Paste a pairing link instead.".into()),
        2 => Err(
            "Camera access was denied. Paste a pairing link or allow Camera in Settings.".into(),
        ),
        3 => Err("The QR code is too long. Paste a pairing link instead.".into()),
        _ => Err("QR scanning failed. Paste a pairing link instead.".into()),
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
            return Err("A QR scan is already open.".into());
        }
        *pending = Some(sender);
    }
    unsafe {
        vandra_scan_start(answer);
    }
    let result = receiver.recv_timeout(Duration::from_secs(120));
    if result.is_err() {
        cancel();
        return Err("QR scanning timed out. Try again or paste a pairing link.".into());
    }
    result.unwrap()
}
pub fn cancel() {
    unsafe {
        vandra_scan_cancel();
    }
}
