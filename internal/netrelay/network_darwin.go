package netrelay

import (
	"context"
	"net/netip"
	"os/exec"
	"strings"
	"sync"
	"time"

	"lanremote/internal/netinfo"
)

// Coalesce simultaneous requests from a browser. Never share an observation
// between interfaces or IPs, and discard it well before the next health tick.
type macRouter struct {
	mu       sync.Mutex
	at       time.Time
	identity string
}

var macRouters sync.Map

func networkIdentity(n netinfo.Interface) string {
	v, _ := macRouters.LoadOrStore(n, &macRouter{})
	r := v.(*macRouter)
	r.mu.Lock()
	defer r.mu.Unlock()
	if time.Since(r.at) > 400*time.Millisecond {
		r.at = time.Now()
		r.identity = readMacRouter(n)
	}
	return r.identity
}

func readMacRouter(n netinfo.Interface) string {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	route, err := exec.CommandContext(ctx, "/sbin/route", "-n", "get", "-ifscope", n.Name, "default").Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(route), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 || f[0] != "gateway:" {
			continue
		}
		ip, err := netip.ParseAddr(f[1])
		if err != nil || !ip.Is4() {
			continue
		}
		out, err := exec.CommandContext(ctx, "/usr/sbin/arp", "-n", ip.String()).Output()
		fields := strings.Fields(string(out))
		if err == nil && len(fields) >= 6 && fields[2] == "at" && strings.Count(fields[3], ":") == 5 && fields[5] == n.Name {
			return ip.String() + "/" + fields[3]
		}
	}
	return ""
}
