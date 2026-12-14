//! spark-core: fast system scanning for the `spark` Go CLI.
//!
//! Go owns UX, config and orchestration; this helper owns the hot,
//! fiddly /proc work (mapping listening sockets to owning processes).
//! Std-only: parses /proc/net/{tcp,tcp6,udp,udp6} and /proc/*/fd.
//!
//! Wire protocol (tab-separated, one record per line, no header):
//!   ports:    PORT \t PROTO \t PID \t PROCESS \t ADDRESS
//!   procs:    PID \t PROCESS \t RSS_KB \t STATE
//!   snapshot: RELPATH \t MTIME_NS \t SIZE   (for `spark watch` polling)
//!   du:       RELPATH \t SIZE_BYTES \t FILE_COUNT  (clean candidates)
//!   large:    RELPATH \t SIZE_BYTES                 (files >= threshold)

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

fn cmd_ports() {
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

fn cmd_procs() {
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

/// Directories never worth snapshotting for watch purposes (huge/generated).
const BUILTIN_IGNORES: &[&str] = &[
    ".git",
    "target",
    "node_modules",
    ".cache",
    "__pycache__",
    ".venv",
    "venv",
];

/// Walk `root` (not following symlinks) collecting (relpath, mtime_ns, size)
/// for every regular file, skipping ignored directory names at any depth.
fn scan(root: &std::path::Path, extra_ignores: &[String]) -> Vec<(String, u128, u64)> {
    let mut ignores: Vec<&str> = BUILTIN_IGNORES.to_vec();
    ignores.extend(extra_ignores.iter().map(|s| s.as_str()));
    let mut out = Vec::new();
    let mut stack = vec![root.to_path_buf()];
    while let Some(dir) = stack.pop() {
        let Ok(entries) = fs::read_dir(&dir) else {
            continue;
        };
        for entry in entries.flatten() {
            let Ok(ft) = entry.file_type() else { continue };
            let name = entry.file_name().to_string_lossy().to_string();
            if ft.is_dir() {
                if !ignores.contains(&name.as_str()) {
                    stack.push(entry.path());
                }
            } else if ft.is_file() {
                let Ok(meta) = entry.metadata() else { continue };
                let mtime_ns = meta
                    .modified()
                    .ok()
                    .and_then(|t| t.duration_since(std::time::UNIX_EPOCH).ok())
                    .map(|d| d.as_nanos())
                    .unwrap_or(0);
                let rel = entry
                    .path()
                    .strip_prefix(root)
                    .unwrap_or(&entry.path())
                    .to_string_lossy()
                    .to_string();
                out.push((rel, mtime_ns, meta.len()));
            }
            // symlinks: skipped deliberately (no cycles, no surprises)
        }
    }
    out.sort();
    out
}

fn cmd_snapshot(args: &[String]) {
    let Some(root) = args.first() else {
        eprintln!("usage: spark-core snapshot <dir> [ignore-dir-names...]");
        std::process::exit(2);
    };
    let root = std::path::Path::new(root);
    let extra: Vec<String> = args.iter().skip(1).cloned().collect();
    for (rel, mtime_ns, size) in scan(root, &extra) {
        println!("{rel}\t{mtime_ns}\t{size}");
    }
}

/// Directory names that are safe-to-regenerate build/dependency output —
/// the `spark clean` candidates. Anything not on this list is never
/// offered for deletion.
const CANDIDATE_DIRS: &[&str] = &[
    "target",
    "node_modules",
    ".venv",
    "venv",
    "__pycache__",
    ".cache",
    "dist",
    "build",
    ".next",
    ".nuxt",
    "coverage",
    ".pytest_cache",
    ".mypy_cache",
    ".tox",
];

fn rel_to(root: &std::path::Path, path: &std::path::Path) -> String {
    path.strip_prefix(root)
        .unwrap_or(path)
        .to_string_lossy()
        .to_string()
}

/// Total (bytes, file count) of a subtree. Symlinks contribute their own
/// lstat size and are never followed.
fn subtree_size(dir: &std::path::Path) -> (u64, u64) {
    let (mut bytes, mut files) = (0u64, 0u64);
    let mut stack = vec![dir.to_path_buf()];
    while let Some(d) = stack.pop() {
        let Ok(entries) = fs::read_dir(&d) else { continue };
        for entry in entries.flatten() {
            let Ok(ft) = entry.file_type() else { continue };
            if ft.is_dir() {
                stack.push(entry.path());
            } else {
                if let Ok(m) = fs::symlink_metadata(entry.path()) {
                    bytes += m.len();
                }
                files += 1;
            }
        }
    }
    (bytes, files)
}

/// Find candidate dirs under root. A candidate's subtree is measured but
/// not searched for nested candidates (no double-counting).
fn find_candidates(root: &std::path::Path) -> Vec<(String, u64, u64)> {
    let mut out = Vec::new();
    let mut stack = vec![root.to_path_buf()];
    while let Some(dir) = stack.pop() {
        let Ok(entries) = fs::read_dir(&dir) else { continue };
        for entry in entries.flatten() {
            // file_type() does not follow symlinks: a symlink named
            // e.g. "target" is not a dir here and is never a candidate.
            let Ok(ft) = entry.file_type() else { continue };
            if !ft.is_dir() {
                continue;
            }
            let name = entry.file_name().to_string_lossy().to_string();
            if name == ".git" {
                continue;
            }
            if CANDIDATE_DIRS.contains(&name.as_str()) && entry.path() != root {
                let (bytes, files) = subtree_size(&entry.path());
                out.push((rel_to(root, &entry.path()), bytes, files));
            } else {
                stack.push(entry.path());
            }
        }
    }
    out.sort_by(|a, b| b.1.cmp(&a.1).then(a.0.cmp(&b.0)));
    out
}

/// All regular files under root with size >= min_bytes, largest first.
fn find_large(root: &std::path::Path, min_bytes: u64) -> Vec<(String, u64)> {
    let mut out = Vec::new();
    let mut stack = vec![root.to_path_buf()];
    while let Some(dir) = stack.pop() {
        let Ok(entries) = fs::read_dir(&dir) else { continue };
        for entry in entries.flatten() {
            let Ok(ft) = entry.file_type() else { continue };
            if ft.is_dir() {
                stack.push(entry.path());
            } else if ft.is_file() {
                if let Ok(m) = entry.metadata() {
                    if m.len() >= min_bytes {
                        out.push((rel_to(root, &entry.path()), m.len()));
                    }
                }
            }
        }
    }
    out.sort_by(|a, b| b.1.cmp(&a.1).then(a.0.cmp(&b.0)));
    out
}

fn cmd_du(args: &[String]) {
    let Some(root) = args.first() else {
        eprintln!("usage: spark-core du <dir>");
        std::process::exit(2);
    };
    for (rel, bytes, files) in find_candidates(std::path::Path::new(root)) {
        println!("{rel}\t{bytes}\t{files}");
    }
}

fn cmd_large(args: &[String]) {
    let (Some(root), Some(min)) = (args.first(), args.get(1)) else {
        eprintln!("usage: spark-core large <dir> <min_bytes>");
        std::process::exit(2);
    };
    let min_bytes: u64 = min.parse().unwrap_or(0);
    for (rel, size) in find_large(std::path::Path::new(root), min_bytes) {
        println!("{rel}\t{size}");
    }
}

fn main() {
    let args: Vec<String> = std::env::args().collect();
    match args.get(1).map(|s| s.as_str()) {
        Some("ports") => cmd_ports(),
        Some("procs") => cmd_procs(),
        Some("snapshot") => cmd_snapshot(&args[2..]),
        Some("du") => cmd_du(&args[2..]),
        Some("large") => cmd_large(&args[2..]),
        Some("version") => println!(env!("CARGO_PKG_VERSION")),
        _ => {
            eprintln!("usage: spark-core <ports|procs|snapshot|du|large|version>");
            std::process::exit(2);
        }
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
    fn scan_skips_ignored_dirs_and_symlinks() {
        let base = std::env::temp_dir().join(format!("spark-core-test-{}", std::process::id()));
        let _ = fs::remove_dir_all(&base);
        fs::create_dir_all(base.join("src")).unwrap();
        fs::create_dir_all(base.join("target")).unwrap();
        fs::create_dir_all(base.join("custom-skip")).unwrap();
        fs::write(base.join("src/main.rs"), b"fn main() {}").unwrap();
        fs::write(base.join("target/build-artifact"), b"x").unwrap();
        fs::write(base.join("custom-skip/nope.txt"), b"x").unwrap();
        fs::write(base.join("README.md"), b"hi").unwrap();
        #[cfg(unix)]
        std::os::unix::fs::symlink(base.join("src/main.rs"), base.join("link.rs")).ok();

        let got = scan(&base, &["custom-skip".to_string()]);
        let paths: Vec<&str> = got.iter().map(|(p, _, _)| p.as_str()).collect();
        assert!(paths.contains(&"src/main.rs"), "got {paths:?}");
        assert!(paths.contains(&"README.md"), "got {paths:?}");
        assert!(!paths.iter().any(|p| p.starts_with("target/")), "got {paths:?}");
        assert!(!paths.iter().any(|p| p.starts_with("custom-skip/")), "got {paths:?}");
        assert!(!paths.contains(&"link.rs"), "symlink leaked: {paths:?}");
        let readme = got.iter().find(|(p, _, _)| p == "README.md").unwrap();
        assert_eq!(readme.2, 2); // size
        assert!(readme.1 > 0); // mtime ns populated
        let _ = fs::remove_dir_all(&base);
    }

    #[test]
    fn candidates_measure_without_double_counting() {
        let base = std::env::temp_dir().join(format!("spark-core-du-{}", std::process::id()));
        let _ = fs::remove_dir_all(&base);
        fs::create_dir_all(base.join("target/debug")).unwrap();
        fs::create_dir_all(base.join("node_modules/inner/target")).unwrap();
        fs::create_dir_all(base.join("src")).unwrap();
        fs::write(base.join("target/debug/app"), vec![0u8; 1000]).unwrap();
        fs::write(base.join("target/debug/lib"), vec![0u8; 500]).unwrap();
        fs::write(base.join("node_modules/pkg.js"), vec![0u8; 100]).unwrap();
        fs::write(base.join("node_modules/inner/target/nested"), vec![0u8; 40]).unwrap();
        fs::write(base.join("src/main.rs"), vec![0u8; 10_000]).unwrap();
        // A symlink named like a candidate must never be a candidate.
        #[cfg(unix)]
        {
            fs::create_dir_all(base.join("evil")).unwrap();
            std::os::unix::fs::symlink(base.join("src"), base.join("evil/target")).ok();
        }

        let got = find_candidates(&base);
        let names: Vec<&str> = got.iter().map(|(p, _, _)| p.as_str()).collect();
        assert_eq!(names, vec!["target", "node_modules"], "got {names:?}");
        assert_eq!(got[0].1, 1500);
        assert_eq!(got[0].2, 2);
        // Nested target/ is subsumed into node_modules' size, not listed.
        assert_eq!(got[1].1, 140);
        assert_eq!(got[1].2, 2);

        let large = find_large(&base, 1000);
        assert_eq!(large[0].0, "src/main.rs");
        assert_eq!(large[0].1, 10_000);
        assert_eq!(large.len(), 2); // main.rs + target/debug/app (exactly 1000)
        let _ = fs::remove_dir_all(&base);
    }

    #[test]
    fn decodes_addresses() {
        assert_eq!(decode_ipv4("00000000"), "0.0.0.0");
        assert_eq!(decode_ipv4("0100007F"), "127.0.0.1");
        assert_eq!(decode_ipv6("00000000000000000000000000000000"), "::");
        assert_eq!(decode_ipv6("00000000000000000000000001000000"), "::1");
    }
}
