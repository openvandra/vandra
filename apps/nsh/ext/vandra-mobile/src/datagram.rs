//! Datagram discovery, as keywire's spec/lan.md describes it: where
//! Bonjour does not get through, ask by UDP, by multicast to the group
//! (macOS; iOS sends multicast only with an entitlement) and by unicast to
//! each host of this device's local networks. Answers are passed on as the
//! same JSON rows Bonjour's are; the shared parser validates them.
use std::{
    net::{Ipv4Addr, SocketAddr, SocketAddrV4, UdpSocket},
    time::{Duration, Instant},
};

const SERVICE: &str = "_vandra._tcp";
const GROUP: Ipv4Addr = Ipv4Addr::new(239, 255, 78, 78);
const PORTS: [u16; 2] = [7878, 7979];
const QUERY_SIZE: usize = 1024;
const MAX_HOSTS: usize = 1024;
const MAX_FOUND: usize = 32;
const MAX_FIELDS: usize = 16;

unsafe extern "C" {
    fn vandra_discovery_admits(net: *const std::ffi::c_char) -> bool;
}

/// A local network of this device: its address and prefix length.
#[derive(Clone, Copy, Debug, PartialEq)]
pub struct Network {
    pub addr: Ipv4Addr,
    pub bits: u8,
}

fn local(a: Ipv4Addr) -> bool {
    let o = a.octets();
    a.is_private() || a.is_link_local() || (o[0] == 100 && (64..128).contains(&o[1]))
}

/// This device's local IPv4 networks on interfaces that are up and not loopback.
fn networks() -> Vec<Network> {
    let mut out = Vec::new();
    let mut head: *mut libc::ifaddrs = std::ptr::null_mut();
    if unsafe { libc::getifaddrs(&mut head) } != 0 {
        return out;
    }
    let mut cursor = head;
    while !cursor.is_null() {
        let ifa = unsafe { &*cursor };
        cursor = ifa.ifa_next;
        let flags = ifa.ifa_flags as i32;
        if flags & libc::IFF_UP == 0 || flags & libc::IFF_LOOPBACK != 0 {
            continue;
        }
        if ifa.ifa_addr.is_null() || ifa.ifa_netmask.is_null() {
            continue;
        }
        if unsafe { (*ifa.ifa_addr).sa_family } as i32 != libc::AF_INET {
            continue;
        }
        let addr = unsafe { &*(ifa.ifa_addr as *const libc::sockaddr_in) };
        let mask = unsafe { &*(ifa.ifa_netmask as *const libc::sockaddr_in) };
        let addr = Ipv4Addr::from(u32::from_be(addr.sin_addr.s_addr));
        let bits = u32::from_be(mask.sin_addr.s_addr).count_ones() as u8;
        if local(addr) {
            out.push(Network { addr, bits });
        }
    }
    unsafe { libc::freeifaddrs(head) };
    out
}

/// The hosts to ask by unicast: each whole network of 1024 addresses or
/// fewer, else the /24 holding the device's address; never a network's own
/// or broadcast address, nor any of a /31 or /32. At most MAX_HOSTS.
pub fn hosts(networks: &[Network]) -> Vec<Ipv4Addr> {
    let mut out: Vec<Ipv4Addr> = Vec::new();
    for n in networks {
        if n.bits > 30 {
            continue;
        }
        let bits = if n.bits < 22 { 24 } else { n.bits };
        let size = 1u32 << (32 - bits);
        let base = u32::from(n.addr) & !(size - 1);
        for i in 1..size - 1 {
            if out.len() == MAX_HOSTS {
                return out;
            }
            let a = Ipv4Addr::from(base + i);
            if !out.contains(&a) {
                out.push(a);
            }
        }
    }
    out
}

pub fn query(nonce: &[u8; 16]) -> Vec<u8> {
    let mut b = vec![0u8; QUERY_SIZE];
    b[..4].copy_from_slice(b"kwq1");
    b[4..20].copy_from_slice(nonce);
    b[20] = SERVICE.len() as u8;
    b[21..21 + SERVICE.len()].copy_from_slice(SERVICE.as_bytes());
    b
}

