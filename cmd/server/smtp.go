package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"os"
	"strconv"
	"strings"
	"time"
)

type smtpConfig struct {
	addr, from, to, user, password string
	roots                          *x509.CertPool
}

func smtpSettings() *smtpConfig {
	return &smtpConfig{addr: os.Getenv("KIKI_SMTP_ADDR"), from: os.Getenv("KIKI_SMTP_FROM"), to: os.Getenv("KIKI_SMTP_TO"), user: os.Getenv("KIKI_SMTP_USER"), password: os.Getenv("KIKI_SMTP_PASSWORD")}
}

func (m *smtpConfig) valid() bool {
	host, p, err := net.SplitHostPort(m.addr)
	port, e := strconv.ParseUint(p, 10, 16)
	if err != nil || host == "" || e != nil || port == 0 || (m.user == "") != (m.password == "") {
		return false
	}
	for _, v := range []string{m.from, m.to} {
		a, err := mail.ParseAddress(v)
		if err != nil || a.Address != v || strings.ContainsAny(v, "\r\n<>") {
			return false
		}
	}
	return true
}

func (m *smtpConfig) send(parent context.Context, e webhookEvent) error {
	if !m.valid() {
		return errors.New("invalid SMTP settings")
	}
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	host, _, _ := net.SplitHostPort(m.addr)
	dialer := tls.Dialer{Config: &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12, RootCAs: m.roots}}
	conn, err := dialer.DialContext(ctx, "tcp", m.addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if err = conn.SetDeadline(deadline); err != nil {
		return err
	}
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		return err
	}
	defer client.Close()
	if m.user != "" {
		if err = client.Auth(smtp.PlainAuth("", m.user, m.password, host)); err != nil {
			return err
		}
	}
	if err = client.Mail(m.from); err != nil {
		return err
	}
	if err = client.Rcpt(m.to); err != nil {
		return err
	}
	writer, err := client.Data()
	if err != nil {
		return err
	}
	kind := map[string]string{"dryrun": "모의 실행", "run": "실행", "schedule": "예약"}[e.Kind]
	subject := mime.BEncoding.Encode("UTF-8", "KIKI Ops · "+kind+" · "+e.Status)
	domain := m.from[strings.LastIndexByte(m.from, '@')+1:]
	_, err = fmt.Fprintf(writer, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <kiki-%d-%d@%s>\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n%s · %s\r\n%s\r\n%s\r\n", m.from, m.to, subject, e.Created.UTC().Format(time.RFC1123Z), e.ID, e.Created.UnixMicro(), domain, kind, e.Status, e.Resource, e.Created.UTC().Format(time.RFC3339))
	if err != nil {
		return err
	}
	// DATA acceptance is final. A lost QUIT response must not trigger redelivery.
	if err = writer.Close(); err != nil {
		return err
	}
	_ = client.Quit()
	return nil
}
