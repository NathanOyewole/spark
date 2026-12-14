//! Windows backend: Win32 IpHelper owner tables for ports, Toolhelp
//! snapshots for processes. Same TSV wire protocol as the Unix backend.
//!
//! API notes (windows-sys 0.52):
//! - GetExtendedTcpTable/GetExtendedUdpTable with OWNER_PID classes give
//!   socket rows + owning pid directly (no inode mapping needed).
//! - Port and IPv4 fields store network-order bytes in the first bytes of
//!   the u32 memory image: port = BE16 of to_le_bytes()[0..2], IPv4 addr =
//!   Ipv4Addr::from(to_le_bytes()).
//! - IPv6 addresses in MIB6 rows are already network-order byte arrays.

use std::collections::HashMap;
use std::ffi::c_void;
use std::mem;
use std::net::{Ipv4Addr, Ipv6Addr};

use windows_sys::Win32::Foundation::CloseHandle;
use windows_sys::Win32::NetworkManagement::IpHelper::{
    GetExtendedTcpTable, GetExtendedUdpTable, MIB_TCP6ROW_OWNER_PID, MIB_TCPROW_OWNER_PID,
    MIB_UDP6ROW_OWNER_PID, MIB_UDPROW_OWNER_PID, TCP_TABLE_OWNER_PID_ALL, UDP_TABLE_OWNER_PID,
};
use windows_sys::Win32::Networking::WinSock::{AF_INET, AF_INET6};
use windows_sys::Win32::System::Diagnostics::ToolHelp::{
    CreateToolhelp32Snapshot, Process32FirstW, Process32NextW, PROCESSENTRY32W, TH32CS_SNAPPROCESS,
};
use windows_sys::Win32::System::ProcessStatus::{GetProcessMemoryInfo, PROCESS_MEMORY_COUNTERS};
use windows_sys::Win32::System::Threading::{
    OpenProcess, QueryFullProcessImageNameW, PROCESS_QUERY_INFORMATION, PROCESS_QUERY_LIMITED_INFORMATION,
    PROCESS_VM_READ,
};

const ERROR_INSUFFICIENT_BUFFER: u32 = 122;
const MIB_TCP_STATE_LISTEN: u32 = 2;

fn port_from(v: u32) -> u16 {
    let b = v.to_le_bytes();
    u16::from_be_bytes([b[0], b[1]])
}

fn ipv4_from(v: u32) -> String {
    Ipv4Addr::from(v.to_le_bytes()).to_string()
}

/// Two-call GetExtended*Table pattern. `get(ptr, size) -> win32 error`.
/// Returns the raw table bytes (u32 entry count followed by rows).
fn fetch_table<F: Fn(*mut c_void, *mut u32) -> u32>(get: F) -> Option<Vec<u8>> {
    let mut size: u32 = 0;
    let rc = get(std::ptr::null_mut(), &mut size);
    if size == 0 || (rc != 0 && rc != ERROR_INSUFFICIENT_BUFFER) {
        return None;
    }
    let mut buf = vec![0u8; size as usize];
    let rc = get(buf.as_mut_ptr() as *mut c_void, &mut size);
    if rc != 0 {
        return None;
    }
    buf.truncate(size as usize);
    Some(buf)
}

fn rows<T: Copy>(buf: &[u8]) -> Vec<T> {
    if buf.len() < 4 {
        return Vec::new();
    }
    let count = u32::from_le_bytes([buf[0], buf[1], buf[2], buf[3]]) as usize;
    let row_size = mem::size_of::<T>();
    let base = unsafe { buf.as_ptr().add(4) } as *const T;
    let mut out = Vec::with_capacity(count.min(4096));
    for i in 0..count {
        if 4 + (i + 1) * row_size > buf.len() {
            break;
        }
        out.push(unsafe { base.add(i).read_unaligned() });
    }
    out
}

fn process_name(pid: u32, cache: &mut HashMap<u32, String>) -> String {
    if pid == 0 {
        return "System Idle Process".to_string();
    }
    if let Some(name) = cache.get(&pid) {
        return name.clone();
    }
    let name = unsafe {
        let handle = OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, 0, pid);
        if handle == 0 {
            "?".to_string()
        } else {
            let mut buf = [0u16; 260];
            let mut sz: u32 = buf.len() as u32;
            let ok = QueryFullProcessImageNameW(handle, 0, buf.as_mut_ptr(), &mut sz);
            CloseHandle(handle);
            if ok == 0 {
                "?".to_string()
            } else {
                let full = String::from_utf16_lossy(&buf[..sz as usize]);
                full.rsplit(['\\', '/']).next().unwrap_or(&full).to_string()
            }
        }
    };
    cache.insert(pid, name.clone());
    name
}

