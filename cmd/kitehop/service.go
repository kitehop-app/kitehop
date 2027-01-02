package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/kitehop-app/kitehop/internal/api"
	"github.com/kitehop-app/kitehop/internal/home"
	"github.com/kitehop-app/kitehop/internal/node"
	"github.com/kitehop-app/kitehop/internal/store"
	"modernc.org/sqlite"
)

func socket(dir string) string { return filepath.Join(dir, "local", "api.sock") }

// Clients also validate the private directory (including its DACL on Windows)
// before sending anything to the socket. Never unlink paths without the lock.
func serviceLock(dir string) (*os.File, error) {
	return store.OpenLockFile(filepath.Join(dir, "local", "service.lock"))
}

func listen(dir string) (net.Listener, error) {
	path := socket(dir)
	info, err := os.Lstat(path)
	if err == nil {
		if info.Mode().Type() != os.ModeSocket {
			return nil, problem("directory")
		}
		if err = os.Remove(path); err != nil {
			return nil, problem("directory")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, problem("directory")
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, problem("socket")
	}
	if runtime.GOOS != "windows" {
		if err = os.Chmod(path, 0600); err != nil {
			ln.Close()
			return nil, problem("directory")
		}
	}
	return ln, nil
}

func run(ctx context.Context, dir string) error {
	lock, err := serviceLock(dir)
	if err != nil {
		return problem("directory")
	}
	defer lock.Close()
	ok, err := tryLock(lock)
	if err != nil {
		return problem("directory")
	}
	if !ok {
		return problem("running")
	}
	keys, err := openKeys(dir)
	if err != nil {
		return problem("keys")
	}
	cfg := node.Config{Dir: dir, Keys: keys, Listen: os.Getenv("KITEHOP_LISTEN"), NoDiscovery: os.Getenv("KITEHOP_NO_DISCOVERY") == "1"}
	machine, err := machineID()
	if err != nil {
		return errInstallation
	}
	s, err := openDesktop(context.Background(), cfg, machine)
	if err != nil {
		return desktopError(err)
	}
	return serveDesktop(ctx, dir, s)
}

func desktopError(err error) error {
	if errors.Is(err, errInstallation) {
		return errInstallation
	}
	var addr *net.OpError
	switch {
	case errors.Is(err, store.ErrKeyLookup), errors.Is(err, store.ErrKeySave):
		return storageProblem(err)
	case errors.As(err, &addr):
		return problem("port")
	case errors.Is(err, home.ErrKey), errors.Is(err, store.ErrKeyMissing), errors.Is(err, store.ErrKeyMismatch):
		return problem("keys")
	case errors.Is(err, home.ErrBusy):
		return problem("running")
	default:
		return storageProblem(err)
	}
}

func serveDesktop(ctx context.Context, dir string, s *desktopService) error {
	// Cancel outstanding prompts before releasing the service lock.
	ln, err := listen(dir)
	if err != nil {
		s.Close()
		return err
	}
	requests, cancel := context.WithCancel(ctx)
	h := &http.Server{Handler: s, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: time.Minute,
		BaseContext: func(net.Listener) context.Context { return requests }}
	served := make(chan error, 1)
	go func() { served <- h.Serve(ln) }()
	fmt.Fprintf(os.Stderr, tr("KiteHop is running on %s. Press Ctrl+C to stop.\n", "KiteHop 正在运行，监听 %s。按 Ctrl+C 停止。\n"), safe(s.Addr()))
	select {
	case <-ctx.Done():
	case <-s.Done():
	case err = <-served:
	}
	cancel()
	shutdown, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	if h.Shutdown(shutdown) != nil {
		h.Close()
	}
	if stopErr := s.Close(); stopErr != nil || err != nil {
		return problem("service")
	}
	return nil
}

// Report the failed operation and a platform error number, never driver text,
// credential names, SQL or local file paths.
func storageProblem(err error) error {
	if unavailableLogin(err) {
		return problem("login")
	}
	var message string
	switch {
	case errors.Is(err, store.ErrInitLock):
		message = tr("Can't lock the new database.", "无法锁定新数据库。")
	case errors.Is(err, store.ErrInitFile):
		message = tr("Can't create the local database file.", "无法创建本地数据库文件。")
	case errors.Is(err, store.ErrKeyLookup):
		message = tr("Can't read from the system credential store.", "无法读取系统凭据库。")
	case errors.Is(err, store.ErrInitSchema):
		message = tr("Can't initialize the local database.", "无法初始化本地数据库。")
	case errors.Is(err, store.ErrKeySave):
		message = tr("Can't save the database key in the system credential store.", "无法将数据库密钥保存到系统凭据库。")
	case errors.Is(err, store.ErrPublish):
		message = tr("Can't move the new database into place.", "无法将新数据库移至目标位置。")
	default:
		message = problem("storage").Error()
	}
	var errno syscall.Errno
	var dbErr *sqlite.Error
	switch {
	case errors.As(err, &errno):
		return fmt.Errorf("%s (OS %d)", message, uintptr(errno))
	case errors.As(err, &dbErr):
		return fmt.Errorf("%s (SQLite %d)", message, dbErr.Code())
	default:
		return errors.New(message)
	}
}

const startupReport = "KITEHOP_STARTUP_REPORT"

func launch() (<-chan error, error) {
	path, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(path, "run")
	detach(cmd)
	// The child never inherits the caller's terminal or pipelines. Only
	// the sanitized error from a failed run is sent to this private pipe.
	var report bytes.Buffer
	cmd.Env = append(os.Environ(), startupReport+"=1")
	cmd.Stdout = &report
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	exit := make(chan error, 1)
	go func() {
		var failed *exec.ExitError
		if err := cmd.Wait(); errors.As(err, &failed) && failed.ExitCode() == 1 && report.Len() > 0 {
			exit <- errors.New(report.String())
			return
		}
		exit <- problem("service")
	}()
	return exit, nil
}

// Only a status probe is retried, never a command whose effect may already
// have committed. Serialize cold starts separately from service ownership.
func (c *client) ready(ctx context.Context, start bool) (api.Status, error) {
	var st api.Status
	if !start {
		if _, err := os.Lstat(filepath.Join(c.dir, "local", "service.lock")); errors.Is(err, os.ErrNotExist) {
			return st, nil
		}
	}
	lock, err := serviceLock(c.dir)
	if err != nil {
		return st, problem("directory")
	}
	defer lock.Close()
	deadline, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var gate *os.File
	var exited <-chan error
	for {
		probe, stop := context.WithTimeout(deadline, 2*time.Second)
		err = c.json(probe, "GET", "/status", nil, &st)
		stop()
		if err == nil {
			return st, nil
		}
		if errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENAMETOOLONG) {
			return st, problem("socket")
		}
		if gate == nil {
			f, err := store.OpenLockFile(filepath.Join(c.dir, "local", "start.lock"))
			if err != nil {
				return st, problem("directory")
			}
			ok, err := tryLock(f)
			if err != nil {
				f.Close()
				return st, problem("directory")
			}
			if ok {
				gate = f
				defer gate.Close()
			} else {
				f.Close()
			}
		}
		if gate != nil && exited == nil {
			free, err := tryLock(lock)
			if err != nil {
				return st, problem("directory")
			}
			if free {
				lock.Close()
				if !start {
					return st, nil
				}
				exited, err = launch()
				if err != nil {
					return st, problem("service")
				}
			}
		}
		select {
		case <-deadline.Done():
			return st, problem("service")
		case failure := <-exited:
			// A foreground service may have won the lock and still be
			// opening its database. Never restart it or replay a command.
			owner, err := serviceLock(c.dir)
			if err != nil {
				return st, problem("directory")
			}
			free, err := tryLock(owner)
			owner.Close()
			if err != nil {
				return st, problem("service")
			}
			if free {
				return st, failure
			}
		case <-time.After(40 * time.Millisecond):
		}
	}
}

func (c *client) stop(ctx context.Context) error {
	if err := c.action(ctx, "POST", "/stop", nil); err != nil {
		return err
	}
	lock, err := serviceLock(c.dir)
	if err != nil {
		return problem("directory")
	}
	defer lock.Close()
	end := time.After(10 * time.Second)
	for {
		free, err := tryLock(lock)
		if err != nil {
			return problem("directory")
		}
		if free {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-end:
			return problem("service")
		case <-time.After(25 * time.Millisecond):
		}
	}
}
