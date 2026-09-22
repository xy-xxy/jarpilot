package agent

import "net"

// localIP 取本机主局域网 IPv4：枚举接口，按私网段优先级挑选，避免选到 VPN/虚拟接口
func localIP() string {
	best, bestRank := "", -1
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		ipnet, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		v4 := ipnet.IP.To4()
		if v4 == nil || v4.IsLoopback() || v4.IsLinkLocalUnicast() {
			continue
		}
		r := ipRank(v4)
		if r > bestRank {
			best, bestRank = v4.String(), r
		}
	}
	return best
}

// ipRank 私网优先级：192.168 最高，其次 10，再 172.16-31；CGN(100.64)/基准段(198.18) 最低
func ipRank(ip net.IP) int {
	switch {
	case ip[0] == 192 && ip[1] == 168:
		return 4
	case ip[0] == 10:
		return 3
	case ip[0] == 172 && ip[1] >= 16 && ip[1] <= 31:
		return 2
	case ip[0] == 100 && ip[1] >= 64 && ip[1] <= 127: // CGNAT
		return 0
	case ip[0] == 198 && (ip[1] == 18 || ip[1] == 19): // 基准测试段（常见代理 fake-ip）
		return 0
	default:
		return 1
	}
}
