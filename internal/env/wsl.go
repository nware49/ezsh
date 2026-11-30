package env

import (
	"encoding/hex"
	"fmt"
	"strings"
)

// WSLHostIP returns the Windows host's address as seen from a WSL2 (NAT
// networking) distribution: the default gateway in /proc/net/route. It
// returns "" when it cannot be determined.
func WSLHostIP(p Probe) string {
	b, err := p.ReadFile("/proc/net/route")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n")[1:] {
		f := strings.Fields(line)
		if len(f) < 3 || f[1] != "00000000" || len(f[2]) != 8 {
			continue
		}
		raw, err := hex.DecodeString(f[2])
		if err != nil || len(raw) != 4 {
			continue
		}
		// /proc/net/route stores addresses little-endian.
		ip := fmt.Sprintf("%d.%d.%d.%d", raw[3], raw[2], raw[1], raw[0])
		if ip != "0.0.0.0" {
			return ip
		}
	}
	return ""
}