/// The knock port and TXT entries of an answer to the query with nonce.
pub fn read_answer(b: &[u8], nonce: &[u8; 16]) -> Option<(u16, Vec<String>)> {
    if b.len() < 23 || b.len() > QUERY_SIZE || &b[..4] != b"kwa1" || &b[4..20] != nonce {
        return None;
    }
    let port = u16::from_be_bytes([b[20], b[21]]);
    let mut fields = Vec::new();
    let mut rest = &b[22..];
    while let Some((&n, tail)) = rest.split_first() {
        let n = n as usize;
        if n > tail.len() || fields.len() == MAX_FIELDS {
            return None;
        }
        fields.push(String::from_utf8(tail[..n].to_vec()).ok()?);
        rest = &tail[n..];
    }
    Some((port, fields))
}

fn quote(s: &str) -> String {
    let mut out = String::from("\"");
    for c in s.chars() {
        match c {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            c if (c as u32) < 0x20 => out.push_str(&format!("\\u{:04x}", c as u32)),
            c => out.push(c),
        }
    }
    out.push('"');
    out
}

/// An answer as the row Bonjour's discovery reports: its TXT entries, the
/// address it came from as `resolved`, and its knock port.
pub fn row(port: u16, fields: &[String], from: Ipv4Addr) -> Option<(String, String)> {
    if fields.first().map(String::as_str) != Some("v=1") {
        return None;
    }
    let mut pairs = vec![("v".to_string(), "1".to_string())];
    let mut net = String::new();
    for field in &fields[1..] {
        let (k, v) = field.split_once('=')?;
        if pairs.iter().any(|(seen, _)| seen == k) {
            return None;
        }
        if ["net", "key", "name", "network", "addrs"].contains(&k) {
            if k == "net" {
                net = v.to_string();
            }
            pairs.push((k.to_string(), v.to_string()));
        }
    }
    pairs.push(("resolved".into(), from.to_string()));
    pairs.push(("port".into(), port.to_string()));
    let body: Vec<String> = pairs
        .iter()
        .map(|(k, v)| format!("{}:{}", quote(k), quote(v)))
        .collect();
    Some((net, format!("{{{}}}", body.join(","))))
}

fn admitted(net: &str) -> bool {
    let Ok(net) = std::ffi::CString::new(net) else {
        return false;
    };
    unsafe { vandra_discovery_admits(net.as_ptr()) }
}

fn send(socket: &UdpSocket, query: &[u8], to: SocketAddrV4) {
    if socket.send_to(query, to).is_err() {
        // A full buffer empties in a moment.
        std::thread::sleep(Duration::from_millis(5));
        let _ = socket.send_to(query, to);
    }
}

#[cfg(target_os = "macos")]
fn ask_multicast(socket: &UdpSocket, query: &[u8], networks: &[Network]) {
    use std::os::fd::AsRawFd;
    let _ = socket.set_multicast_ttl_v4(1);
    let _ = socket.set_multicast_loop_v4(true);
    for n in networks {
        let addr = libc::in_addr {
            s_addr: u32::from(n.addr).to_be(),
        };
        let set = unsafe {
            libc::setsockopt(
                socket.as_raw_fd(),
                libc::IPPROTO_IP,
                libc::IP_MULTICAST_IF,
                &addr as *const _ as *const libc::c_void,
                std::mem::size_of::<libc::in_addr>() as libc::socklen_t,
            )
        };
        if set == 0 {
            for port in PORTS {
                send(socket, query, SocketAddrV4::new(GROUP, port));
            }
        }
    }
}

#[cfg(not(target_os = "macos"))]
fn ask_multicast(_: &UdpSocket, _: &[u8], _: &[Network]) {}

