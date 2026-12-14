//! Linux/Android backend: /proc parsing (ports + processes).

use std::collections::HashMap;
use std::fs;
use std::net::{Ipv4Addr, Ipv6Addr};

#[derive(Debug, Clone, PartialEq)]
struct Listener {
    port: u16,
    proto: String, // "tcp" | "tcp6" | "udp" | "udp6"
    addr: String,
    inode: String,
}

fn decode_ipv4(hex: &str) -> String {
    // /proc stores IPv4 as little-endian hex, e.g. 0100007F = 127.0.0.1
    if hex.len() != 8 {
        return hex.to_string();
    }
    let b = |i: usize| u8::from_str_radix(&hex[i..i + 2], 16).unwrap_or(0);
    Ipv4Addr::new(b(6), b(4), b(2), b(0)).to_string()
}

fn decode_ipv6(hex: &str) -> String {
    // 4 little-endian 32-bit words, e.g. ...0000...0000 = ::
    if hex.len() != 32 {
        return hex.to_string();
    }
    let mut bytes = [0u8; 16];
    for word in 0..4 {
        for byte in 0..4 {
            // Each 32-bit word is stored little-endian: reverse its bytes.
            let i = word * 8 + (3 - byte) * 2;
            bytes[word * 4 + byte] = u8::from_str_radix(&hex[i..i + 2], 16).unwrap_or(0);
        }
    }
    Ipv6Addr::from(bytes).to_string()
}

fn parse_local(local: &str, v6: bool) -> Option<(String, u16)> {
    let (addr_hex, port_hex) = local.split_once(':')?;
    let port = u16::from_str_radix(port_hex, 16).ok()?;
    let addr = if v6 {
        decode_ipv6(addr_hex)
    } else {
        decode_ipv4(addr_hex)
    };
    Some((addr, port))
}

/// Parse one /proc/net/{tcp,udp}* file's contents.
fn parse_proc_net(content: &str, proto: &str, tcp: bool) -> Vec<Listener> {
    let v6 = proto.ends_with('6');
    let mut out = Vec::new();
    for line in content.lines().skip(1) {
        let f: Vec<&str> = line.split_whitespace().collect();
        if f.len() < 10 {
            continue;
        }
        let (local, state, inode) = (f[1], f[3], f[9]);
        if tcp && state != "0A" {
            continue; // LISTEN only
        }
        if let Some((addr, port)) = parse_local(local, v6) {
            if port == 0 {
                continue;
            }
            out.push(Listener {
                port,
                proto: proto.to_string(),
                addr,
                inode: inode.to_string(),
            });
        }
    }
    out
}

/// socket inode -> (pid, process name), via /proc/<pid>/fd symlinks.
fn inode_map() -> HashMap<String, (u32, String)> {
    let mut map = HashMap::new();
    let Ok(entries) = fs::read_dir("/proc") else {
        return map;
    };
    for entry in entries.flatten() {
        let name = entry.file_name();
        let name = name.to_string_lossy();
        let Ok(pid) = name.parse::<u32>() else { continue };
        let Ok(fds) = fs::read_dir(entry.path().join("fd")) else {
            continue; // other users' processes: fds often unreadable
        };
        let comm = fs::read_to_string(entry.path().join("comm"))
            .map(|s| s.trim().to_string())
            .unwrap_or_default();
        for fd in fds.flatten() {
            let Ok(target) = fs::read_link(fd.path()) else {
                continue;
            };
            let t = target.to_string_lossy();
            if let Some(inode) = t
                .strip_prefix("socket:[")
                .and_then(|s| s.strip_suffix(']'))
            {
                map.entry(inode.to_string())
                    .or_insert_with(|| (pid, comm.clone()));
            }
        }
    }
    map
}

pub fn cmd_ports() {
    let owners = inode_map();
    let mut rows: Vec<(u16, String, u32, String, String)> = Vec::new();
    for (file, proto, tcp) in [
        ("/proc/net/tcp", "tcp", true),
        ("/proc/net/tcp6", "tcp6", true),
        ("/proc/net/udp", "udp", false),
        ("/proc/net/udp6", "udp6", false),
    ] {
        let Ok(content) = fs::read_to_string(file) else {
            continue;
        };
        for l in parse_proc_net(&content, proto, tcp) {
            let (pid, proc) = owners
                .get(&l.inode)
                .cloned()
                .unwrap_or((0, "?".to_string()));
            rows.push((l.port, l.proto, pid, proc, l.addr));
        }
    }
    rows.sort();
    rows.dedup();
    for (port, proto, pid, proc, addr) in rows {
        println!("{port}\t{proto}\t{pid}\t{proc}\t{addr}");
    }
}

pub fn cmd_procs() {
    let Ok(entries) = fs::read_dir("/proc") else {
        return;
    };
    let mut rows: Vec<(u32, String, u64, String)> = Vec::new();
    for entry in entries.flatten() {
        let name = entry.file_name();
        let Ok(pid) = name.to_string_lossy().parse::<u32>() else {
            continue;
        };
        let path = entry.path();
        let Ok(status) = fs::read_to_string(path.join("status")) else {
            continue;
        };
        let mut rss_kb: u64 = 0;
        let mut state = "?".to_string();
        for line in status.lines() {
            if let Some(v) = line.strip_prefix("VmRSS:") {
                rss_kb = v.split_whitespace().next().and_then(|n| n.parse().ok()).unwrap_or(0);
            } else if let Some(v) = line.strip_prefix("State:") {
                state = v.split_whitespace().next().unwrap_or("?").to_string();
            }
        }
        let comm = fs::read_to_string(path.join("comm"))
            .map(|s| s.trim().to_string())
            .unwrap_or_default();
        rows.push((pid, comm, rss_kb, state));
    }
    rows.sort_by(|a, b| b.2.cmp(&a.2));
    for (pid, comm, rss, state) in rows {
        println!("{pid}\t{comm}\t{rss}\t{state}");
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    // Real-shaped /proc/net/tcp lines (header + listen + established).
    const SAMPLE: &str = "\
  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:C0DE 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 45037 1 000000004d7098dd 100 0 0 10 0
   1: 24F91AAC:98CC 420A1268:01BB 01 00000000:00000000 02:00000E5A 00000000  1000        0 48797 2 00000000fd5c7b1c 42 4 29 10 -1
";

    #[test]
    fn parses_listen_only() {
        let got = parse_proc_net(SAMPLE, "tcp", true);
        assert_eq!(got.len(), 1);
        assert_eq!(got[0].port, 0xC0DE);
        assert_eq!(got[0].addr, "127.0.0.1");
        assert_eq!(got[0].inode, "45037");
    }

    #[test]
    fn udp_keeps_bound_sockets() {
        let got = parse_proc_net(SAMPLE, "udp", false);
        assert_eq!(got.len(), 2);
    }

    #[test]
    fn decodes_addresses() {
        assert_eq!(decode_ipv4("00000000"), "0.0.0.0");
        assert_eq!(decode_ipv4("0100007F"), "127.0.0.1");
        assert_eq!(decode_ipv6("00000000000000000000000000000000"), "::");
        assert_eq!(decode_ipv6("00000000000000000000000001000000"), "::1");
    }
}
