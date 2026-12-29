package system

import "strings"

func parseResolvConf(text string) []string {
	var servers []string
	for line := range lines(text) {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "nameserver" {
			servers = append(servers, fields[1])
		}
	}
	return servers
}
