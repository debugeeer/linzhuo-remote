package netrelay

import (
	"encoding/binary"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unsafe"

	"golang.org/x/sys/windows"
)

var getExtendedTCPTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

type localProxyTarget struct {
	addr netip.Addr // An empty address with a valid port means localhost (either family).
	port uint16
}

// Accept one unambiguous loopback endpoint. Never look up a hostname or
// attribute a proxy configured directly on the LAN to a local process.
func parseLocalProxy(server string) localProxyTarget {
	var target localProxyTarget
	for _, part := range strings.Split(strings.ToLower(strings.TrimSpace(server)), ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if protocol, endpoint, found := strings.Cut(part, "="); found {
			switch strings.TrimSpace(protocol) {
			case "http", "https", "socks":
				part = strings.TrimSpace(endpoint)
			default:
				return localProxyTarget{}
			}
		}
		part = strings.TrimPrefix(part, "http://")
		host, rawPort, err := net.SplitHostPort(part)
		if err != nil {
			return localProxyTarget{}
		}
		port, err := strconv.ParseUint(rawPort, 10, 16)
		if err != nil || port == 0 {
			return localProxyTarget{}
		}
		next := localProxyTarget{port: uint16(port)}
		if host != "localhost" && host != "localhost." {
			addr, err := netip.ParseAddr(host)
			if err != nil || !addr.IsLoopback() || addr.Zone() != "" {
				return localProxyTarget{}
			}
			next.addr = addr.Unmap()
		}
		if target.port != 0 && target != next {
			return localProxyTarget{}
		}
		target = next
	}
	return target
}

type proxyOwnerCache struct {
	mu     sync.Mutex
	target localProxyTarget
	until  time.Time
	name   string
}

func (c *proxyOwnerCache) lookup(target localProxyTarget, now time.Time, load func(localProxyTarget) string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.target != target || !now.Before(c.until) {
		c.target, c.name = target, load(target)
		c.until = now.Add(6 * time.Second)
	}
	return c.name
}

func proxyListenerTable(family uint32) []byte {
	const tcpTableOwnerPIDListener = 3
	if getExtendedTCPTable.Find() != nil {
		return nil
	}
	size := uint32(16 << 10)
	for range 3 {
		buf := make([]byte, size)
		rc, _, _ := getExtendedTCPTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)),
			0, uintptr(family), tcpTableOwnerPIDListener, 0)
		if rc == 0 && size <= uint32(len(buf)) {
			return buf[:size]
		}
		if rc != uintptr(windows.ERROR_INSUFFICIENT_BUFFER) || size < 4 || size > 2<<20 {
			return nil
		}
	}
	return nil
}

// MIB_TCPROW_OWNER_PID and MIB_TCP6ROW_OWNER_PID store the local address
// and port in network byte order. State and owner PID are native DWORDs.
func proxyListenerPID(target localProxyTarget, table func(uint32) []byte) uint32 {
	if target.port == 0 {
		return 0
	}
	var owner uint32
	for _, family := range []uint32{windows.AF_INET, windows.AF_INET6} {
		v4 := family == windows.AF_INET
		if target.addr.IsValid() && target.addr.Is4() != v4 {
			continue
		}
		wanted := target.addr
		rowSize, address, port, state := 24, 4, 8, 0
		if !v4 {
			rowSize, address, port, state = 56, 0, 20, 48
		}
		if !wanted.IsValid() {
			wanted = netip.IPv6Loopback()
			if v4 {
				wanted = netip.AddrFrom4([4]byte{127, 0, 0, 1})
			}
		}
		data := table(family)
		if len(data) < 4 {
			return 0
		}
		count := binary.LittleEndian.Uint32(data)
		data = data[4:]
		if count > uint32(len(data)/rowSize) {
			return 0
		}
		for range count {
			row := data[:rowSize]
			data = data[rowSize:]
			if binary.LittleEndian.Uint32(row[state:]) != 2 || binary.BigEndian.Uint16(row[port:]) != target.port {
				continue
			}
			bound, _ := netip.AddrFromSlice(row[address : address+wanted.BitLen()/8])
			if bound != wanted && !bound.IsUnspecified() {
				continue
			}
			pid := binary.LittleEndian.Uint32(row[rowSize-4:])
			if pid == 0 || (owner != 0 && owner != pid) {
				return 0
			}
			owner = pid
		}
	}
	return owner
}

func proxyOwnerName(target localProxyTarget) string {
	pid := proxyListenerPID(target, proxyListenerTable)
	self := windows.GetCurrentProcessId()
	var session, ownerSession uint32
	if pid == 0 || pid == self || windows.ProcessIdToSessionId(self, &session) != nil ||
		session == 0 || windows.ProcessIdToSessionId(pid, &ownerSession) != nil || ownerSession != session {
		return ""
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err := windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if entry.ProcessID == pid {
			return proxyDisplayName(windows.UTF16ToString(entry.ExeFile[:]))
		}
	}
	return ""
}

func proxyDisplayName(name string) string {
	if len(name) <= 4 || len(name) > 128 || !strings.EqualFold(name[len(name)-4:], ".exe") {
		return ""
	}
	for _, r := range name {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(" ._-()", r) {
			return ""
		}
	}
	return name
}
