package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kiki-ops/internal/dispatch"
	"os/exec"
	"time"
)

const runnerInterrupted = -2

func executionID(j jobRecord, id int64, peer, op string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s/%d/%s/%s/%d", j.ID, id, peer, op, j.Created.UnixNano()))))
}

// Only complete, contiguous frames advance the cursor. The next query
// re-reads any partial JSON frame discarded on transport failure.
func readFrames(src io.Reader, dst io.Writer, s *dispatch.Session) (int, error) {
	scan := bufio.NewScanner(src)
	for scan.Scan() {
		var f dispatch.Frame
		if err := json.Unmarshal(scan.Bytes(), &f); err != nil {
			return -1, err
		}
		if f.ID != s.ID || f.Offset != s.Offset {
			return -1, errors.New("wrong session or offset")
		}
		if f.Interrupted {
			if f.Exit != nil || len(f.Data) > 0 {
				return -1, errors.New("ambiguous interruption frame")
			}
			return runnerInterrupted, nil
		}
		if f.Exit != nil {
			if len(f.Data) != 0 || *f.Exit < 0 || *f.Exit > 255 {
				return -1, errors.New("invalid result")
			}
			return *f.Exit, nil
		}
		if len(f.Data) == 0 || len(f.Data) > 16384 {
			return -1, errors.New("invalid log frame")
		}
		if _, err := dst.Write(f.Data); err != nil {
			return -1, err
		}
		s.Offset += int64(len(f.Data))
	}
	if err := scan.Err(); err != nil {
		return -1, err
	}
	return -1, io.ErrUnexpectedEOF
}

func watchSession(ctx context.Context, cmd *exec.Cmd, alias string, s dispatch.Session, dst io.Writer) (int, int) {
	s.Start = nil
	delay := time.Second
	for retries := 0; ; retries++ {
		cmd.Stdout = nil
		cmd.Stderr = io.Discard
		pipe, err := cmd.StdoutPipe()
		if err == nil {
			if err = cmd.Start(); err == nil {
				code, readErr := readFrames(pipe, dst, &s)
				if readErr != nil {
					_ = cmd.Process.Kill()
				}
				_ = cmd.Wait()
				if readErr == nil {
					return code, retries
				}
			}
		}
		select {
		case <-ctx.Done():
			return -1, retries
		case <-time.After(delay):
		}
		delay = min(delay*2, 10*time.Second)
		// s has no Start field. Reconnects cannot submit an execution.
		cmd, err = sshCommand(ctx, alias, s)
		if err != nil {
			return -1, retries
		}
	}
}
