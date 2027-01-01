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

const (
	runnerInterrupted = -2
	runnerUnaccepted  = -3
)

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
		if f.Interrupted || f.Unaccepted {
			if f.Exit != nil || len(f.Data) > 0 || (f.Interrupted && f.Unaccepted) {
				return -1, errors.New("ambiguous interruption frame")
			}
			if f.Unaccepted {
				if s.Offset != 0 {
					return -1, errors.New("already received execution output")
				}
				return runnerUnaccepted, nil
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
	original := s.Start
	delay := time.Second
	for retries := 0; ; retries++ {
		resubmit := false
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
					if code != runnerUnaccepted || s.FenceUnaccepted {
						return code, retries
					}
					// A live attempt can resend only after the original peer
					// explicitly reports that it has no claim for this ID.
					resubmit = original != nil && s.Start == nil && s.Offset == 0
				}
			}
		}
		select {
		case <-ctx.Done():
			return -1, retries
		case <-time.After(delay):
		}
		delay = min(delay*2, 10*time.Second)
		s.Start = nil
		if resubmit {
			s.Start = original
		}
		cmd, err = sshCommand(ctx, alias, s)
		if err != nil {
			return -1, retries
		}
	}
}
