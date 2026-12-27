package main

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

func TestSMTPSettings(t *testing.T) {
	m := smtpConfig{addr: "localhost:465", from: "ops@example.invalid", to: "qa@example.invalid"}
	if !m.valid() {
		t.Fatal("valid sender rejected")
	}
	for _, addr := range []string{"", "a@example.invalid\r\nBcc: x@example.invalid", "a@example.invalid,b@example.invalid"} {
		m.to = addr
		if m.valid() {
			t.Fatal("invalid recipient accepted")
		}
	}
}

func smtpFixture(t *testing.T) (noticeChannel, <-chan string) {
	t.Helper()
	cert := httptest.NewTLSServer(nil)
	roots := x509.NewCertPool()
	roots.AddCert(cert.Certificate())
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: cert.TLS.Certificates})
	cert.Close()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	t.Setenv("KIKI_SMTP_ADDR", listener.Addr().String())
	t.Setenv("KIKI_SMTP_FROM", "ops@example.invalid")
	t.Setenv("KIKI_SMTP_TO", "qa@example.invalid")
	t.Setenv("KIKI_SMTP_USER", "qa")
	t.Setenv("KIKI_SMTP_PASSWORD", "fixture-password")
	c := noticeChannels()[3]
	c.mail.roots = roots
	messages := make(chan string, 2)
	go func() {
		defer close(messages)
		for _, code := range []int{451, 250} {
			conn, e := listener.Accept()
			if e != nil {
				return
			}
			conn.SetDeadline(time.Now().Add(5 * time.Second))
			peer := textproto.NewConn(conn)
			defer peer.Close()
			peer.PrintfLine("220 localhost")
			for _, step := range [][2]string{
				{"EHLO ", "250-localhost\r\n250 AUTH PLAIN"},
				{"AUTH PLAIN " + base64.StdEncoding.EncodeToString([]byte("\x00qa\x00fixture-password")), "235 authenticated"},
				{"MAIL FROM:<ops@example.invalid>", "250 sender"},
				{"RCPT TO:<qa@example.invalid>", "250 recipient"},
				{"DATA", "354 continue"},
			} {
				line, e := peer.ReadLine()
				if e != nil || !strings.HasPrefix(line, step[0]) {
					return
				}
				peer.PrintfLine("%s", step[1])
			}
			data, e := peer.ReadDotBytes()
			if e != nil {
				return
			}
			messages <- string(data)
			peer.PrintfLine("%d result", code)
			peer.Close()
		}
	}()
	return c, messages
}

func checkMail(t *testing.T, msg, job string) {
	t.Helper()
	if !strings.Contains(msg, fmt.Sprintf("모의 실행 · DRYRUN_OK\n%s", job)) || !strings.Contains(msg, "Message-ID: <kiki-") || strings.Contains(msg, "fixture-password") {
		t.Fatal("invalid notification message")
	}
}
