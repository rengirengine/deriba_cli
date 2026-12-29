//go:build !darwin

package repair

import (
	"errors"
	"net"
)

// PeerOf returns an error, because the helper is available only on macOS.
func PeerOf(*net.UnixConn) (uint32, error) {
	return 0, errors.New("the helper of Deriba is available only on macOS")
}

func MayAsk(uint32) bool { return false }

// PresentPermission returns PermissionOfNobody, because the repairs use commands of macOS. On Linux, Deriba
// gives only advice.
func PresentPermission() Permission { return PermissionOfNobody }

const RecorderAccount = "_deriba"
