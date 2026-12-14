//! spark-core: fast system scanning for the `spark` Go CLI.
//!
//! Go owns UX, config and orchestration; this helper owns the hot,
//! fiddly system work. Ports/processes are platform-specific
//! (Linux: /proc parsing + fd mapping; Windows: Win32 IpHelper tables
//! and Toolhelp snapshots — see platform_windows.rs); the filesystem
//! scanners (snapshot/du/large) are cross-platform std code.
//!
//! Wire protocol (tab-separated, one record per line, no header):
//!   ports:    PORT \t PROTO \t PID \t PROCESS \t ADDRESS
//!   procs:    PID \t PROCESS \t RSS_KB \t STATE
//!   snapshot: RELPATH \t MTIME_NS \t SIZE   (for `spark watch` polling)
//!   du:       RELPATH \t SIZE_BYTES \t FILE_COUNT  (clean candidates)
//!   large:    RELPATH \t SIZE_BYTES                 (files >= threshold)

use std::fs;

#[cfg(any(target_os = "linux", target_os = "android"))]
mod platform_unix;
#[cfg(windows)]
mod platform_windows;

fn run_ports() {
    #[cfg(any(target_os = "linux", target_os = "android"))]
    platform_unix::cmd_ports();
    #[cfg(windows)]
    platform_windows::cmd_ports();
    #[cfg(not(any(
        target_os = "linux",
        target_os = "android",
        windows
    )))]
    {
        eprintln!("spark-core: ports is not supported on this platform yet");
        std::process::exit(2);
    }
}

fn run_procs() {
    #[cfg(any(target_os = "linux", target_os = "android"))]
    platform_unix::cmd_procs();
    #[cfg(windows)]
    platform_windows::cmd_procs();
    #[cfg(not(any(
        target_os = "linux",
        target_os = "android",
        windows
    )))]
    {
        eprintln!("spark-core: procs is not supported on this platform yet");
        std::process::exit(2);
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
                    // DirEntry::metadata does not follow symlinks.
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
        Some("ports") => run_ports(),
        Some("procs") => run_procs(),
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

#[cfg(all(test, unix))]
mod tests {
    use super::*;

    #[cfg(unix)]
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

    #[cfg(unix)]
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
}
