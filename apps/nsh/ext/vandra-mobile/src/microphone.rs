use std::{
    ffi::{CStr, c_char},
    sync::{
        Mutex,
        atomic::{AtomicU32, Ordering},
    },
};
static READING: Mutex<()> = Mutex::new(());
static NEXT: AtomicU32 = AtomicU32::new(1);
static REPLY: Mutex<Option<Result<Option<String>, String>>> = Mutex::new(None);
unsafe extern "C" {
    fn vandra_audio_start(id: u32) -> i32;
    fn vandra_audio_next(id: u32, reply: extern "C" fn(*const c_char, i32));
    fn vandra_audio_stop(id: u32);
    fn vandra_audio_finish(id: u32);
}
fn failure(code: i32) -> String {
    match code {
        1 => "Microphone permission was denied.",
        2 => "No microphone is available.",
        3 => "Microphone permission timed out.",
        4 => "Microphone session is not available.",
        5 => "Audio capture exceeded its buffer limit.",
        _ => "Audio capture failed.",
    }
    .into()
}
pub fn start() -> Result<u32, String> {
    let id = NEXT.fetch_add(1, Ordering::Relaxed);
    let code = unsafe { vandra_audio_start(id) };
    if code == 0 {
        Ok(id)
    } else {
        Err(failure(code))
    }
}
extern "C" fn reply(text: *const c_char, code: i32) {
    let result = if code != 0 {
        Err(failure(code))
    } else if text.is_null() {
        Ok(None)
    } else {
        // Swift encodes at most 4096 mono samples and retains the pointer for this call.
        let value = unsafe { CStr::from_ptr(text) }
            .to_string_lossy()
            .into_owned();
        if value.len() > 10924 {
            Err("Audio frame exceeds the limit.".into())
        } else {
            Ok(Some(value))
        }
    };
    *REPLY.lock().unwrap() = Some(result);
}
pub fn next(id: u32) -> Result<Option<String>, String> {
    // The C callback completes synchronously; readers cannot overwrite one another.
    let _reading = READING.lock().unwrap();
    unsafe { vandra_audio_next(id, reply) };
    REPLY
        .lock()
        .unwrap()
        .take()
        .ok_or_else(|| "Audio capture did not return.".to_string())?
}
pub fn stop(id: u32) {
    unsafe {
        vandra_audio_stop(id);
    }
}

pub fn finish(id: u32) {
    unsafe {
        vandra_audio_finish(id);
    }
}
