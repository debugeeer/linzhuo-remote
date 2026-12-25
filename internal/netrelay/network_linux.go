package netrelay

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"

	"lanremote/internal/netinfo"
)

// Read the already-known default router's link address without generating traffic.
func networkIdentity(n netinfo.Interface) string {
	routes, err := os.ReadFile("/proc/net/route")
	if err != nil {
		return ""
	}
	neighbors, err := os.ReadFile("/proc/net/arp")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(routes), "\n") {
		f := strings.Fields(line)
		if len(f) < 8 || f[0] != n.Name || f[1] != "00000000" || f[7] != "00000000" {
			continue
		}
		gw, err := strconv.ParseUint(f[2], 16, 32)
		if err != nil || gw == 0 {
			continue
		}
		ip := fmt.Sprintf("%d.%d.%d.%d", byte(gw), byte(gw>>8), byte(gw>>16), byte(gw>>24))
		for _, entry := range strings.Split(string(neighbors), "\n") {
			values := strings.Fields(entry)
			if len(values) < 6 || values[0] != ip || values[5] != n.Name || values[2] == "0x0" {
				continue
			}
			if mac, err := net.ParseMAC(values[3]); err == nil && mac.String() != "00:00:00:00:00:00" {
				return ip + "/" + mac.String()
			}
		}
	}
	return ""
}
