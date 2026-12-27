use base64::{Engine, engine::general_purpose::STANDARD};
use std::{
    collections::HashMap,
    net::{IpAddr, SocketAddr, TcpStream},
    sync::{
        Arc, Mutex, OnceLock,
        atomic::{AtomicBool, AtomicU32, Ordering},
        mpsc::{self, Receiver, SyncSender, TryRecvError},
    },
    time::{Duration, Instant},
};
use tungstenite::{Message, client::IntoClientRequest, protocol::WebSocketConfig};

const FRAME: usize = 1 << 20;
const QUEUE: usize = 8;
static ACTIVE: AtomicU32 = AtomicU32::new(0);
struct Permit;
impl Drop for Permit {
    fn drop(&mut self) {
        ACTIVE.fetch_sub(1, Ordering::Relaxed);
    }
}

struct Socket {
    _permit: Permit,
    send: SyncSender<Vec<u8>>,
    recv: Mutex<Receiver<Result<Option<String>, String>>>,
    closed: Arc<AtomicBool>,
}
static SOCKETS: OnceLock<Mutex<HashMap<u32, Arc<Socket>>>> = OnceLock::new();
static NEXT: AtomicU32 = AtomicU32::new(1);
fn sockets() -> &'static Mutex<HashMap<u32, Arc<Socket>>> {
    SOCKETS.get_or_init(Default::default)
}

fn address(url: &str, origin: &str) -> Result<SocketAddr, String> {
    let parsed = url::Url::parse(url).map_err(|_| "Invalid pairing URL")?;
    if url.len() > 2048
        || parsed.scheme() != "ws"
        || parsed.host_str() != Some("127.0.0.1")
        || !parsed.username().is_empty()
        || parsed.password().is_some()
        || parsed.query().is_some()
        || parsed.fragment().is_some()
        || parsed.path() != "/ws"
        || matches!(parsed.port(), None | Some(0))
        || origin
            != parsed
                .origin()
                .ascii_serialization()
                .replacen("ws://", "http://", 1)
    {
        return Err("Pairing requires the exact loopback Node origin".into());
    }
    Ok(SocketAddr::new(
        IpAddr::from([127, 0, 0, 1]),
        parsed.port().unwrap(),
    ))
}

