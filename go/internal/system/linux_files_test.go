package system

import (
	"slices"
	"testing"
)

func TestParseResolvConf(t *testing.T) {
	got := parseResolvConf("# nameserver 9.9.9.9\nsearch home\nnameserver 192.168.1.1\nnameserver fe80::1%eth0\nnameserver\n")
	if !slices.Equal(got, []string{"192.168.1.1", "fe80::1%eth0"}) {
		t.Errorf("got %v", got)
	}
}
