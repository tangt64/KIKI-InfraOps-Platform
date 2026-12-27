package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"
)

func main() {
	snapshot := len(os.Args) == 2 && os.Args[1] == "--snapshot"
	endpoint, err := url.Parse(os.Getenv("KIKI_SERVER"))
	token := os.Getenv("KIKI_RUNNER_TOKEN")
	if dir := os.Getenv("CREDENTIALS_DIRECTORY"); !snapshot && dir != "" {
		data, err := os.ReadFile(filepath.Join(dir, "runner-token"))
		if err != nil {
			log.Fatal("cannot read runner credential")
		}
		token = strings.TrimSpace(string(data))
	}
	name := regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]{0,47}$`)
	if !snapshot && (!name.MatchString(os.Getenv("KIKI_RUNNER_NAME")) || !name.MatchString(os.Getenv("KIKI_RUNNER_POOL"))) {
		log.Fatal("invalid runner name or pool")
	}
	if !snapshot && (err != nil || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" || len(token) < 32 || (endpoint.Scheme != "https" && !(endpoint.Scheme == "http" && endpoint.Hostname() == "127.0.0.1"))) {
		log.Fatal("configure KIKI_SERVER (HTTPS) and KIKI_RUNNER_TOKEN")
	}
	if !snapshot {
		endpoint.Path = "/api/runners/peers"
	}
	if snapshot {
		fmt.Println(string(metrics()))
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	client := http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	report(ctx, &client, endpoint.String(), token, time.Second)
}

func metrics() []byte {
	var disk syscall.Statfs_t
	var mem int64
	var load float64
	data, _ := os.ReadFile("/proc/meminfo")
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "MemAvailable:") {
			fmt.Sscanf(line, "MemAvailable: %d", &mem)
		}
	}
	data, _ = os.ReadFile("/proc/loadavg")
	fmt.Sscanf(string(data), "%f", &load)
	syscall.Statfs("/", &disk)
	body, _ := json.Marshal(map[string]any{"name": os.Getenv("KIKI_RUNNER_NAME"), "pool": os.Getenv("KIKI_RUNNER_POOL"), "cpu": runtime.NumCPU(), "memory": mem / 1024, "disk": disk.Bavail * uint64(disk.Bsize) >> 20, "load": load})
	return body
}

func report(ctx context.Context, client *http.Client, endpoint, token string, unit time.Duration) {
	delay := unit
	for ctx.Err() == nil {
		req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(metrics()))
		if err != nil {
			log.Fatal("invalid server address")
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		wait := 25 * unit
		if err != nil {
			log.Print("heartbeat unavailable")
		} else {
			resp.Body.Close()
			log.Print("heartbeat ", resp.StatusCode)
		}
		if err != nil || resp.StatusCode >= 500 || resp.StatusCode == 408 {
			wait = delay
			delay = min(delay*2, 20*unit)
		} else {
			delay = unit
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}
