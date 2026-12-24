package main

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Check all socket descriptors, including unconnected UDP sockets.
func sockets(t *testing.T, pid int) []string {
	t.Helper()
	dir := fmt.Sprintf("/proc/%d/fd", pid)
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, f := range files {
		dest, err := os.Readlink(filepath.Join(dir, f.Name()))
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if strings.HasPrefix(dest, "socket:") {
			found = append(found, dest)
		}
	}
	return found
}

func TestZeroSockets(t *testing.T) {
	before := len(sockets(t, os.Getpid()))
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if len(sockets(t, os.Getpid())) <= before {
		t.Fatal("missed control listener")
	}
	listener.Close()
	t.Log("detected control listener")
	bin := filepath.Join(t.TempDir(), "dash")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	for _, args := range []string{"tui", "tui --demo --ascii --no-color", "events --demo --follow --count 1000000"} {
		t.Run(args, func(t *testing.T) {
			master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer master.Close()
			fd := int(master.Fd())
			if err = unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
				t.Fatal(err)
			}
			n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
			if err != nil {
				t.Fatal(err)
			}
			slave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer slave.Close()
			if err = unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 80}); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(bin, strings.Fields(args)...)
			cmd.Env = append(os.Environ(), "TERM=dumb", "NO_COLOR=1")
			cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
			if err = cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if cmd.ProcessState == nil {
					cmd.Process.Kill()
					cmd.Wait()
				}
			}()
			var output strings.Builder
			deadline := time.Now().Add(6 * time.Second)
			want := "DEMO"
			for !strings.Contains(output.String(), want) {
				if time.Now().After(deadline) {
					t.Fatal(output.String())
				}
				poll := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
				if n, _ := unix.Poll(poll, 100); n <= 0 {
					continue
				}
				buf := make([]byte, 4096)
				n, err := master.Read(buf)
				if err != nil {
					t.Fatal(err)
				}
				output.Write(buf[:n])
				if want == "DEMO" && strings.HasPrefix(args, "tui") && strings.Contains(output.String(), want) {
					if _, err = master.WriteString(":why laptop crm https\r"); err != nil {
						t.Fatal(err)
					}
					want = "Allowed"
				}
			}
			for i := 0; i < 3; i++ {
				if got := sockets(t, cmd.Process.Pid); len(got) != 0 {
					t.Fatal(got)
				}
				time.Sleep(20 * time.Millisecond)
			}
			if strings.HasPrefix(args, "tui") {
				if _, err = master.WriteString("q"); err != nil {
					t.Fatal(err)
				}
				timer := time.AfterFunc(3*time.Second, func() { cmd.Process.Kill() })
				defer timer.Stop()
				if err = cmd.Wait(); err != nil {
					t.Fatal(err, output.String())
				}
			}
		})
	}
}
