// Package privatefile anchors all operations to an opened private directory.
package privatefile

import (
	"crypto/rand"
	"errors"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

type Dir struct{ *os.File }

const flags = unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK

func Open(path string) (Dir, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return Dir{}, os.ErrInvalid
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return Dir{}, err
	}
	fd, err := unix.Open("/", flags|unix.O_DIRECTORY, 0)
	if err != nil {
		return Dir{}, err
	}
	for _, part := range strings.Split(strings.TrimPrefix(parent, "/"), "/") {
		if part == "" {
			continue
		}
		next, e := unix.Openat(fd, part, flags|unix.O_DIRECTORY, 0)
		unix.Close(fd)
		if e != nil {
			return Dir{}, e
		}
		fd = next
	}
	defer unix.Close(fd)
	leaf := filepath.Base(path)
	if err = unix.Mkdirat(fd, leaf, 0700); err != nil && !errors.Is(err, unix.EEXIST) {
		return Dir{}, err
	}
	n, err := unix.Openat(fd, leaf, flags|unix.O_DIRECTORY, 0)
	if err != nil {
		return Dir{}, err
	}
	f, err := checked(n, path, os.ModeDir|0700)
	return Dir{f}, err
}
func checked(fd int, name string, mode os.FileMode) (*os.File, error) {
	f := os.NewFile(uintptr(fd), name)
	s, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	stat := s.Sys().(*syscall.Stat_t)
	if s.Mode() != mode || int(stat.Uid) != os.Geteuid() || mode == 0600 && stat.Nlink != 1 {
		f.Close()
		return nil, &os.PathError{Op: "private permissions", Path: name, Err: os.ErrPermission}
	}
	return f, nil
}
func (d Dir) open(name string) (*os.File, error) {
	if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
		return nil, os.ErrInvalid
	}
	n, err := unix.Openat(int(d.Fd()), name, flags, 0)
	if err != nil {
		return nil, err
	}
	return checked(n, name, 0600)
}
func (d Dir) Read(name string) ([]byte, error) {
	f, err := d.open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}
func (d Dir) Write(name string, data []byte) error {
	old, err := d.open(name)
	if err == nil {
		old.Close()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	fd := int(d.Fd())
	tmp := ".candidate-" + rand.Text()
	n, err := unix.Openat(fd, tmp, unix.O_WRONLY|unix.O_EXCL|unix.O_CREAT|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer unix.Unlinkat(fd, tmp, 0)
	f, err := checked(n, tmp, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil {
		return err
	} else if closeErr != nil {
		return closeErr
	}
	if err = unix.Renameat(fd, tmp, fd, name); err != nil {
		return err
	}
	return d.Sync()
}
func (d Dir) Append(name string, data []byte) error {
	if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
		return os.ErrInvalid
	}
	fd := int(d.Fd())
	n, err := unix.Openat(fd, name, unix.O_WRONLY|unix.O_APPEND|unix.O_CREAT|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return err
	}
	f, err := checked(n, name, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil {
		return err
	} else if closeErr != nil {
		return closeErr
	}
	return d.Sync()
}
