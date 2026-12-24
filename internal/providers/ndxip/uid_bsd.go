//go:build darwin || freebsd

package ndxip

import "golang.org/x/sys/unix"

func peerMatches(fd int, uid uint32) bool {
	c, e := unix.GetsockoptXucred(fd, unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	return e == nil && c.Uid == uid
}