pub fn cmd_ports() {
    let mut rows_out: Vec<(u16, String, u32, String, String)> = Vec::new();
    let mut names: HashMap<u32, String> = HashMap::new();

    // TCPv4 (LISTEN only), UDPv4 (all bound), TCPv6 (LISTEN), UDPv6 (all).
    if let Some(buf) = fetch_table(|p, s| unsafe {
        GetExtendedTcpTable(p, s, 0, AF_INET as u32, TCP_TABLE_OWNER_PID_ALL, 0)
    }) {
        for r in rows::<MIB_TCPROW_OWNER_PID>(&buf) {
            if r.dwState != MIB_TCP_STATE_LISTEN {
                continue;
            }
            let pid = r.dwOwningPid;
            let name = process_name(pid, &mut names);
            rows_out.push((
                port_from(r.dwLocalPort),
                "tcp".to_string(),
                pid,
                name,
                ipv4_from(r.dwLocalAddr),
            ));
        }
    }
    if let Some(buf) = fetch_table(|p, s| unsafe {
        GetExtendedUdpTable(p, s, 0, AF_INET as u32, UDP_TABLE_OWNER_PID, 0)
    }) {
        for r in rows::<MIB_UDPROW_OWNER_PID>(&buf) {
            let pid = r.dwOwningPid;
            let name = process_name(pid, &mut names);
            rows_out.push((
                port_from(r.dwLocalPort),
                "udp".to_string(),
                pid,
                name,
                ipv4_from(r.dwLocalAddr),
            ));
        }
    }
    if let Some(buf) = fetch_table(|p, s| unsafe {
        GetExtendedTcpTable(p, s, 0, AF_INET6 as u32, TCP_TABLE_OWNER_PID_ALL, 0)
    }) {
        for r in rows::<MIB_TCP6ROW_OWNER_PID>(&buf) {
            if r.dwState != MIB_TCP_STATE_LISTEN {
                continue;
            }
            let pid = r.dwOwningPid;
            let name = process_name(pid, &mut names);
            rows_out.push((
                port_from(r.dwLocalPort),
                "tcp6".to_string(),
                pid,
                name,
                Ipv6Addr::from(r.ucLocalAddr).to_string(),
            ));
        }
    }
    if let Some(buf) = fetch_table(|p, s| unsafe {
        GetExtendedUdpTable(p, s, 0, AF_INET6 as u32, UDP_TABLE_OWNER_PID, 0)
    }) {
        for r in rows::<MIB_UDP6ROW_OWNER_PID>(&buf) {
            let pid = r.dwOwningPid;
            let name = process_name(pid, &mut names);
            rows_out.push((
                port_from(r.dwLocalPort),
                "udp6".to_string(),
                pid,
                name,
                Ipv6Addr::from(r.ucLocalAddr).to_string(),
            ));
        }
    }

    rows_out.sort();
    rows_out.dedup();
    for (port, proto, pid, proc, addr) in rows_out {
        println!("{port}\t{proto}\t{pid}\t{proc}\t{addr}");
    }
}

fn process_rss_kb(pid: u32) -> u64 {
    unsafe {
        let handle = OpenProcess(
            PROCESS_QUERY_INFORMATION | PROCESS_VM_READ,
            0,
            pid,
        );
        if handle == 0 {
            return 0;
        }
        let mut pmc: PROCESS_MEMORY_COUNTERS = mem::zeroed();
        pmc.cb = mem::size_of::<PROCESS_MEMORY_COUNTERS>() as u32;
        let ok = GetProcessMemoryInfo(handle, &mut pmc, pmc.cb);
        CloseHandle(handle);
        if ok == 0 {
            0
        } else {
            (pmc.WorkingSetSize / 1024) as u64
        }
    }
}

fn wide_to_string(wide: &[u16]) -> String {
    let end = wide.iter().position(|&c| c == 0).unwrap_or(wide.len());
    String::from_utf16_lossy(&wide[..end])
}

pub fn cmd_procs() {
    let mut rows_out: Vec<(u32, String, u64, String)> = Vec::new();
    unsafe {
        let snapshot = CreateToolhelp32Snapshot(TH32CS_SNAPPROCESS, 0);
        if snapshot == 0 || snapshot == -1 {
            return;
        }
        let mut entry: PROCESSENTRY32W = mem::zeroed();
        entry.dwSize = mem::size_of::<PROCESSENTRY32W>() as u32;
        if Process32FirstW(snapshot, &mut entry) != 0 {
            loop {
                let pid = entry.th32ProcessID;
                let name = wide_to_string(&entry.szExeFile);
                let rss = process_rss_kb(pid);
                // Windows has no single-letter process state like Unix;
                // "-" keeps the TSV column shape (spark ps shows it as-is).
                rows_out.push((pid, name, rss, "-".to_string()));
                entry.dwSize = mem::size_of::<PROCESSENTRY32W>() as u32;
                if Process32NextW(snapshot, &mut entry) == 0 {
                    break;
                }
            }
        }
        CloseHandle(snapshot);
    }
    rows_out.sort_by(|a, b| b.2.cmp(&a.2));
    for (pid, comm, rss, state) in rows_out {
        println!("{pid}\t{comm}\t{rss}\t{state}");
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn port_and_addr_decoding() {
        // dwLocalPort memory image for 8080: [0x1F, 0x90, 0, 0].
        let v = u32::from_le_bytes([0x1F, 0x90, 0, 0]);
        assert_eq!(port_from(v), 8080);
        // dwLocalAddr memory image for 127.0.0.1.
        let a = u32::from_le_bytes([127, 0, 0, 1]);
        assert_eq!(ipv4_from(a), "127.0.0.1");
        let a6 = u32::from_le_bytes([0, 0, 0, 0]);
        assert_eq!(ipv4_from(a6), "0.0.0.0");
    }
}
