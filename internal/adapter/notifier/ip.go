package notifier

import (
	"net"
	"strings"

	"auto-backup/internal/domain"
)

type HostIPResolver struct{}

func NewHostIPResolver() *HostIPResolver {
	return &HostIPResolver{}
}

func (r *HostIPResolver) ResolveServerIP(env domain.EnvMap) string {
	if configured := strings.TrimSpace(env.Get("SERVER_IP")); configured != "" {
		return configured
	}
	if ip := detectOutboundIP(); ip != "" {
		return ip
	}
	if ip := detectInterfaceIP(); ip != "" {
		return ip
	}
	return "unknown"
}

func detectOutboundIP() string {
	conn, err := net.Dial("udp", "1.1.1.1:80")
	if err != nil {
		return ""
	}
	defer conn.Close()

	udpAddr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || udpAddr.IP == nil || udpAddr.IP.IsLoopback() || udpAddr.IP.IsUnspecified() {
		return ""
	}
	return udpAddr.IP.String()
}

func detectInterfaceIP() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	var fallbackV6 string
	for _, addr := range addrs {
		ipNet, ok := addr.(*net.IPNet)
		if !ok || ipNet.IP == nil || ipNet.IP.IsLoopback() || ipNet.IP.IsUnspecified() || ipNet.IP.IsLinkLocalUnicast() {
			continue
		}
		if v4 := ipNet.IP.To4(); v4 != nil {
			return v4.String()
		}
		if fallbackV6 == "" {
			fallbackV6 = ipNet.IP.String()
		}
	}
	return fallbackV6
}
