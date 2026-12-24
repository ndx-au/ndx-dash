package ndxip

import "golang.org/x/sys/unix"

func peerMatches(fd int, uid uint32) bool {
	c, e := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	return e == nil && c.Uid == uid
}