/// Asks for wait and returns the JSON rows of the Nodes that answered.
pub fn scan(wait: Duration) -> Vec<String> {
    let Ok(socket) = UdpSocket::bind("0.0.0.0:0") else {
        return Vec::new();
    };
    let mut nonce = [0u8; 16];
    unsafe { libc::arc4random_buf(nonce.as_mut_ptr().cast(), nonce.len()) };
    let query = query(&nonce);
    let networks = networks();
    let deadline = Instant::now() + wait;
    let Ok(sender) = socket.try_clone() else {
        return Vec::new();
    };
    let asking = std::thread::spawn({
        let query = query.clone();
        let networks = networks.clone();
        move || {
            ask_multicast(&sender, &query, &networks);
            for (i, host) in hosts(&networks).into_iter().enumerate() {
                if Instant::now() >= deadline {
                    return;
                }
                for port in PORTS {
                    send(&sender, &query, SocketAddrV4::new(host, port));
                }
                if i % 32 == 31 {
                    std::thread::sleep(Duration::from_millis(2));
                }
            }
        }
    });
    let mut rows: Vec<(String, String)> = Vec::new();
    let mut buf = [0u8; 1500];
    while let Some(left) = deadline.checked_duration_since(Instant::now()) {
        if left.is_zero() || socket.set_read_timeout(Some(left)).is_err() {
            break;
        }
        let Ok((n, SocketAddr::V4(from))) = socket.recv_from(&mut buf) else {
            continue;
        };
        let addr = *from.ip();
        if !local(addr) && !addr.is_loopback() {
            continue;
        }
        let Some((port, fields)) = read_answer(&buf[..n], &nonce) else {
            continue;
        };
        if let Some((net, row)) = row(port, &fields, addr)
            && rows.len() < MAX_FOUND
            && !rows.iter().any(|(_, r)| *r == row)
            && admitted(&net)
        {
            rows.push((net, row));
        }
    }
    let _ = asking.join();
    rows.into_iter().map(|(_, row)| row).collect()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn hosts_of_a_home_network_and_a_larger_one() {
        let home = Network {
            addr: Ipv4Addr::new(192, 0, 2, 20),
            bits: 24,
        };
        let hs = hosts(&[home]);
        assert_eq!(hs.len(), 254);
        assert_eq!(hs[0], Ipv4Addr::new(192, 0, 2, 1));
        let office = Network {
            addr: Ipv4Addr::new(10, 20, 30, 40),
            bits: 16,
        };
        let hs = hosts(&[office]);
        assert_eq!((hs.len(), hs[0]), (254, Ipv4Addr::new(10, 20, 30, 1)));
        let tunnel = Network {
            addr: Ipv4Addr::new(100, 100, 1, 1),
            bits: 32,
        };
        assert!(hosts(&[tunnel]).is_empty());
        let wide = Network {
            addr: Ipv4Addr::new(10, 1, 2, 3),
            bits: 22,
        };
        assert_eq!(hosts(&[wide, home]).len(), MAX_HOSTS);
    }

    fn answer(nonce: &[u8; 16], fields: &[&str]) -> Vec<u8> {
        let mut b = b"kwa1".to_vec();
        b.extend_from_slice(nonce);
        b.extend_from_slice(&7878u16.to_be_bytes());
        for f in fields {
            b.push(f.len() as u8);
            b.extend_from_slice(f.as_bytes());
        }
        b
    }

    #[test]
    fn an_answer_becomes_a_row() {
        let nonce = [3u8; 16];
        let net = "ab".repeat(32);
        let b = answer(
            &nonce,
            &[
                "v=1",
                &format!("net={net}"),
                "key=cd",
                "path=/ws",
                "addrs=192.0.2.20",
                "name=Sam \"box\"",
            ],
        );
        let (port, fields) = read_answer(&b, &nonce).unwrap();
        let (got, json) = row(port, &fields, Ipv4Addr::new(192, 0, 2, 20)).unwrap();
        assert_eq!(got, net);
        assert!(json.contains(r#""name":"Sam \"box\"""#) && json.contains(r#""port":"7878""#));
        assert!(json.contains(r#""resolved":"192.0.2.20""#) && !json.contains("path"));
        assert!(read_answer(&b, &[4u8; 16]).is_none());
        let mut cut = b.clone();
        cut.push(9);
        assert!(read_answer(&cut, &nonce).is_none());
        assert!(row(7878, &["v=2".into()], Ipv4Addr::LOCALHOST).is_none());
        assert_eq!(query(&nonce).len(), QUERY_SIZE);
    }
}

#[cfg(test)]
mod network {
    // Needs a Node answering on the local network at one of PORTS, its
    // Network in VANDRA_NSH_TEST_DISCOVERY_NETWORK.
    #[test]
    #[ignore]
    fn finds_a_node_answering_on_the_network() {
        let net = std::env::var("VANDRA_NSH_TEST_DISCOVERY_NETWORK").unwrap();
        let start = std::time::Instant::now();
        let rows = super::scan(std::time::Duration::from_secs(2));
        eprintln!("{} rows in {:?}: {rows:?}", rows.len(), start.elapsed());
        assert!(rows.iter().any(|r| r.contains(&net)));
    }
}
