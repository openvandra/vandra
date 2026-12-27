#[cfg(unix)]
pub fn login_path() -> Option<String> {
    use std::{
        io::Read,
        os::fd::AsRawFd,
        process::{Command, Stdio},
        thread,
        time::{Duration, Instant},
    };
    let shell = std::env::var_os("SHELL").unwrap_or_else(|| "/bin/zsh".into());
    let mut child = Command::new(shell)
        .args(["-l", "-i", "-c", "printf '__vandra_path__%s' \"$PATH\""])
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::null())
        .spawn()
        .ok()?;
    let result = (|| {
        let mut output = child.stdout.take()?;
        let fd = output.as_raw_fd();
        // Nonblocking reads keep a shell startup script (or an inherited pipe in
        // one of its children) from holding the app's startup indefinitely.
        let flags = unsafe { libc::fcntl(fd, libc::F_GETFL) };
        if flags < 0 || unsafe { libc::fcntl(fd, libc::F_SETFL, flags | libc::O_NONBLOCK) } < 0 {
            return None;
        }
        let deadline = Instant::now() + Duration::from_secs(5);
        let mut bytes = Vec::new();
        let mut chunk = [0; 1024];
        loop {
            if Instant::now() >= deadline {
                return None;
            }
            match output.read(&mut chunk) {
                Ok(0) => break,
                Ok(count) => {
                    if bytes.len() + count > 16384 {
                        return None;
                    }
                    bytes.extend_from_slice(&chunk[..count]);
                }
                Err(error) if error.kind() == std::io::ErrorKind::WouldBlock => {
                    thread::sleep(Duration::from_millis(20));
                }
                Err(_) => return None,
            }
        }
        while child.try_wait().ok()?.is_none() {
            if Instant::now() >= deadline {
                return None;
            }
            thread::sleep(Duration::from_millis(20));
        }
        parse_path(&String::from_utf8(bytes).ok()?)
    })();
    let _ = child.kill();
    let _ = child.wait();
    result
}

#[cfg(not(unix))]
pub fn login_path() -> Option<String> {
    None
}

fn parse_path(text: &str) -> Option<String> {
    let (_, path) = text.rsplit_once("__vandra_path__")?;
    let path = path.trim();
    if path.is_empty() || path.len() > 8192 || path.chars().any(char::is_control) {
        return None;
    }
    Some(path.into())
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn shell_output_requires_a_bounded_path_after_the_marker() {
        assert_eq!(
            parse_path("startup noise\n__vandra_path__/synthetic/bin:/usr/bin\n"),
            Some("/synthetic/bin:/usr/bin".into())
        );
        for text in ["/bin", "__vandra_path__", "__vandra_path__/bin\nother"] {
            assert!(parse_path(text).is_none());
        }
        assert!(parse_path(&format!("__vandra_path__{}", "a".repeat(8193))).is_none());
    }
}
