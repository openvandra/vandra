use std::{
    collections::VecDeque,
    ffi::{CStr, CString, c_char},
    sync::{Condvar, Mutex},
    time::Duration,
};

/// What the bar has said and the app has not read: its side and its foot, and
/// taps. The oldest go first; a finger is far slower than the reader.
const LIMIT: usize = 32;
static HEARD: Mutex<VecDeque<String>> = Mutex::new(VecDeque::new());
static MORE: Condvar = Condvar::new();

unsafe extern "C" {
    fn vandra_shell_bar_start(heard: extern "C" fn(*const c_char)) -> bool;
    fn vandra_shell_bar_show(state: *const c_char) -> bool;
}

extern "C" fn heard(text: *const c_char) {
    if text.is_null() {
        return;
    }
    // Swift keeps it alive for this call.
    let text = unsafe { CStr::from_ptr(text) }
        .to_string_lossy()
        .into_owned();
    let mut waiting = HEARD.lock().unwrap();
    if waiting.len() == LIMIT {
        waiting.pop_front();
    }
    waiting.push_back(text);
    MORE.notify_one();
}

pub fn start() -> bool {
    HEARD.lock().unwrap().clear();
    unsafe { vandra_shell_bar_start(heard) }
}

pub fn show(state: String) -> Result<(), String> {
    if state.len() > 8 * 1024 {
        return Err("The bar's state is too long.".into());
    }
    let state = CString::new(state).map_err(|_| "The bar's state is not text.".to_string())?;
    if unsafe { vandra_shell_bar_show(state.as_ptr()) } {
        Ok(())
    } else {
        Err("The bar cannot read its state.".into())
    }
}

pub fn next() -> Option<String> {
    let waiting = HEARD.lock().unwrap();
    let (mut waiting, _) = MORE
        .wait_timeout_while(waiting, Duration::from_secs(20), |w| w.is_empty())
        .unwrap();
    waiting.pop_front()
}
