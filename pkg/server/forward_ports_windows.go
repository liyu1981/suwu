//go:build windows

package server

// readListeningPorts is a stub on Windows: /proc/net/tcp does not exist.
// The full Windows port lister (GetExtendedTcpTable, or `netstat -ano` as a
// stopgap) is P3 — docs/NATIVE_WINDOWS_SUPPORT_PLAN.md §3.2/§4.2 item 11.
// Until then, port-discovery queries report an empty list rather than
// failing.
func readListeningPorts() []int {
	return []int{}
}
