//go:build windows

package server

import (
	"encoding/binary"
	"syscall"
	"unsafe"
)

// readListeningPorts enumerates listening TCP ports (IPv4 + IPv6) via
// GetExtendedTcpTable — the Windows equivalent of what /proc/net/tcp
// carries on Linux. x/sys does not export the API, so it is bound
// through a lazy DLL. The table class is OWNER_PID_LISTENER, so every
// row returned is already a listener (no state filtering needed).
//
// Byte-order caveat: dwLocalPort is documented as "local port in
// network byte order", and the rows are read as raw bytes at the
// documented offsets for that reason. This has NOT been verified on
// hardware yet (docs/NATIVE_WINDOWS_SUPPORT_PLAN.md §6.7); if ports
// come back wrong on a real machine, the two BigEndian reads below are
// the fix site.
var (
	iphlpapi                = syscall.NewLazyDLL("iphlpapi.dll")
	procGetExtendedTcpTable = iphlpapi.NewProc("GetExtendedTcpTable")
)

const (
	afInet  = 2  // AF_INET
	afInet6 = 23 // AF_INET6

	tcpTableOwnerPidListener = 4 // TCP_TABLE_OWNER_PID_LISTENER

	ipv4RowSize = 24 // MIB_TCPROW_OWNER_PID: six DWORDs
	ipv6RowSize = 56 // MIB_TCP6ROW_OWNER_PID

	ipv4LocalPortOff = 8  // dwLocalPort: two bytes, network byte order
	ipv6LocalPortOff = 20 // dwLocalPort: two bytes, network byte order
)

func readListeningPorts() []int {
	seen := make(map[int]bool)
	var ports []int
	for _, af := range []uint32{afInet, afInet6} {
		for _, p := range tcpTablePorts(af) {
			if !seen[p] {
				seen[p] = true
				ports = append(ports, p)
			}
		}
	}
	return ports
}

func tcpTablePorts(af uint32) []int {
	var size uint32
	// First call: learn the required buffer size. The call is expected to
	// fail with ERROR_INSUFFICIENT_BUFFER; only the out-parameter matters.
	procGetExtendedTcpTable.Call(0, uintptr(unsafe.Pointer(&size)), 0,
		uintptr(af), tcpTableOwnerPidListener, 0)
	if size == 0 {
		return nil
	}
	buf := make([]byte, size)
	r, _, _ := procGetExtendedTcpTable.Call(
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
		0, uintptr(af), tcpTableOwnerPidListener, 0,
	)
	if r != 0 {
		return nil
	}

	// MIB_TCPTABLE_OWNER_PID: dwNumEntries (DWORD) first, rows after.
	if len(buf) < 4 {
		return nil
	}
	numEntries := binary.LittleEndian.Uint32(buf[0:4])
	body := buf[4:]

	rowSize, portOff := ipv4RowSize, ipv4LocalPortOff
	if af == afInet6 {
		rowSize, portOff = ipv6RowSize, ipv6LocalPortOff
	}

	var ports []int
	for i := uint32(0); i < numEntries; i++ {
		start := int(i) * rowSize
		end := start + rowSize
		if end > len(body) {
			break // truncated table; take what is there
		}
		ports = append(ports, int(binary.BigEndian.Uint16(body[start+portOff:start+portOff+2])))
	}
	return ports
}
