package kobo

import "testing"

func TestIsVirtual(t *testing.T) {
	for name, want := range map[string]bool{
		"eth0": false, "eth0.20": false, "en0": false, "wlan0": false,
		"docker0": true, "br-40dde28a4540": true, "veth017f135": true, "tailscale0": true, "bridge100": true, "utun3": true,
	} {
		if got := isVirtual(name); got != want {
			t.Errorf("isVirtual(%q) = %v", name, got)
		}
	}
}