pub fn open(url: String, origin: String) -> Result<u32, String> {
    let addr = address(&url, &origin)?;
    let previous = ACTIVE.fetch_add(1, Ordering::Relaxed);
    let permit = Permit;
    if previous >= 4 {
        return Err("Too many pairing sockets".into());
    }
    let stream = TcpStream::connect_timeout(&addr, Duration::from_secs(3))
        .map_err(|_| "Pairing connect failed")?;
    stream
        .set_read_timeout(Some(Duration::from_secs(3)))
        .map_err(|_| "Pairing timeout failed")?;
    stream
        .set_write_timeout(Some(Duration::from_secs(1)))
        .map_err(|_| "Pairing timeout failed")?;
    let mut request = url
        .into_client_request()
        .map_err(|_| "Invalid pairing request")?;
    request.headers_mut().insert(
        "Origin",
        origin.parse().map_err(|_| "Invalid pairing origin")?,
    );
    request
        .headers_mut()
        .insert("Sec-WebSocket-Protocol", "keywire.v1".parse().unwrap());
    let config = WebSocketConfig::default()
        .max_message_size(Some(FRAME))
        .max_frame_size(Some(FRAME))
        .max_write_buffer_size(FRAME * 2);
    let watchdog_stream = stream.try_clone().map_err(|_| "Pairing watchdog failed")?;
    let (cancel_watchdog, watchdog) = mpsc::channel();
    std::thread::spawn(move || {
        if matches!(
            watchdog.recv_timeout(Duration::from_secs(3)),
            Err(mpsc::RecvTimeoutError::Timeout)
        ) {
            let _ = watchdog_stream.shutdown(std::net::Shutdown::Both);
        }
    });
    let handshake = tungstenite::client::client_with_config(request, stream, Some(config));
    let _ = cancel_watchdog.send(());
    let (mut ws, response) = handshake.map_err(|_| "Pairing handshake failed")?;
    if response
        .headers()
        .get("Sec-WebSocket-Protocol")
        .and_then(|v| v.to_str().ok())
        != Some("keywire.v1")
    {
        return Err("Pairing protocol rejected".into());
    }
    ws.get_mut()
        .set_read_timeout(Some(Duration::from_millis(10)))
        .map_err(|_| "Pairing timeout failed")?;
    let (send, outbound) = mpsc::sync_channel::<Vec<u8>>(QUEUE);
    let (inbound, recv) = mpsc::sync_channel(QUEUE);
    let closed = Arc::new(AtomicBool::new(false));
    let stop = closed.clone();
    let id = NEXT.fetch_add(1, Ordering::Relaxed);
    sockets()
        .lock()
        .map_err(|_| "Pairing registry unavailable")?
        .insert(
            id,
            Arc::new(Socket {
                _permit: permit,
                send,
                recv: Mutex::new(recv),
                closed,
            }),
        );
    std::thread::spawn(move || {
        let deadline = Instant::now() + Duration::from_secs(90);
        let result = (|| -> Result<(), String> {
            while !stop.load(Ordering::Relaxed) && Instant::now() < deadline {
                for _ in 0..QUEUE {
                    match outbound.try_recv() {
                        Ok(bytes) => ws
                            .send(Message::Binary(bytes.into()))
                            .map_err(|_| "Pairing write failed")?,
                        Err(TryRecvError::Empty) => break,
                        Err(TryRecvError::Disconnected) => return Ok(()),
                    }
                }
                match ws.read() {
                    Ok(Message::Binary(bytes)) => inbound
                        .try_send(Ok(Some(format!("b{}", STANDARD.encode(bytes)))))
                        .map_err(|_| "Pairing receive queue exceeded")?,
                    Ok(Message::Close(_)) => return Ok(()),
                    Ok(Message::Ping(_)) => ws.flush().map_err(|_| "Pairing ping failed")?,
                    Ok(Message::Pong(_)) => {}
                    Ok(_) => return Err("Pairing requires binary frames".into()),
                    Err(tungstenite::Error::Io(error))
                        if matches!(
                            error.kind(),
                            std::io::ErrorKind::WouldBlock | std::io::ErrorKind::TimedOut
                        ) => {}
                    Err(_) => return Err("Pairing read failed".into()),
                }
            }
            Ok(())
        })();
        let _ = ws.close(None);
        stop.store(true, Ordering::Relaxed);
        let _ = inbound.try_send(result.map(|_| None));
    });
    Ok(id)
}
fn socket(id: u32) -> Result<Arc<Socket>, String> {
    sockets()
        .lock()
        .map_err(|_| "Pairing registry unavailable")?
        .get(&id)
        .cloned()
        .ok_or("Pairing socket closed".into())
}
pub fn send(id: u32, data: String) -> Result<(), String> {
    if data.len() > FRAME.div_ceil(3) * 4 {
        return Err("Pairing frame exceeds limit".into());
    }
    let bytes = STANDARD.decode(data).map_err(|_| "Invalid pairing frame")?;
    if bytes.len() > FRAME {
        return Err("Pairing frame exceeds limit".into());
    }
    socket(id)?
        .send
        .try_send(bytes)
        .map_err(|_| "Pairing send queue unavailable".into())
}
pub fn receive(id: u32) -> Result<Option<String>, String> {
    let socket = socket(id)?;
    let receiver = socket
        .recv
        .lock()
        .map_err(|_| "Pairing receive unavailable")?;
    // Empty string is a polling timeout; null is the remote close.
    match receiver.recv_timeout(Duration::from_millis(100)) {
        Ok(result) => result,
        Err(mpsc::RecvTimeoutError::Timeout) if !socket.closed.load(Ordering::Relaxed) => {
            Ok(Some(String::new()))
        }
        Err(_) => Ok(None),
    }
}
pub fn close(id: u32) {
    if let Ok(mut held) = sockets().lock()
        && let Some(socket) = held.remove(&id)
    {
        socket.closed.store(true, Ordering::Relaxed);
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn origin_is_exact_and_never_arbitrary() {
        assert!(address("ws://127.0.0.1:17979/ws", "http://127.0.0.1:17979").is_ok());
        assert!(address("ws://127.0.0.1:7878/ws", "http://127.0.0.1:7878").is_ok());
        for (url, origin) in [
            ("ws://127.0.0.1:17979/ws", "https://evil.example"),
            ("ws://127.0.0.1:17979/ws", "http://127.0.0.1:17980"),
            ("ws://127.0.0.1:7878/ws", "http://127.0.0.1:7979"),
            ("ws://127.0.0.1:0/ws", "http://127.0.0.1:0"),
            ("ws://127.0.0.1/ws", "http://127.0.0.1"),
            ("ws://192.0.2.1:17979/ws", "http://192.0.2.1:17979"),
            ("ws://user@127.0.0.1:17979/ws", "http://127.0.0.1:17979"),
            ("ws://127.0.0.1:17979/ws?q=x", "http://127.0.0.1:17979"),
        ] {
            assert!(address(url, origin).is_err());
        }
    }
    #[test]
    fn oversized_frames_are_rejected_before_lookup_or_decode() {
        assert_eq!(
            send(0, "x".repeat(FRAME * 2)).unwrap_err(),
            "Pairing frame exceeds limit"
        );
    }
    #[test]
    fn only_validated_origin_reaches_the_server_and_close_releases_it() {
        use std::net::TcpListener;
        let listener = TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = listener.local_addr().unwrap();
        let url = format!("ws://{addr}/ws");
        let origin = format!("http://{addr}");
        listener.set_nonblocking(true).unwrap();
        assert!(open(url.clone(), "http://arbitrary.example".into()).is_err());
        assert_eq!(
            listener.accept().unwrap_err().kind(),
            std::io::ErrorKind::WouldBlock
        );
        listener.set_nonblocking(false).unwrap();
        let expected_origin = origin.clone();
        let server = std::thread::spawn(move || {
            let (stream, _) = listener.accept().unwrap();
            stream
                .set_read_timeout(Some(Duration::from_secs(3)))
                .unwrap();
            let mut ws = tungstenite::accept_hdr(
                stream,
                |request: &tungstenite::handshake::server::Request,
                 mut response: tungstenite::handshake::server::Response| {
                    assert_eq!(request.headers()["Origin"], expected_origin);
                    response
                        .headers_mut()
                        .insert("Sec-WebSocket-Protocol", "keywire.v1".parse().unwrap());
                    Ok(response)
                },
            )
            .unwrap();
            let data = ws.read().unwrap();
            ws.send(data).unwrap();
            assert!(matches!(ws.read().unwrap(), Message::Close(_)));
        });
        let id = open(url, origin).unwrap();
        send(id, STANDARD.encode(b"synthetic binary frame")).unwrap();
        let deadline = Instant::now() + Duration::from_secs(3);
        loop {
            assert!(Instant::now() < deadline);
            if let Some(data) = receive(id).unwrap() {
                if !data.is_empty() {
                    assert_eq!(
                        STANDARD.decode(&data[1..]).unwrap(),
                        b"synthetic binary frame"
                    );
                    break;
                }
            }
        }
        close(id);
        assert!(socket(id).is_err());
        server.join().unwrap();
    }
    #[test]
    fn stalled_handshake_times_out() {
        use std::net::TcpListener;
        let listener = TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = listener.local_addr().unwrap();
        let server = std::thread::spawn(move || {
            let (_stream, _) = listener.accept().unwrap();
            std::thread::sleep(Duration::from_secs(4));
        });
        let began = Instant::now();
        assert!(open(format!("ws://{addr}/ws"), format!("http://{addr}")).is_err());
        assert!(began.elapsed() < Duration::from_secs(4));
        server.join().unwrap();
    }
}
