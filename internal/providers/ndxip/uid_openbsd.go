package ndxip

import (
	"encoding/binary"
	"syscall"
)

func peerMatches(fd int, uid uint32) bool {
	// Use a libc-backed getsockopt buffer for native sockpeercred (uid,gid,pid).
	c, e := syscall.GetsockoptIPv6Mreq(fd, syscall.SOL_SOCKET, 0x1022)
	return e == nil && binary.NativeEndian.Uint32(c.Multiaddr[:4]) == uid && int32(binary.NativeEndian.Uint32(c.Multiaddr[8:12])) > 0
}
