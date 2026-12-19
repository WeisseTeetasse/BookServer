package kobo

import (
	"net"
	"os"
	"sort"
	"strings"
)

// Endpoints returns a device's sync address (api_endpoint), once for every
// address this server is likely reachable at from a Kobo on the network:
// private IPv4 addresses of real network interfaces first (a Kobo often
// can't resolve local host names), then the host name. With a PublicURL that
// is the only one.
func (s *Service) Endpoints(token string) []string {
	if s.PublicURL != "" {
		return []string{s.PublicURL + Prefix + token}
	}
	port := "8200"
	if _, p, err := net.SplitHostPort(s.ListenAddr); err == nil && p != "" {
		port = p
	}
	hosts := lanIPs()
	if h, err := os.Hostname(); err == nil && h != "" {
		hosts = append(hosts, strings.TrimSuffix(h, ".local"))
	}
	if len(hosts) == 0 {
		hosts = []string{"localhost"}
	}
	out := make([]string, len(hosts))
	for i, h := range hosts {
		out[i] = "http://" + net.JoinHostPort(h, port) + Prefix + token
	}
	return out
}

// virtualPrefixes are interfaces a Kobo can't reach the server through
// (containers, VMs, VPNs).
var virtualPrefixes = []string{"docker", "br-", "veth", "virbr", "cni", "flannel", "podman", "lxc", "lxd",
	"vmnet", "vboxnet", "bridge", "tailscale", "zt", "wg", "tun", "utun", "awdl", "llw", "anpi"}

// lanIPs are the server's private IPv4 addresses on real network
// interfaces, sorted.
func lanIPs() []string {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var ips []string
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 || isVirtual(ifc.Name) {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil && ipn.IP.IsPrivate() {
				ips = append(ips, ipn.IP.String())
			}
		}
	}
	sort.Strings(ips)
	return ips
}

func isVirtual(name string) bool {
	for _, p := range virtualPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// SetupSteps explains how to point a Kobo at this server.
func SetupSteps() []string {
	return []string{
		"Add the Kobo here and copy its sync address (pick the address with this server's IP; a Kobo usually can't resolve host names).",
		"Sign in to your Kobo account on the Kobo as usual (with the store proxy on, the account and store keep working).",
		"Connect the Kobo to a computer by USB and open the KOBOeReader drive.",
		"Open .kobo/Kobo/Kobo eReader.conf in a text editor (.kobo is a hidden folder; on a Mac press Cmd+Shift+. in Finder to see it).",
		"In the [OneStoreServices] section, change the api_endpoint line to: api_endpoint=<the sync address>. Keep a copy of the old line (api_endpoint=https://storeapi.kobo.com) to undo this later.",
		"Save, eject the Kobo safely and tap Sync on it. Your books arrive as KEPUBs with covers; reading progress comes back to the library on every sync.",
		"To undo: put the old api_endpoint line back.",
	}
}
