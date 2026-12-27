package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kiki-ops/internal/dispatch"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"time"
)

var sessionID = regexp.MustCompile("^[a-f0-9]{64}$")

func sessionDir(id string) (string, error) {
	root := os.Getenv("KIKI_REMOTE_STATE_DIR")
	if !sessionID.MatchString(id) || !filepath.IsAbs(root) {
		return "", errors.New("invalid session configuration")
	}
	st, err := os.Lstat(root)
	if err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return "", errors.New("private runner state directory required")
	}
	return filepath.Join(root, id), nil
}

// The directory is the exclusive launch claim. Never remove it on a lost
// connection or an uncertain launch. The request itself is never archived.
func follow(s dispatch.Session, out io.Writer) error {
	dir, err := sessionDir(s.ID)
	if err != nil {
		return err
	}
	if s.Offset < 0 {
		return errors.New("negative offset")
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil || len(bytes.TrimSpace(boot)) != 36 {
		return errors.New("boot identity unavailable")
	}
	if s.Start != nil {
		if s.Offset != 0 || s.Start.Inventory != os.Getenv("KIKI_REMOTE_INVENTORY") || s.Start.Group != os.Getenv("KIKI_REMOTE_GROUP") {
			return errors.New("invalid tracked start")
		}
		if err = os.Mkdir(dir, 0700); err != nil {
			return err
		}
		log, err := os.OpenFile(filepath.Join(dir, "output"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		defer log.Close()
		if err = writeDurable(dir, "boot", boot); err != nil {
			return err
		}
		if err = syncPath(filepath.Dir(dir)); err != nil {
			return err
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		// Unlink before writing so an interrupted launch leaves no playbook on disk.
		input, err := os.CreateTemp(dir, "input")
		if err != nil {
			return err
		}
		defer input.Close()
		if err = os.Remove(input.Name()); err != nil {
			return err
		}
		if err = json.NewEncoder(input).Encode(s.Start); err != nil {
			return err
		}
		if _, err = input.Seek(0, 0); err != nil {
			return err
		}
		cmd := exec.Command("setsid", exe, "worker", s.ID)
		cmd.Stdin = input
		if !s.Start.Vault {
			cmd.Stdout = log
			cmd.Stderr = log
		}
		if err = cmd.Start(); err != nil {
			return err
		}
		go cmd.Wait()
	}
	f, err := os.Open(filepath.Join(dir, "output"))
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err = f.Seek(s.Offset, 0); err != nil {
		return err
	}
	saved, bootErr := os.ReadFile(filepath.Join(dir, "boot"))
	rebooted := bootErr == nil && len(bytes.TrimSpace(saved)) == 36 && !bytes.Equal(saved, boot)
	enc := json.NewEncoder(out)
	buf := make([]byte, 16384)
	for {
		// Read completion before EOF to include the last write before rename.
		end, e := os.ReadFile(filepath.Join(dir, "exit"))
		if e != nil && !os.IsNotExist(e) {
			return e
		}
		n, err := f.Read(buf)
		if n > 0 {
			if err = enc.Encode(dispatch.Frame{ID: s.ID, Offset: s.Offset, Data: buf[:n]}); err != nil {
				return err
			}
			s.Offset += int64(n)
			continue
		}
		if err != io.EOF {
			return err
		}
		if e == nil {
			code, err := strconv.Atoi(string(end))
			if err != nil {
				return err
			}
			return enc.Encode(dispatch.Frame{ID: s.ID, Offset: s.Offset, Exit: &code})
		}
		if rebooted {
			return enc.Encode(dispatch.Frame{ID: s.ID, Offset: s.Offset, Interrupted: true})
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func worker(id string) error {
	dir, err := sessionDir(id)
	if err != nil {
		return err
	}
	claim, err := os.OpenFile(filepath.Join(dir, "started"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	claim.Close()
	data, err := io.ReadAll(io.LimitReader(os.Stdin, 32<<20+1))
	if err != nil {
		return err
	}
	code := 0
	if err = run(bytes.NewReader(data)); err != nil {
		code = 1
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() > 0 {
			code = exit.ExitCode()
		} else {
			fmt.Fprintln(os.Stderr, err)
		}
	}
	if err = syncPath(filepath.Join(dir, "output")); err != nil {
		return err
	}
	return writeDurable(dir, "exit", []byte(strconv.Itoa(code)))
}

func syncPath(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
func writeDurable(dir, name string, data []byte) error {
	tmp := filepath.Join(dir, name+".tmp")
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	if err := syncPath(tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		return err
	}
	return syncPath(dir)
}

func entry() error {
	if len(os.Args) == 3 && os.Args[1] == "worker" {
		return worker(os.Args[2])
	}
	data, err := io.ReadAll(io.LimitReader(os.Stdin, 32<<20+1))
	if err != nil || len(data) > 32<<20 {
		return errors.New("invalid input")
	}
	var s dispatch.Session
	if json.Unmarshal(data, &s) == nil && s.ID != "" {
		return follow(s, os.Stdout)
	}
	return run(bytes.NewReader(data))
}
