package privatefile

import (
	"context"
	"net"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func DialSocket(ctx context.Context, path string) (net.Conn, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, os.ErrPermission
	}
	dir, err := Open(filepath.Dir(path))
	if err != nil {
		return nil, os.ErrPermission
	}
	defer dir.Close()
	var st unix.Stat_t
	if unix.Fstatat(int(dir.Fd()), filepath.Base(path), &st, unix.AT_SYMLINK_NOFOLLOW) != nil || st.Mode != unix.S_IFSOCK|0600 || int(st.Uid) != os.Geteuid() {
		return nil, os.ErrPermission
	}
	conn, err := new(net.Dialer).DialContext(ctx, "unix", path)
	if err != nil {
		return nil, os.ErrPermission
	}
	var after unix.Stat_t
	if unix.Lstat(path, &after) != nil || after.Dev != st.Dev || after.Ino != st.Ino {
		conn.Close()
		return nil, os.ErrPermission
	}
	return conn, nil
}
