package repair

import (
	"errors"
	"net"
	"os"
	"os/user"
	"slices"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

// PeerOf returns the user ID of the process at the other end of a connection. The kernel reports it, so a
// client cannot forge it.
func PeerOf(connection *net.UnixConn) (uint32, error) {
	raw, err := connection.SyscallConn()
	if err != nil {
		return 0, err
	}
	var credentials *unix.Xucred
	var optionErr error
	err = raw.Control(func(fileDescriptor uintptr) {
		credentials, optionErr = unix.GetsockoptXucred(int(fileDescriptor), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	})
	err = errors.Join(err, optionErr)
	if err != nil {
		return 0, err
	}
	return credentials.Uid, nil
}

// administrators is the ID of the group "admin".
const administrators = 80

// RecorderAccount is the account of the recorder that is installed for all users of a Mac. Only
// administrators can create accounts, so other programs cannot obtain this name.
const RecorderAccount = "_deriba"

// MayAsk returns true for root, the user who is logged in at the screen, administrators, and the recorder
// that is installed for all users. The last two also allow repairs on Macs without a user at the screen, such
// as servers.
func MayAsk(userID uint32) bool {
	if userID == 0 {
		return true
	}
	console, err := os.Stat("/dev/console")
	if err == nil {
		status, isSystem := console.Sys().(*syscall.Stat_t)
		if isSystem && status.Uid == userID {
			return true
		}
	}
	account, err := user.LookupId(strconv.FormatUint(uint64(userID), 10))
	if err != nil {
		return false
	}
	if account.Username == RecorderAccount {
		return true
	}
	groups, err := account.GroupIds()
	return err == nil && slices.Contains(groups, strconv.Itoa(administrators))
}

// PresentPermission returns the permission of this process.
func PresentPermission() Permission {
	if os.Geteuid() == 0 {
		return PermissionOfRoot
	}
	groups, err := os.Getgroups()
	if err == nil && slices.Contains(groups, administrators) {
		return PermissionOfAdministrator
	}
	return PermissionOfEveryone
}
