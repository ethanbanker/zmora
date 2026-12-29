package daemon

import (
	"net"
	"net/netip"
)

// homeAt is where this machine answers on its own network, for links given to someone
// who is not at it: never 127.0.0.1 or localhost when Zmora listens on all addresses,
// which is how it is installed. Only a Zmora that listens on loopback alone gets a
// loopback link, as nothing else could reach it.
func homeAt(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return listen
	}
	a, err := netip.ParseAddr(host)
	if host != "" && (err != nil || !a.IsUnspecified()) {
		return listen // a name or one address: that is where it answers
	}
	if ip := lanIP(); ip != "" {
		return net.JoinHostPort(ip, port)
	}
	return net.JoinHostPort("127.0.0.1", port)
}

// lanIP is the address this machine goes out from, or "". A test may replace it.
var lanIP = func() string {
	// Nothing is sent: a UDP "connection" only picks the route and its source address.
	if c, err := net.Dial("udp4", "192.0.2.1:9"); err == nil {
		defer c.Close()
		if a, ok := c.LocalAddr().(*net.UDPAddr); ok && !a.IP.IsLoopback() && !a.IP.IsUnspecified() {
			return a.IP.String()
		}
	}
	ifs, _ := net.InterfaceAddrs()
	for _, x := range ifs {
		if n, ok := x.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() && n.IP.IsPrivate() {
			return n.IP.String()
		}
	}
	return ""
}
